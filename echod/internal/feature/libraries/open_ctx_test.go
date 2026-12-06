package libraries

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi/serve"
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

// offlineConnector serves a DirConnector until offline is set, then fails every connect the way an
// unreachable share does.
type offlineConnector struct {
	inner   Connector
	offline atomic.Bool
}

func (c *offlineConnector) Connect(ctx context.Context, lib Library) (Share, error) {
	if c.offline.Load() {
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: os.ErrDeadlineExceeded}
	}
	return c.inner.Connect(ctx, lib)
}

// A file kept through a share link by an add-on with the whole share must not be served offline
// to an add-on whose folder holds the link but not its target.
func TestOfflineKeptFileStaysInFolder(t *testing.T) {
	share := t.TempDir()
	for _, d := range []string{"folderA", "folderB"} {
		if err := os.MkdirAll(filepath.Join(share, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(share, "folderB", "secret.txt"), []byte("not for A"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(share, "folderA", "own.txt"), []byte("A's own"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../folderB/secret.txt", filepath.Join(share, "folderA", "link")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	c := &offlineConnector{inner: NewDirConnector(share)}
	m := newTestManager(t, c)
	ctx := context.Background()
	v, err := m.Add(ctx, Library{Name: "NAS", Host: "198.51.100.10", Share: "media"})
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if err := m.Assign("whole", "files", v.ID, ""); err != nil {
		t.Fatal(err)
	}
	if err := m.Assign("narrow", "files", v.ID, "folderA"); err != nil {
		t.Fatal(err)
	}
	for _, p := range []struct{ addon, path string }{{"whole", "folderA/link"}, {"narrow", "own.txt"}} {
		f, err := m.Open(ctx, p.addon, "files", p.path, true)
		if err != nil {
			t.Fatalf("keep %s %s: %v", p.addon, p.path, err)
		}
		f.Close()
	}
	if _, err := m.Open(ctx, "narrow", "files", "link", true); err == nil {
		t.Fatal("online, the narrow add-on opened a link leading out of its folder")
	}

	c.offline.Store(true)
	m.pool.drop(v.ID)
	if f, err := m.Open(ctx, "narrow", "files", "link", true); err == nil {
		f.Close()
		t.Fatal("offline, the narrow add-on was served a kept file from outside its folder")
	}
	f, err := m.Open(ctx, "narrow", "files", "own.txt", true)
	if err != nil {
		t.Fatalf("offline, the narrow add-on's own kept file: %v", err)
	}
	f.Close()
	f, err = m.Open(ctx, "whole", "files", "folderA/link", true)
	if err != nil {
		t.Fatalf("offline, the whole-share add-on's kept link: %v", err)
	}
	f.Close()
}

// Dot files are never listed, so they cannot be opened or looked at either.
func TestDotFilesNotOpenable(t *testing.T) {
	c := &ctxConnector{}
	m, _ := ctxTestManager(t, c)
	root := c.inner.(*DirConnector).Root
	if err := os.MkdirAll(filepath.Join(root, ".recycle"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".recycle", "old.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".env"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, p := range []string{".env", ".recycle/old.txt"} {
		if _, err := m.Open(ctx, "emu", "roms", p, false); !errors.Is(err, serve.ErrLibraryNotFound) {
			t.Errorf("Open(%q) err = %v, want not found", p, err)
		}
		if _, err := m.Stat(ctx, "emu", "roms", p); !errors.Is(err, serve.ErrLibraryNotFound) {
			t.Errorf("Stat(%q) err = %v, want not found", p, err)
		}
	}
	if _, _, err := m.List(ctx, "emu", "roms", ".recycle", "", 10); !errors.Is(err, serve.ErrLibraryNotFound) {
		t.Errorf("List(.recycle) err = %v, want not found", err)
	}
}

// eofReader returns its last bytes together with io.EOF, as io.ReaderAt allows.
type eofReader struct{ data []byte }

func (r eofReader) ReadAt(b []byte, off int64) (int, error) {
	if off >= int64(len(r.data)) {
		return 0, io.EOF
	}
	n := copy(b, r.data[off:])
	if off+int64(n) >= int64(len(r.data)) {
		return n, io.EOF
	}
	return n, nil
}

// A file one byte longer than its size, whose last read comes with EOF, is still refused.
func TestCopyFromShareGrownByOneWithEOF(t *testing.T) {
	c := newTestManager(t, NewDirConnector(t.TempDir())).cache
	var dst strings.Builder
	if _, err := c.copyFromShare(context.Background(), &dst, eofReader{[]byte("12345")}, 4); !errors.Is(err, errCacheSkip) {
		t.Fatalf("err = %v, want errCacheSkip", err)
	}
}

// An edit of the library itself (another folder or account) changes what UseFolder answers, so the
// add-on server closes files opened before it; a rename does not.
func TestUseFolderFollowsLibraryEdits(t *testing.T) {
	m, _ := ctxTestManager(t, &ctxConnector{})
	var lib Library
	m.mu.Lock()
	for _, l := range m.libs {
		lib = l
	}
	m.mu.Unlock()
	before := m.UseFolder("emu", "roms")
	if before == "" {
		t.Fatal("no answer for an assigned use")
	}
	lib.Name = "Renamed"
	if _, err := m.Edit(context.Background(), lib); err != nil {
		t.Fatal(err)
	}
	if got := m.UseFolder("emu", "roms"); got != before {
		t.Fatal("a rename counted as another folder")
	}
	lib.User = "someone"
	lib.Password = "pw"
	if _, err := m.Edit(context.Background(), lib); err != nil {
		t.Fatal(err)
	}
	if got := m.UseFolder("emu", "roms"); got == before {
		t.Fatal("another account did not count as another folder")
	}
}

// A fit that is impossible even with every other file evicted (fetches in progress hold the room)
// throws nothing away.
func TestMakeRoomKeepsCacheWhenFitImpossible(t *testing.T) {
	m, _ := ctxTestManager(t, &ctxConnector{})
	f, err := m.Open(context.Background(), "emu", "roms", "a.bin", true)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	c := m.cache
	c.mu.Lock()
	before := len(c.entries)
	c.reserved = c.limit
	c.mu.Unlock()
	if err := c.makeRoom("other", 10); !errors.Is(err, errCacheSkip) {
		t.Fatalf("makeRoom err = %v, want errCacheSkip", err)
	}
	c.mu.Lock()
	after := len(c.entries)
	c.reserved = 0
	c.mu.Unlock()
	if before != 1 || after != before {
		t.Fatalf("entries before %d after %d: the cache was emptied for a fit it could not make", before, after)
	}
}

// The owner's daily limit is kept in the library settings and applied again at start; the default is
// not written down.
func TestDailyLimitKeptAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	opts := Options{ConfigPath: filepath.Join(dir, "libraries.json"), CacheDir: filepath.Join(dir, "cache"),
		Connector: NewDirConnector(t.TempDir()), FreeSpace: func(string) (int64, error) { return 10 << 30, nil },
		Chown: func(string, int, int) error { return nil }}
	m, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	if m.DailyLimitMB() != DefaultDailyLimitMB {
		t.Fatalf("default = %d", m.DailyLimitMB())
	}
	if err := m.SetDailyLimitMB(999); err == nil {
		t.Fatal("a limit not offered was taken")
	}
	if err := m.SetDailyLimitMB(4096); err != nil {
		t.Fatal(err)
	}
	m.Close()
	m2, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer m2.Close()
	if m2.DailyLimitMB() != 4096 || m2.CacheStats().DailyLimit != 4096<<20 {
		t.Fatalf("after restart: %d MB, budget %d", m2.DailyLimitMB(), m2.CacheStats().DailyLimit)
	}
	if err := m2.SetDailyLimitMB(DefaultDailyLimitMB); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(opts.ConfigPath)
	if strings.Contains(string(b), "daily_limit_mb") {
		t.Fatal("the default limit was written down")
	}
}

// Limits chosen at once leave the cache's budget on the limit that was kept, whichever that is.
func TestDailyLimitsSetAtOnceAgreeWithTheBudget(t *testing.T) {
	dir := t.TempDir()
	m, err := New(Options{ConfigPath: filepath.Join(dir, "libraries.json"), CacheDir: filepath.Join(dir, "cache"),
		Connector: NewDirConnector(t.TempDir()), FreeSpace: func(string) (int64, error) { return 10 << 30, nil },
		Chown: func(string, int, int) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	for round := 0; round < 20; round++ {
		var wg sync.WaitGroup
		for _, mb := range DailyLimitChoicesMB {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := m.SetDailyLimitMB(mb); err != nil {
					t.Error(err)
				}
			}()
		}
		wg.Wait()
		if got, budget := m.DailyLimitMB(), m.CacheStats().DailyLimit; int64(got)<<20 != budget {
			t.Fatalf("round %d: limit %d MB, cache budget %d", round, got, budget)
		}
	}
}
