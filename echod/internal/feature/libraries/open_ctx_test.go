package libraries

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// ctxConnector serves a DirConnector's shares, but each opened file keeps the context it was opened
// with for its reads and its close, as go-smb2's files do.
type ctxConnector struct {
	inner      Connector
	block      bool // reads wait for the file's context to end
	closedLive atomic.Int32
}

func (c *ctxConnector) Connect(ctx context.Context, lib Library) (Share, error) {
	s, err := c.inner.Connect(ctx, lib)
	if err != nil {
		return nil, err
	}
	return &ctxShare{Share: s, c: c}, nil
}

type ctxShare struct {
	Share
	c *ctxConnector
}

func (s *ctxShare) Open(ctx context.Context, p string) (ShareFile, error) {
	f, err := s.Share.Open(ctx, p)
	if err != nil {
		return nil, err
	}
	return &ctxFile{ShareFile: f, ctx: ctx, c: s.c}, nil
}

type ctxFile struct {
	ShareFile
	ctx context.Context
	c   *ctxConnector
}

func (f *ctxFile) ReadAt(b []byte, off int64) (int, error) {
	if f.c.block {
		<-f.ctx.Done()
	}
	if err := f.ctx.Err(); err != nil {
		return 0, err
	}
	return f.ShareFile.ReadAt(b, off)
}

func (f *ctxFile) Close() error {
	if f.ctx.Err() == nil {
		f.c.closedLive.Add(1)
	}
	return f.ShareFile.Close()
}

func ctxTestManager(t *testing.T, c *ctxConnector) (*Manager, []byte) {
	t.Helper()
	root := t.TempDir()
	content := []byte("a file read after its open has answered")
	if err := os.WriteFile(filepath.Join(root, "a.bin"), content, 0o644); err != nil {
		t.Fatal(err)
	}
	c.inner = NewDirConnector(root)
	m := newTestManager(t, c)
	v, err := m.Add(context.Background(), Library{Name: "Media", Host: "198.51.100.10", Share: "media"})
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if err := m.Assign("emu", "roms", v.ID, ""); err != nil {
		t.Fatalf("Assign: %v", err)
	}
	return m, content
}

// The add-on API answers library.open and ends that request's context; the file's reads and its
// close come later and must still reach the share.
func TestUncachedOpenOutlivesRequestContext(t *testing.T) {
	c := &ctxConnector{}
	m, content := ctxTestManager(t, c)

	ctx, cancel := context.WithCancel(context.Background())
	f, err := m.Open(ctx, "emu", "roms", "a.bin", false)
	cancel()
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	buf := make([]byte, len(content))
	if n, err := f.ReadAt(buf, 0); err != nil || n != len(content) || string(buf) != string(content) {
		t.Fatalf("read after the request ended: n=%d err=%v", n, err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if c.closedLive.Load() != 1 {
		t.Fatalf("close reached the share %d times with a live context, want 1", c.closedLive.Load())
	}
}

// A share that stops answering mid-read fails the read within fileReadTimeout.
func TestUncachedReadTimesOut(t *testing.T) {
	old := fileReadTimeout
	fileReadTimeout = 50 * time.Millisecond
	t.Cleanup(func() { fileReadTimeout = old })

	c := &ctxConnector{block: true}
	m, _ := ctxTestManager(t, c)
	f, err := m.Open(context.Background(), "emu", "roms", "a.bin", false)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer f.Close()
	done := make(chan error, 1)
	go func() {
		_, err := f.ReadAt(make([]byte, 4), 0)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("a read the share never answered succeeded")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a read the share never answered hung")
	}
}

// Past the day's write budget a kept open is served straight from the share and nothing is
// written to the cache.
func TestKeepPastDailyBudgetReadsDirect(t *testing.T) {
	old := dailyWriteBudget
	dailyWriteBudget = 8
	t.Cleanup(func() { dailyWriteBudget = old })

	c := &ctxConnector{}
	m, content := ctxTestManager(t, c)
	ctx := context.Background()
	// The first keep writes its bytes (the budget is checked before a fetch, with nothing spent).
	f, err := m.Open(ctx, "emu", "roms", "a.bin", true)
	if err != nil {
		t.Fatalf("first keep: %v", err)
	}
	f.Close()
	var libID string
	m.mu.Lock()
	for id := range m.libs {
		libID = id
	}
	m.mu.Unlock()
	root := c.inner.(*DirConnector).Root
	if err := os.WriteFile(filepath.Join(root, "b.bin"), content, 0o644); err != nil {
		t.Fatal(err)
	}
	f, err = m.Open(ctx, "emu", "roms", "b.bin", true)
	if err != nil {
		t.Fatalf("keep past the budget: %v", err)
	}
	defer f.Close()
	if v, ok := f.(interface{ ViewPath() string }); ok && v.ViewPath() != "" {
		t.Fatal("a keep past the day's budget was written to the cache")
	}
	if m.cache.has(libID, "b.bin") {
		t.Fatal("cache holds a file kept past the day's budget")
	}
	buf := make([]byte, len(content))
	if n, err := f.ReadAt(buf, 0); err != nil || n != len(content) {
		t.Fatalf("direct read: n=%d err=%v", n, err)
	}
}

// A file that grows on the share while it is being kept is not written past the size it had.
func TestCopyFromShareStopsAtSize(t *testing.T) {
	c := newTestManager(t, NewDirConnector(t.TempDir())).cache
	src := strings.NewReader("0123456789")
	var dst strings.Builder
	n, err := c.copyFromShare(context.Background(), &dst, src, 4)
	if !errors.Is(err, errCacheSkip) || n > 5 {
		t.Fatalf("copy of a grown file: n=%d err=%v, want errCacheSkip within 5 bytes", n, err)
	}
	dst.Reset()
	if n, err := c.copyFromShare(context.Background(), &dst, src, 10); err != nil || n != 10 || dst.String() != "0123456789" {
		t.Fatalf("exact copy: n=%d err=%v got %q", n, err, dst.String())
	}
}
