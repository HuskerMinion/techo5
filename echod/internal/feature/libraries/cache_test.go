package libraries

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi/serve"
	"github.com/cloudsoda/go-smb2"
)

type countingConnector struct {
	inner  Connector
	opens  atomic.Int32
	onOpen func(path string, sf ShareFile) ShareFile
}

func (c *countingConnector) Connect(ctx context.Context, lib Library) (Share, error) {
	sh, err := c.inner.Connect(ctx, lib)
	if err != nil {
		return nil, err
	}
	return &countingShare{Share: sh, parent: c}, nil
}

type countingShare struct {
	Share
	parent *countingConnector
}

func (s *countingShare) Lstat(ctx context.Context, p string) (Entry, error) {
	if lr, ok := s.Share.(linkResolver); ok {
		return lr.Lstat(ctx, p)
	}
	return s.Share.Stat(ctx, p)
}

func (s *countingShare) Readlink(ctx context.Context, p string) (string, error) {
	if lr, ok := s.Share.(linkResolver); ok {
		return lr.Readlink(ctx, p)
	}
	return "", os.ErrInvalid
}

func (s *countingShare) Open(ctx context.Context, p string) (ShareFile, error) {
	s.parent.opens.Add(1)
	sf, err := s.Share.Open(ctx, p)
	if err != nil {
		return nil, err
	}
	if s.parent.onOpen != nil {
		return s.parent.onOpen(p, sf), nil
	}
	return sf, nil
}

func readAllLibraryFile(t *testing.T, f interface {
	io.ReaderAt
	Size() int64
	Close() error
}) []byte {
	t.Helper()
	defer f.Close()
	buf := make([]byte, f.Size())
	n, err := f.ReadAt(buf, 0)
	if err != nil && err != io.EOF {
		t.Fatalf("ReadAt: %v", err)
	}
	return buf[:n]
}

func viewPathOf(t *testing.T, f serve.LibraryFile) string {
	t.Helper()
	vf, ok := f.(interface{ ViewPath() string })
	if !ok {
		t.Fatalf("LibraryFile %T does not implement ViewPath() string", f)
	}
	return vf.ViewPath()
}

func TestCacheKeepHitAndNoTouch(t *testing.T) {
	shareDir := t.TempDir()
	data := []byte("super metroid rom payload")
	if err := os.WriteFile(filepath.Join(shareDir, "metroid.sfc"), data, 0o644); err != nil {
		t.Fatal(err)
	}

	cc := &countingConnector{inner: NewDirConnector(shareDir)}
	cacheDir := filepath.Join(t.TempDir(), "cache")
	m := newTestManager(t, cc, func(o *Options) {
		o.CacheDir = cacheDir
	})
	ctx := context.Background()

	v, err := m.Add(ctx, Library{Name: "SNES", Host: "198.51.100.10", Share: "games"})
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if err := m.Assign("emu", "roms", v.ID, ""); err != nil {
		t.Fatalf("Assign: %v", err)
	}

	// First Open(keep: true) copies the file into the cache and writes its sidecar.
	f1, err := m.Open(ctx, "emu", "roms", "metroid.sfc", true)
	if err != nil {
		t.Fatalf("Open 1: %v", err)
	}
	if got := readAllLibraryFile(t, f1); !bytes.Equal(got, data) {
		t.Fatalf("first read = %q, want %q", got, data)
	}
	if cc.opens.Load() != 1 {
		t.Fatalf("remote opens after first keep = %d, want 1", cc.opens.Load())
	}
	if m.BytesUsed() != int64(len(data)) || m.BytesWrittenToday() != int64(len(data)) {
		t.Fatalf("cache stats = %+v, want %d", m.CacheStats(), len(data))
	}

	// Verify the data file, sidecar, modes, and record the data file's mtime.
	entries, err := os.ReadDir(filepath.Join(cacheDir, v.ID))
	if err != nil || len(entries) != 2 {
		t.Fatalf("cache dir entries = %v, err = %v, want 2 (data + meta)", entries, err)
	}
	hash := cacheKey(v.ID, "metroid.sfc")
	cachedPath := filepath.Join(cacheDir, v.ID, hash)
	metaPath := cachedPath + ".meta"
	metaBytes, err := os.ReadFile(metaPath)
	if err != nil {
		t.Fatalf("read meta sidecar: %v", err)
	}
	var meta cacheMeta
	if err := json.Unmarshal(metaBytes, &meta); err != nil {
		t.Fatalf("unmarshal meta sidecar: %v", err)
	}
	if meta.Path != "metroid.sfc" || meta.Size != int64(len(data)) {
		t.Errorf("meta = %+v, want path=metroid.sfc size=%d", meta, len(data))
	}
	past := time.Now().Add(-2 * time.Hour).Truncate(time.Second)
	if err := os.Chtimes(cachedPath, past, past); err != nil {
		t.Fatal(err)
	}
	fiBefore, err := os.Stat(cachedPath)
	if err != nil {
		t.Fatal(err)
	}
	if fiBefore.Mode().Perm() != 0o444 {
		t.Errorf("cached file mode = %o, want 0444", fiBefore.Mode().Perm())
	}
	if dirInfo, err := os.Stat(cacheDir); err != nil {
		t.Errorf("stat cache dir: %v", err)
	} else if dirInfo.Mode().Perm() != 0o700 {
		t.Errorf("cache dir mode = %o, want 0700", dirInfo.Mode().Perm())
	}

	// Second Open(keep: true) hits the cache without opening the share or touching flash mtime.
	f2, err := m.Open(ctx, "emu", "roms", "metroid.sfc", true)
	if err != nil {
		t.Fatalf("Open 2: %v", err)
	}
	if got := readAllLibraryFile(t, f2); !bytes.Equal(got, data) {
		t.Fatalf("second read = %q, want %q", got, data)
	}
	if cc.opens.Load() != 1 {
		t.Fatalf("cache hit opened share again (opens=%d)", cc.opens.Load())
	}
	fiAfter, err := os.Stat(cachedPath)
	if err != nil {
		t.Fatal(err)
	}
	if !fiAfter.ModTime().Equal(fiBefore.ModTime()) {
		t.Errorf("cache hit modified file mtime on disk: before=%v after=%v", fiBefore.ModTime(), fiAfter.ModTime())
	}
}

type gatedShareFile struct {
	ShareFile
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (g *gatedShareFile) ReadAt(p []byte, off int64) (int, error) {
	g.once.Do(func() {
		close(g.started)
		<-g.release
	})
	return g.ShareFile.ReadAt(p, off)
}

func TestCacheSingleflight(t *testing.T) {
	shareDir := t.TempDir()
	data := []byte("shared fetch payload across waiters")
	if err := os.WriteFile(filepath.Join(shareDir, "game.bin"), data, 0o644); err != nil {
		t.Fatal(err)
	}

	started := make(chan struct{})
	release := make(chan struct{})
	cc := &countingConnector{
		inner: NewDirConnector(shareDir),
		onOpen: func(_ string, sf ShareFile) ShareFile {
			return &gatedShareFile{ShareFile: sf, started: started, release: release}
		},
	}

	m := newTestManager(t, cc)
	ctx := context.Background()

	v, err := m.Add(ctx, Library{Name: "Games", Host: "198.51.100.10", Share: "games"})
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if err := m.Assign("emu", "roms", v.ID, ""); err != nil {
		t.Fatalf("Assign: %v", err)
	}

	const waiters = 5
	var wg sync.WaitGroup
	errs := make(chan error, waiters)
	for range waiters {
		wg.Add(1)
		go func() {
			defer wg.Done()
			f, err := m.Open(ctx, "emu", "roms", "game.bin", true)
			if err != nil {
				errs <- err
				return
			}
			got := readAllLibraryFile(t, f)
			if !bytes.Equal(got, data) {
				t.Errorf("got %q, want %q", got, data)
			}
		}()
	}

	<-started
	time.Sleep(25 * time.Millisecond)
	close(release)
	wg.Wait()
	close(errs)

	for err := range errs {
		t.Fatalf("concurrent Open failed: %v", err)
	}
	if got := cc.opens.Load(); got != 1 {
		t.Fatalf("remote opens = %d, want 1 (singleflight)", got)
	}
}

func TestCacheChangedFileFetchedAgain(t *testing.T) {
	shareDir := t.TempDir()
	filePath := filepath.Join(shareDir, "rom.bin")
	if err := os.WriteFile(filePath, []byte("version-1"), 0o644); err != nil {
		t.Fatal(err)
	}

	cc := &countingConnector{inner: NewDirConnector(shareDir)}
	cacheDir := filepath.Join(t.TempDir(), "cache")
	m := newTestManager(t, cc, func(o *Options) {
		o.CacheDir = cacheDir
	})
	ctx := context.Background()

	v, err := m.Add(ctx, Library{Name: "Games", Host: "198.51.100.10", Share: "games"})
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if err := m.Assign("emu", "roms", v.ID, ""); err != nil {
		t.Fatalf("Assign: %v", err)
	}

	f1, err := m.Open(ctx, "emu", "roms", "rom.bin", true)
	if err != nil {
		t.Fatalf("Open 1: %v", err)
	}
	if got := string(readAllLibraryFile(t, f1)); got != "version-1" {
		t.Fatalf("read 1 = %q", got)
	}

	// Change the file on the share (new content and newer mtime).
	if err := os.WriteFile(filePath, []byte("version-22"), 0o644); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(5 * time.Second)
	if err := os.Chtimes(filePath, later, later); err != nil {
		t.Fatal(err)
	}

	f2, err := m.Open(ctx, "emu", "roms", "rom.bin", true)
	if err != nil {
		t.Fatalf("Open 2: %v", err)
	}
	if got := string(readAllLibraryFile(t, f2)); got != "version-22" {
		t.Fatalf("read 2 = %q, want version-22", got)
	}
	if cc.opens.Load() != 2 {
		t.Fatalf("remote opens = %d, want 2 after file changed", cc.opens.Load())
	}
	if m.BytesUsed() != int64(len("version-22")) {
		t.Fatalf("BytesUsed after replace = %d, want %d", m.BytesUsed(), len("version-22"))
	}
	entries, err := os.ReadDir(filepath.Join(cacheDir, v.ID))
	if err != nil || len(entries) != 2 {
		t.Fatalf("cache entries after replace = %v (err=%v), want 2 (replaced in place)", entries, err)
	}

	// Same size but newer mtime (by whole seconds) must also trigger a refetch.
	if err := os.WriteFile(filePath, []byte("version-33"), 0o644); err != nil {
		t.Fatal(err)
	}
	later2 := later.Add(5 * time.Second)
	if err := os.Chtimes(filePath, later2, later2); err != nil {
		t.Fatal(err)
	}
	f3, err := m.Open(ctx, "emu", "roms", "rom.bin", true)
	if err != nil {
		t.Fatalf("Open 3: %v", err)
	}
	if got := string(readAllLibraryFile(t, f3)); got != "version-33" {
		t.Fatalf("read 3 = %q, want version-33", got)
	}
	if cc.opens.Load() != 3 {
		t.Fatalf("remote opens = %d, want 3 after mtime change", cc.opens.Load())
	}
}

func TestCacheLRUEvictionAndStartupRebuild(t *testing.T) {
	shareDir := t.TempDir()
	for _, name := range []string{"a.bin", "b.bin", "c.bin"} {
		if err := os.WriteFile(filepath.Join(shareDir, name), bytes.Repeat([]byte{name[0]}, 40), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	cc := &countingConnector{inner: NewDirConnector(shareDir)}
	baseDir := t.TempDir()
	cacheDir := filepath.Join(baseDir, "cache")
	viewsDir := filepath.Join(baseDir, "views")
	cfgPath := filepath.Join(baseDir, "libraries.json")

	m, err := New(Options{
		ConfigPath:    cfgPath,
		CacheDir:      cacheDir,
		ViewsDir:      viewsDir,
		Connector:     cc,
		MaxCacheBytes: 100,
		FreeSpace:     func(string) (int64, error) { return 10 << 30, nil },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer m.Close()

	ctx := context.Background()
	v, err := m.Add(ctx, Library{Name: "Games", Host: "198.51.100.10", Share: "games"})
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if err := m.Assign("emu", "roms", v.ID, ""); err != nil {
		t.Fatalf("Assign: %v", err)
	}

	// Cache A (40), then B (40) -> 80/100 used.
	for _, name := range []string{"a.bin", "b.bin"} {
		f, err := m.Open(ctx, "emu", "roms", name, true)
		if err != nil {
			t.Fatalf("Open %s: %v", name, err)
		}
		_ = f.Close()
	}
	if m.BytesUsed() != 80 {
		t.Fatalf("BytesUsed = %d, want 80", m.BytesUsed())
	}

	// Re-open A so A becomes most recently used and B is least recently used.
	f, err := m.Open(ctx, "emu", "roms", "a.bin", true)
	if err != nil {
		t.Fatalf("re-open a.bin: %v", err)
	}
	_ = f.Close()
	if cc.opens.Load() != 2 {
		t.Fatalf("re-open a.bin missed cache (opens=%d)", cc.opens.Load())
	}

	// Cache C (40): 80 + 40 > 100, so B (LRU) must be evicted while A stays.
	f, err = m.Open(ctx, "emu", "roms", "c.bin", true)
	if err != nil {
		t.Fatalf("Open c.bin: %v", err)
	}
	_ = f.Close()
	if m.BytesUsed() != 80 {
		t.Fatalf("BytesUsed after eviction = %d, want 80", m.BytesUsed())
	}

	// A is still a cache hit; B was evicted.
	opensBefore := cc.opens.Load()
	f, err = m.Open(ctx, "emu", "roms", "a.bin", true)
	if err != nil {
		t.Fatalf("Open a.bin after eviction: %v", err)
	}
	_ = f.Close()
	if cc.opens.Load() != opensBefore {
		t.Fatal("a.bin was evicted even though it was more recently opened than b.bin")
	}

	// Now test startup LRU rebuild from disk modification times: set C's cached file older than A's.
	libCache := filepath.Join(cacheDir, v.ID)
	keyA := cacheKey(v.ID, "a.bin")
	keyC := cacheKey(v.ID, "c.bin")
	oldTime := time.Now().Add(-2 * time.Hour)
	newTime := time.Now().Add(-1 * time.Hour)
	if err := os.Chtimes(filepath.Join(libCache, keyC), oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(filepath.Join(libCache, keyA), newTime, newTime); err != nil {
		t.Fatal(err)
	}

	restarted, err := New(Options{
		ConfigPath:    cfgPath,
		CacheDir:      cacheDir,
		ViewsDir:      viewsDir,
		Connector:     cc,
		MaxCacheBytes: 100,
		FreeSpace:     func(string) (int64, error) { return 10 << 30, nil },
	})
	if err != nil {
		t.Fatalf("restarted New: %v", err)
	}
	defer restarted.Close()
	if restarted.BytesUsed() != 80 {
		t.Fatalf("restarted BytesUsed = %d, want 80", restarted.BytesUsed())
	}

	// Caching B (40) should evict C (older mtime) along with its sidecar and keep A (newer mtime).
	f, err = restarted.Open(ctx, "emu", "roms", "b.bin", true)
	if err != nil {
		t.Fatalf("restarted Open b.bin: %v", err)
	}
	_ = f.Close()
	if _, err := os.Stat(filepath.Join(libCache, keyC)); !os.IsNotExist(err) {
		t.Errorf("older cached file C was not evicted first")
	}
	if _, err := os.Stat(filepath.Join(libCache, keyC+".meta")); !os.IsNotExist(err) {
		t.Errorf("evicted file C's sidecar was not removed")
	}
	if _, err := os.Stat(filepath.Join(libCache, keyA)); err != nil {
		t.Errorf("newer cached file A should have stayed: %v", err)
	}
}

func TestCacheLimitRulesAndOversizedFallback(t *testing.T) {
	cases := []struct {
		name string
		free int64
		want int64
	}{
		{"capped at 4 GB", 20 << 30, 4 << 30},
		{"one third of free", 3 << 30, 1 << 30},
		{"500 MB free floor binds", 600 << 20, 100 << 20},
		{"at 500 MB floor", 500 << 20, 0},
		{"below 500 MB floor", 400 << 20, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := computeCacheLimit(tc.free, defaultMaxCacheBytes, defaultMinFreeBytes); got != tc.want {
				t.Errorf("computeCacheLimit(%d) = %d, want %d", tc.free, got, tc.want)
			}
		})
	}

	// Oversized file falls back to direct streaming without failing or writing to cache.
	shareDir := t.TempDir()
	big := bytes.Repeat([]byte("x"), 200)
	if err := os.WriteFile(filepath.Join(shareDir, "big.bin"), big, 0o644); err != nil {
		t.Fatal(err)
	}
	m := newTestManager(t, NewDirConnector(shareDir), func(o *Options) {
		o.MaxCacheBytes = 100
	})
	ctx := context.Background()
	v, err := m.Add(ctx, Library{Name: "Games", Host: "198.51.100.10", Share: "games"})
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if err := m.Assign("emu", "roms", v.ID, ""); err != nil {
		t.Fatalf("Assign: %v", err)
	}
	f, err := m.Open(ctx, "emu", "roms", "big.bin", true)
	if err != nil {
		t.Fatalf("Open oversized: %v", err)
	}
	if vp := viewPathOf(t, f); vp != "" {
		t.Errorf("oversized fallback got viewPath %q, want empty", vp)
	}
	if got := readAllLibraryFile(t, f); !bytes.Equal(got, big) {
		t.Fatalf("oversized read length = %d, want %d", len(got), len(big))
	}
	if m.BytesUsed() != 0 || m.BytesWrittenToday() != 0 {
		t.Errorf("oversized fallback wrote to cache: %+v", m.CacheStats())
	}
}

func TestCacheClearRemoveAndDailyWrites(t *testing.T) {
	shareDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(shareDir, "a.bin"), []byte("1234567890"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(shareDir, "b.bin"), []byte("abcdefghij"), 0o644); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 3, 14, 0, 0, 0, time.Local)
	var nowMu sync.Mutex
	clock := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return now
	}

	m := newTestManager(t, NewDirConnector(shareDir), func(o *Options) {
		o.Now = clock
	})
	ctx := context.Background()

	v1, err := m.Add(ctx, Library{Name: "Lib One", Host: "198.51.100.10", Share: "s1"})
	if err != nil {
		t.Fatalf("Add 1: %v", err)
	}
	v2, err := m.Add(ctx, Library{Name: "Lib Two", Host: "198.51.100.11", Share: "s2"})
	if err != nil {
		t.Fatalf("Add 2: %v", err)
	}
	if err := m.Assign("emu", "one", v1.ID, ""); err != nil {
		t.Fatal(err)
	}
	if err := m.Assign("emu", "two", v2.ID, ""); err != nil {
		t.Fatal(err)
	}

	f1, err := m.Open(ctx, "emu", "one", "a.bin", true)
	if err != nil {
		t.Fatal(err)
	}
	_ = f1.Close()
	f2, err := m.Open(ctx, "emu", "two", "b.bin", true)
	if err != nil {
		t.Fatal(err)
	}
	_ = f2.Close()

	if m.BytesUsed() != 20 || m.BytesWrittenToday() != 20 {
		t.Fatalf("stats = %+v, want used=20 written=20", m.CacheStats())
	}

	// Removing Lib One clears only Lib One's cache folder.
	if err := m.Remove(v1.ID); err != nil {
		t.Fatalf("Remove v1: %v", err)
	}
	if m.BytesUsed() != 10 {
		t.Fatalf("BytesUsed after removing v1 = %d, want 10", m.BytesUsed())
	}

	// Clear() empties the rest.
	if err := m.Clear(); err != nil {
		t.Fatalf("Clear: %v", err)
	}
	if m.BytesUsed() != 0 {
		t.Fatalf("BytesUsed after Clear = %d, want 0", m.BytesUsed())
	}

	// BytesWrittenToday resets when the calendar day rolls over.
	nowMu.Lock()
	now = now.Add(24 * time.Hour)
	nowMu.Unlock()
	if got := m.BytesWrittenToday(); got != 0 {
		t.Errorf("BytesWrittenToday on next day = %d, want 0", got)
	}
}

func TestCacheIndexRebuildOrphanCleanupAndNoNetworkQueries(t *testing.T) {
	shareDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(shareDir, "collection", "nintendo", "snes"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(shareDir, "collection", "nintendo", "mario.nes"), []byte("mario-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(shareDir, "collection", "nintendo", "snes", "zelda.sfc"), []byte("zelda-bytes!"), 0o644); err != nil {
		t.Fatal(err)
	}

	baseDir := t.TempDir()
	cfgPath := filepath.Join(baseDir, "libraries.json")
	cacheDir := filepath.Join(baseDir, "cache")
	viewsDir := filepath.Join(baseDir, "views")

	m1, err := New(Options{
		ConfigPath: cfgPath,
		CacheDir:   cacheDir,
		ViewsDir:   viewsDir,
		Connector:  NewDirConnector(shareDir),
		FreeSpace:  func(string) (int64, error) { return 10 << 30, nil },
		GIDOf:      func(string) (uint32, bool) { return 2100, true },
		Chown:      func(string, int, int) error { return nil },
	})
	if err != nil {
		t.Fatalf("New m1: %v", err)
	}
	ctx := context.Background()
	v, err := m1.Add(ctx, Library{Name: "NAS", Host: "198.51.100.10", Share: "games", Folder: "collection"})
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if err := m1.Assign("games", "roms", v.ID, "nintendo"); err != nil {
		t.Fatalf("Assign: %v", err)
	}

	for _, rel := range []string{"mario.nes", "snes/zelda.sfc"} {
		f, err := m1.Open(ctx, "games", "roms", rel, true)
		if err != nil {
			t.Fatalf("Open %s: %v", rel, err)
		}
		if viewPathOf(t, f) == "" {
			t.Fatalf("expected view path for %s", rel)
		}
		_ = f.Close()
	}
	_ = m1.Close()

	// Plant orphans, invalid sidecars, and stale temp files in the library's cache directory.
	libCache := filepath.Join(cacheDir, v.ID)
	orphanData := filepath.Join(libCache, "deadbeef")
	orphanMeta := filepath.Join(libCache, "cafebabe.meta")
	corruptData := filepath.Join(libCache, "11112222")
	corruptMeta := filepath.Join(libCache, "11112222.meta")
	wrongSizeHash := cacheKey(v.ID, "collection/nintendo/wrongsize.bin")
	wrongSizeData := filepath.Join(libCache, wrongSizeHash)
	wrongSizeMeta := wrongSizeData + ".meta"
	wrongHashData := filepath.Join(libCache, "33334444")
	wrongHashMeta := filepath.Join(libCache, "33334444.meta")
	staleTmp := filepath.Join(libCache, ".interrupted.tmp")

	for p, body := range map[string]string{
		orphanData:    "no sidecar",
		orphanMeta:    `{"path":"collection/nintendo/ghost.bin","size":4,"mtime":100}`,
		corruptData:   "bad json",
		corruptMeta:   "{broken",
		wrongSizeData: "1234",
		wrongSizeMeta: `{"path":"collection/nintendo/wrongsize.bin","size":999,"mtime":100}`,
		wrongHashData: "abcd",
		wrongHashMeta: `{"path":"collection/nintendo/other.bin","size":4,"mtime":100}`,
		staleTmp:      "partial",
	} {
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// Restart with a connector that fails the test immediately if any network call happens.
	noNet := fakeConnector{
		connect: func(context.Context, Library) (Share, error) {
			t.Fatal("network connector was called unexpectedly")
			return nil, errors.New("unexpected network call")
		},
	}
	m2, err := New(Options{
		ConfigPath: cfgPath,
		CacheDir:   cacheDir,
		ViewsDir:   viewsDir,
		Connector:  noNet,
		FreeSpace:  func(string) (int64, error) { return 10 << 30, nil },
		Chown:      func(string, int, int) error { return nil },
	})
	if err != nil {
		t.Fatalf("New m2: %v", err)
	}
	defer m2.Close()

	// Whole views folder must be deleted at start.
	if _, err := os.Stat(viewsDir); !os.IsNotExist(err) {
		t.Errorf("views dir survived restart: %v", err)
	}

	// All orphan/corrupt/stale files must be removed at start.
	for _, gone := range []string{
		orphanData, orphanMeta, corruptData, corruptMeta,
		wrongSizeData, wrongSizeMeta, wrongHashData, wrongHashMeta, staleTmp,
	} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Errorf("orphan/invalid file %s was not deleted at start (err=%v)", filepath.Base(gone), err)
		}
	}

	wantUsed := int64(len("mario-bytes") + len("zelda-bytes!"))
	if m2.BytesUsed() != wantUsed {
		t.Fatalf("restarted BytesUsed = %d, want %d", m2.BytesUsed(), wantUsed)
	}

	// Kept and KeptNames must answer from the rebuilt index without touching the network.
	if !m2.Kept("games", "roms", "mario.nes") {
		t.Error("Kept(mario.nes) = false, want true")
	}
	if !m2.Kept("games", "roms", "snes/zelda.sfc") {
		t.Error("Kept(snes/zelda.sfc) = false, want true")
	}
	if m2.Kept("games", "roms", "missing.sfc") {
		t.Error("Kept(missing.sfc) = true, want false")
	}
	if m2.Kept("games", "roms", "") || m2.Kept("games", "roms", "../secret") || m2.Kept("games", "unknown", "mario.nes") {
		t.Error("Kept returned true for invalid path or unassigned use")
	}

	rootNames := m2.KeptNames("games", "roms", "")
	if len(rootNames) != 1 || !rootNames["mario.nes"] {
		t.Errorf("KeptNames('') = %v, want {mario.nes:true}", rootNames)
	}
	snesNames := m2.KeptNames("games", "roms", "snes")
	if len(snesNames) != 1 || !snesNames["zelda.sfc"] {
		t.Errorf("KeptNames('snes') = %v, want {zelda.sfc:true}", snesNames)
	}
	if empty := m2.KeptNames("games", "roms", "gba"); len(empty) != 0 {
		t.Errorf("KeptNames('gba') = %v, want empty", empty)
	}

	// Forget removes a cached file without touching the network; forgetting a missing file is nil.
	if err := m2.Forget("games", "roms", "mario.nes"); err != nil {
		t.Fatalf("Forget(mario.nes): %v", err)
	}
	if m2.Kept("games", "roms", "mario.nes") {
		t.Error("mario.nes still kept after Forget")
	}
	if len(m2.KeptNames("games", "roms", "")) != 0 {
		t.Error("KeptNames('') not empty after Forget")
	}
	if m2.BytesUsed() != int64(len("zelda-bytes!")) {
		t.Errorf("BytesUsed after Forget = %d, want %d", m2.BytesUsed(), len("zelda-bytes!"))
	}
	marioHash := cacheKey(v.ID, "collection/nintendo/mario.nes")
	if _, err := os.Stat(filepath.Join(libCache, marioHash)); !os.IsNotExist(err) {
		t.Errorf("forgotten data file still exists: %v", err)
	}
	if _, err := os.Stat(filepath.Join(libCache, marioHash+".meta")); !os.IsNotExist(err) {
		t.Errorf("forgotten sidecar still exists: %v", err)
	}
	if err := m2.Forget("games", "roms", "mario.nes"); err != nil {
		t.Errorf("Forget on already-absent file returned error: %v", err)
	}
}

func TestCacheOfflinePlayAndDefinitiveErrors(t *testing.T) {
	shareDir := t.TempDir()
	payload := []byte("offline playable rom")
	if err := os.WriteFile(filepath.Join(shareDir, "tetris.gb"), payload, 0o644); err != nil {
		t.Fatal(err)
	}
	dirConn := NewDirConnector(shareDir)

	var (
		mu   sync.Mutex
		mode = "ok" // "ok", "unreachable", "notfound", "smb_notfound", "denied", "smb_denied"
	)
	setMode := func(next string) {
		mu.Lock()
		mode = next
		mu.Unlock()
	}

	conn := fakeConnector{
		connect: func(ctx context.Context, lib Library) (Share, error) {
			mu.Lock()
			cur := mode
			mu.Unlock()
			if cur == "unreachable" {
				return nil, &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}
			}
			sh, err := dirConn.Connect(ctx, lib)
			if err != nil {
				return nil, err
			}
			return &fakeShare{
				readDir: sh.ReadDir,
				open:    sh.Open,
				close:   sh.Close,
				stat: func(ctx context.Context, p string) (Entry, error) {
					mu.Lock()
					cur := mode
					mu.Unlock()
					switch cur {
					case "unreachable":
						return Entry{}, &net.OpError{Op: "read", Net: "tcp", Err: syscall.ECONNREFUSED}
					case "notfound":
						return Entry{}, os.ErrNotExist
					case "smb_notfound":
						return Entry{}, &smb2.ResponseError{Code: ntStatusObjectNameNotFound}
					case "denied":
						return Entry{}, os.ErrPermission
					case "smb_denied":
						return Entry{}, &smb2.ResponseError{Code: ntStatusAccessDenied}
					default:
						return sh.Stat(ctx, p)
					}
				},
			}, nil
		},
	}

	var logBuf bytes.Buffer
	prevLog := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prevLog) })

	m := newTestManager(t, conn, func(o *Options) {
		o.GIDOf = func(string) (uint32, bool) { return 2200, true }
	})
	ctx := context.Background()
	v, err := m.Add(ctx, Library{Name: "NAS", Host: "198.51.100.10", Share: "games"})
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if err := m.Assign("games", "roms", v.ID, ""); err != nil {
		t.Fatalf("Assign: %v", err)
	}

	// Populate the cache while online.
	f1, err := m.Open(ctx, "games", "roms", "tetris.gb", true)
	if err != nil {
		t.Fatalf("online Open: %v", err)
	}
	_ = f1.Close()

	// Take the share unreachable: Open(keep: true) serves the cached copy, creates a view, and logs at Debug.
	setMode("unreachable")
	logBuf.Reset()
	fOffline, err := m.Open(ctx, "games", "roms", "tetris.gb", true)
	if err != nil {
		t.Fatalf("offline Open(keep: true): %v", err)
	}
	if vp := viewPathOf(t, fOffline); vp == "" {
		t.Error("offline Open(keep: true) returned empty ViewPath")
	}
	if got := readAllLibraryFile(t, fOffline); !bytes.Equal(got, payload) {
		t.Fatalf("offline payload = %q, want %q", got, payload)
	}
	if !strings.Contains(logBuf.String(), "level=DEBUG") || !strings.Contains(logBuf.String(), "unreachable") {
		t.Errorf("expected Debug log for offline cached serve, got:\n%s", logBuf.String())
	}

	// Without keep, unreachable still fails.
	if _, err := m.Open(ctx, "games", "roms", "tetris.gb", false); !errors.Is(err, serve.ErrLibraryUnreachable) {
		t.Errorf("offline Open(keep: false) = %v, want ErrLibraryUnreachable", err)
	}

	// Uncached file while unreachable still fails.
	if _, err := m.Open(ctx, "games", "roms", "uncached.gb", true); !errors.Is(err, serve.ErrLibraryUnreachable) {
		t.Errorf("offline uncached Open(keep: true) = %v, want ErrLibraryUnreachable", err)
	}

	// Not-found on the share must NOT be served from the cache.
	for _, tc := range []string{"notfound", "smb_notfound"} {
		setMode(tc)
		if f, err := m.Open(ctx, "games", "roms", "tetris.gb", true); !errors.Is(err, serve.ErrLibraryNotFound) {
			if f != nil {
				_ = f.Close()
			}
			t.Errorf("%s: Open(keep: true) = %v, want ErrLibraryNotFound", tc, err)
		}
	}

	// Access denied on the share must NOT be served from the cache.
	for _, tc := range []string{"denied", "smb_denied"} {
		setMode(tc)
		if f, err := m.Open(ctx, "games", "roms", "tetris.gb", true); err == nil {
			_ = f.Close()
			t.Errorf("%s: Open(keep: true) served cached file despite access denied", tc)
		}
	}
}

func TestCacheViewsLifecyclePermissionsAndFallbacks(t *testing.T) {
	shareDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(shareDir, "vault", "snes", "rpg"), 0o755); err != nil {
		t.Fatal(err)
	}
	romFile := filepath.Join(shareDir, "vault", "snes", "rpg", "Chrono Trigger (USA).sfc")
	if err := os.WriteFile(romFile, []byte("chrono-v1-bytes-000000000000000000000000"), 0o644); err != nil {
		t.Fatal(err)
	}
	otherFile := filepath.Join(shareDir, "vault", "snes", "fzero.sfc")
	if err := os.WriteFile(otherFile, bytes.Repeat([]byte("z"), 40), 0o644); err != nil {
		t.Fatal(err)
	}
	thirdFile := filepath.Join(shareDir, "vault", "snes", "starfox.sfc")
	if err := os.WriteFile(thirdFile, bytes.Repeat([]byte("s"), 40), 0o644); err != nil {
		t.Fatal(err)
	}

	type chownCall struct {
		path string
		uid  int
		gid  int
	}
	var (
		chownMu   sync.Mutex
		chowns    []chownCall
		failChown atomic.Bool
	)
	baseDir := t.TempDir()
	cacheDir := filepath.Join(baseDir, "cache")
	viewsDir := filepath.Join(baseDir, "views")

	cc := &countingConnector{inner: NewDirConnector(shareDir)}
	m := newTestManager(t, cc, func(o *Options) {
		o.CacheDir = cacheDir
		o.ViewsDir = viewsDir
		o.MaxCacheBytes = 90
		o.Chown = func(p string, uid, gid int) error {
			if failChown.Load() {
				return errors.New("injected chown failure")
			}
			chownMu.Lock()
			chowns = append(chowns, chownCall{path: p, uid: uid, gid: gid})
			chownMu.Unlock()
			if os.Geteuid() == 0 {
				return os.Chown(p, uid, gid)
			}
			return nil
		}
	})
	ctx := context.Background()

	v, err := m.Add(ctx, Library{Name: "NAS", Host: "198.51.100.10", Share: "games", Folder: "vault"})
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if err := m.Assign("games", "roms", v.ID, "snes"); err != nil {
		t.Fatalf("Assign: %v", err)
	}

	// With nil GIDOf, Open(keep: true) caches the file but creates no view.
	fNoGID, err := m.Open(ctx, "games", "roms", "rpg/Chrono Trigger (USA).sfc", true)
	if err != nil {
		t.Fatalf("Open without GIDOf: %v", err)
	}
	if vp := viewPathOf(t, fNoGID); vp != "" {
		t.Errorf("ViewPath with nil GIDOf = %q, want empty", vp)
	}
	_ = fNoGID.Close()
	if _, err := os.Stat(viewsDir); !os.IsNotExist(err) {
		t.Errorf("views dir created when GIDOf is nil: %v", err)
	}

	// GIDOf returning false also makes no view.
	m.SetGIDOf(func(string) (uint32, bool) { return 0, false })
	fFalseGID, err := m.Open(ctx, "games", "roms", "rpg/Chrono Trigger (USA).sfc", true)
	if err != nil {
		t.Fatalf("Open with GIDOf=false: %v", err)
	}
	if vp := viewPathOf(t, fFalseGID); vp != "" {
		t.Errorf("ViewPath with GIDOf=false = %q, want empty", vp)
	}
	_ = fFalseGID.Close()

	// Uncached Open(keep: false) never creates a view.
	m.SetGIDOf(func(addonID string) (uint32, bool) {
		if addonID == "games" {
			return 3100, true
		}
		return 0, false
	})
	fUncached, err := m.Open(ctx, "games", "roms", "rpg/Chrono Trigger (USA).sfc", false)
	if err != nil {
		t.Fatalf("Open(keep: false): %v", err)
	}
	if vp := viewPathOf(t, fUncached); vp != "" {
		t.Errorf("uncached ViewPath = %q, want empty", vp)
	}
	_ = fUncached.Close()

	// Cached Open(keep: true) with GIDOf creates a hard-linked view with exact relative path and modes.
	fView, err := m.Open(ctx, "games", "roms", "rpg/Chrono Trigger (USA).sfc", true)
	if err != nil {
		t.Fatalf("Open with GIDOf: %v", err)
	}
	wantView := filepath.Join(viewsDir, "games", "roms", "rpg", "Chrono Trigger (USA).sfc")
	if got := viewPathOf(t, fView); got != wantView {
		t.Fatalf("ViewPath = %q, want %q", got, wantView)
	}
	_ = fView.Close()
	if cc.opens.Load() != 2 {
		// 1 from initial keep fetch + 1 from uncached Open(keep: false); view open hit the cache.
		t.Fatalf("remote opens = %d, want 2", cc.opens.Load())
	}

	// Check hard link inode identity, contents, and modes.
	dataPath := filepath.Join(cacheDir, v.ID, cacheKey(v.ID, "vault/snes/rpg/Chrono Trigger (USA).sfc"))
	fiData, err := os.Stat(dataPath)
	if err != nil {
		t.Fatalf("stat cache data: %v", err)
	}
	fiLink, err := os.Stat(wantView)
	if err != nil {
		t.Fatalf("stat view link: %v", err)
	}
	if !os.SameFile(fiData, fiLink) {
		t.Error("view file is not a hard link to the cache data file")
	}
	if fiLink.Mode().Perm() != 0o444 {
		t.Errorf("view link mode = %o, want 0444", fiLink.Mode().Perm())
	}
	if got, err := os.ReadFile(wantView); err != nil || string(got) != "chrono-v1-bytes-000000000000000000000000" {
		t.Errorf("view content = %q (err=%v)", got, err)
	}
	if fi, err := os.Stat(viewsDir); err != nil {
		t.Errorf("stat views root: %v", err)
	} else if fi.Mode().Perm() != 0o711 {
		t.Errorf("views root mode = %o, want 0711", fi.Mode().Perm())
	}
	for _, dir := range []string{
		filepath.Join(viewsDir, "games"),
		filepath.Join(viewsDir, "games", "roms"),
		filepath.Join(viewsDir, "games", "roms", "rpg"),
	} {
		if fi, err := os.Stat(dir); err != nil {
			t.Errorf("stat view dir %s: %v", dir, err)
		} else if fi.Mode().Perm() != 0o750 {
			t.Errorf("view dir %s mode = %o, want 0750", dir, fi.Mode().Perm())
		}
	}

	// Verify injected Chown received root:0 on views root and root:3100 on view subfolders.
	chownMu.Lock()
	sawChown := map[chownCall]bool{}
	for _, c := range chowns {
		sawChown[c] = true
	}
	chownMu.Unlock()
	for _, want := range []chownCall{
		{path: viewsDir, uid: 0, gid: 0},
		{path: filepath.Join(viewsDir, "games"), uid: 0, gid: 3100},
		{path: filepath.Join(viewsDir, "games", "roms"), uid: 0, gid: 3100},
		{path: filepath.Join(viewsDir, "games", "roms", "rpg"), uid: 0, gid: 3100},
	} {
		if !sawChown[want] {
			t.Errorf("missing expected chown call %+v", want)
		}
	}

	// Refetch replacing the file updates the view link to the new inode and content.
	if err := os.WriteFile(romFile, []byte("chrono-v2-bytes-111111111111111111111111"), 0o644); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(10 * time.Second)
	if err := os.Chtimes(romFile, later, later); err != nil {
		t.Fatal(err)
	}
	fReplaced, err := m.Open(ctx, "games", "roms", "rpg/Chrono Trigger (USA).sfc", true)
	if err != nil {
		t.Fatalf("Open replaced: %v", err)
	}
	if vp := viewPathOf(t, fReplaced); vp != wantView {
		t.Fatalf("replaced ViewPath = %q, want %q", vp, wantView)
	}
	_ = fReplaced.Close()
	if got, err := os.ReadFile(wantView); err != nil || string(got) != "chrono-v2-bytes-111111111111111111111111" {
		t.Errorf("view content after refetch = %q (err=%v), want v2", got, err)
	}

	// Eviction removes the evicted entry's view link (limit is 90; 40 + 40 + 40 evicts chrono).
	f2, err := m.Open(ctx, "games", "roms", "fzero.sfc", true)
	if err != nil {
		t.Fatalf("Open fzero: %v", err)
	}
	fzeroView := viewPathOf(t, f2)
	_ = f2.Close()
	f3, err := m.Open(ctx, "games", "roms", "starfox.sfc", true)
	if err != nil {
		t.Fatalf("Open starfox: %v", err)
	}
	starfoxView := viewPathOf(t, f3)
	_ = f3.Close()
	if _, err := os.Stat(wantView); !os.IsNotExist(err) {
		t.Errorf("evicted file's view link still exists: %v", err)
	}
	if _, err := os.Stat(fzeroView); err != nil {
		t.Errorf("kept file fzero view missing: %v", err)
	}

	// Forget removes the file's view link and cache entry.
	if err := m.Forget("games", "roms", "fzero.sfc"); err != nil {
		t.Fatalf("Forget fzero: %v", err)
	}
	if _, err := os.Stat(fzeroView); !os.IsNotExist(err) {
		t.Errorf("forgotten file's view link still exists: %v", err)
	}

	// DropViews removes the add-on's views/<addonID> folder without evicting the cached file.
	if err := m.DropViews("games"); err != nil {
		t.Fatalf("DropViews: %v", err)
	}
	if _, err := os.Stat(filepath.Join(viewsDir, "games")); !os.IsNotExist(err) {
		t.Errorf("views/games still exists after DropViews: %v", err)
	}
	if !m.Kept("games", "roms", "starfox.sfc") {
		t.Error("DropViews evicted cached starfox.sfc")
	}

	// Reopening starfox rebuilds its view from the cache without fetching from the share.
	opensBefore := cc.opens.Load()
	f3Again, err := m.Open(ctx, "games", "roms", "starfox.sfc", true)
	if err != nil {
		t.Fatalf("reopen starfox: %v", err)
	}
	if vp := viewPathOf(t, f3Again); vp != starfoxView {
		t.Errorf("rebuilt ViewPath = %q, want %q", vp, starfoxView)
	}
	_ = f3Again.Close()
	if cc.opens.Load() != opensBefore {
		t.Error("rebuilding view after DropViews fetched from share")
	}

	// Clear removes all view links and cached files.
	if err := m.Clear(); err != nil {
		t.Fatalf("Clear: %v", err)
	}
	if _, err := os.Stat(starfoxView); !os.IsNotExist(err) {
		t.Errorf("view link survived Clear: %v", err)
	}

	// Re-open to create a view, then test UnassignAddon removes views/<addonID>.
	fUnassign, err := m.Open(ctx, "games", "roms", "starfox.sfc", true)
	if err != nil {
		t.Fatalf("Open before UnassignAddon: %v", err)
	}
	if viewPathOf(t, fUnassign) == "" {
		t.Fatal("expected view before UnassignAddon")
	}
	_ = fUnassign.Close()
	if err := m.UnassignAddon("games"); err != nil {
		t.Fatalf("UnassignAddon: %v", err)
	}
	if _, err := os.Stat(filepath.Join(viewsDir, "games")); !os.IsNotExist(err) {
		t.Errorf("views/games survived UnassignAddon: %v", err)
	}

	// View creation failure (e.g. chown/link failure) serves the file cleanly without a view.
	if err := m.Assign("games", "roms", v.ID, "snes"); err != nil {
		t.Fatalf("re-Assign: %v", err)
	}
	failChown.Store(true)
	fFallback, err := m.Open(ctx, "games", "roms", "starfox.sfc", true)
	if err != nil {
		t.Fatalf("Open with failing view chown: %v", err)
	}
	if vp := viewPathOf(t, fFallback); vp != "" {
		t.Errorf("expected empty ViewPath on view failure, got %q", vp)
	}
	if got := readAllLibraryFile(t, fFallback); !bytes.Equal(got, bytes.Repeat([]byte("s"), 40)) {
		t.Errorf("fallback read returned wrong data")
	}

	// Removing the library removes its view links along with its cache entries.
	failChown.Store(false)
	fRem, err := m.Open(ctx, "games", "roms", "starfox.sfc", true)
	if err != nil {
		t.Fatalf("Open before Remove: %v", err)
	}
	remView := viewPathOf(t, fRem)
	if remView == "" {
		t.Fatal("expected view before Remove")
	}
	_ = fRem.Close()
	if err := m.Remove(v.ID); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if _, err := os.Stat(remView); !os.IsNotExist(err) {
		t.Errorf("view link survived Remove: %v", err)
	}
}

func TestCacheKeyedByRequestedPathThroughShareLink(t *testing.T) {
	shareDir := t.TempDir()
	payload := []byte("rom reached through a link")
	if err := os.MkdirAll(filepath.Join(shareDir, "real"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(shareDir, "real", "game.gba"), payload, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("real/game.gba", filepath.Join(shareDir, "link.gba")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	m := newTestManager(t, NewDirConnector(shareDir))
	ctx := context.Background()
	v, err := m.Add(ctx, Library{Name: "NAS", Host: "198.51.100.10", Share: "games"})
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if err := m.Assign("games", "roms", v.ID, ""); err != nil {
		t.Fatalf("Assign: %v", err)
	}
	f, err := m.Open(ctx, "games", "roms", "link.gba", true)
	if err != nil {
		t.Fatalf("Open through link: %v", err)
	}
	if got := readAllLibraryFile(t, f); !bytes.Equal(got, payload) {
		t.Fatalf("payload = %q, want %q", got, payload)
	}
	if !m.Kept("games", "roms", "link.gba") {
		t.Error("file kept through a link is not reported Kept by the requested path")
	}
	if !m.KeptNames("games", "roms", "")["link.gba"] {
		t.Error("KeptNames misses the file kept through a link")
	}
	ents, _, err := m.List(ctx, "games", "roms", "", "", 0)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	for _, e := range ents {
		if want := e.Name == "link.gba"; e.Kept != want {
			t.Errorf("List entry %q Kept = %v, want %v", e.Name, e.Kept, want)
		}
	}
	if st, err := m.Stat(ctx, "games", "roms", "link.gba"); err != nil || !st.Kept {
		t.Errorf("Stat(link.gba) = %+v, %v; want Kept", st, err)
	}
	if err := m.Forget("games", "roms", "link.gba"); err != nil {
		t.Fatalf("Forget: %v", err)
	}
	if m.Kept("games", "roms", "link.gba") {
		t.Error("Forget left the file kept")
	}
}

// A file the add-on holds open is never evicted (a core may reopen its path on a disk swap), a
// Forget of it waits for the last Close, and an owner's Clear unlinks it so the open copy stays whole.
func TestCacheOpenFilesStayUntilClosed(t *testing.T) {
	shareDir := t.TempDir()
	for _, name := range []string{"a.d64", "b.d64", "c.d64"} {
		if err := os.WriteFile(filepath.Join(shareDir, name), bytes.Repeat([]byte{name[0]}, 40), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	baseDir := t.TempDir()
	m, err := New(Options{
		ConfigPath:    filepath.Join(baseDir, "libraries.json"),
		CacheDir:      filepath.Join(baseDir, "cache"),
		ViewsDir:      filepath.Join(baseDir, "views"),
		Connector:     NewDirConnector(shareDir),
		MaxCacheBytes: 100,
		FreeSpace:     func(string) (int64, error) { return 10 << 30, nil },
		GIDOf:         func(string) (uint32, bool) { return uint32(os.Getgid()), true },
		Chown:         func(string, int, int) error { return nil },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer m.Close()
	ctx := context.Background()
	v, err := m.Add(ctx, Library{Name: "Games", Host: "198.51.100.10", Share: "games"})
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if err := m.Assign("emu", "roms", v.ID, ""); err != nil {
		t.Fatalf("Assign: %v", err)
	}

	// A and B (80/100) both held open: C (40) cannot evict either, so it is served without caching.
	fa, err := m.Open(ctx, "emu", "roms", "a.d64", true)
	if err != nil {
		t.Fatalf("Open a: %v", err)
	}
	fb, err := m.Open(ctx, "emu", "roms", "b.d64", true)
	if err != nil {
		t.Fatalf("Open b: %v", err)
	}
	pathA := viewPathOf(t, fa)
	if pathA == "" {
		t.Fatal("no view path for a")
	}
	fc, err := m.Open(ctx, "emu", "roms", "c.d64", true)
	if err != nil {
		t.Fatalf("Open c: %v", err)
	}
	if got := readAllLibraryFile(t, fc); !bytes.Equal(got, bytes.Repeat([]byte{'c'}, 40)) {
		t.Fatalf("c payload = %q", got)
	}
	if !m.Kept("emu", "roms", "a.d64") || !m.Kept("emu", "roms", "b.d64") {
		t.Fatal("an open kept file was evicted")
	}
	if m.Kept("emu", "roms", "c.d64") {
		t.Error("c was cached although every entry is open")
	}
	if _, err := os.Stat(pathA); err != nil {
		t.Fatalf("a's view path went while open: %v", err)
	}

	// Forget of an open file waits for the last Close; meanwhile it no longer counts as kept.
	if err := m.Forget("emu", "roms", "a.d64"); err != nil {
		t.Fatalf("Forget a: %v", err)
	}
	if m.Kept("emu", "roms", "a.d64") {
		t.Error("forgotten file still marked kept")
	}
	if _, err := os.Stat(pathA); err != nil {
		t.Fatalf("a's view path went before Close: %v", err)
	}
	_ = fa.Close()
	if _, err := os.Stat(pathA); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a's view path survived the last Close after Forget: %v", err)
	}

	// Once B is closed it can be evicted again: C now gets cached.
	_ = fb.Close()
	fc2, err := m.Open(ctx, "emu", "roms", "c.d64", true)
	if err != nil {
		t.Fatalf("re-open c: %v", err)
	}
	if !m.Kept("emu", "roms", "c.d64") {
		t.Error("c not cached once B was closed")
	}

	// The owner's Clear unlinks C while it is open; the open copy still reads whole.
	if err := m.Clear(); err != nil {
		t.Fatalf("Clear: %v", err)
	}
	if got := readAllLibraryFile(t, fc2); !bytes.Equal(got, bytes.Repeat([]byte{'c'}, 40)) {
		t.Errorf("open copy after Clear = %q", got)
	}
}

// A share that stops answering without closing the connection (a NAS gone from the network) holds a
// listing or stat only for OpTimeout: List answers unreachable and a kept file opens from the cache.
func TestSilentShareTimesOutAndKeptFileServes(t *testing.T) {
	shareDir := t.TempDir()
	payload := []byte("kept before the share went quiet")
	if err := os.WriteFile(filepath.Join(shareDir, "game.d64"), payload, 0o644); err != nil {
		t.Fatal(err)
	}
	dirConn := NewDirConnector(shareDir)
	var silent atomic.Bool
	hang := func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
	gone := make(chan struct{})
	t.Cleanup(func() { close(gone) })
	conn := fakeConnector{connect: func(ctx context.Context, lib Library) (Share, error) {
		if silent.Load() {
			return nil, hang(ctx)
		}
		sh, err := dirConn.Connect(ctx, lib)
		if err != nil {
			return nil, err
		}
		return &fakeShare{
			readDir: func(ctx context.Context, p string) ([]Entry, error) {
				if silent.Load() {
					return nil, hang(ctx)
				}
				return sh.ReadDir(ctx, p)
			},
			stat: func(ctx context.Context, p string) (Entry, error) {
				if silent.Load() {
					return Entry{}, hang(ctx)
				}
				return sh.Stat(ctx, p)
			},
			open: sh.Open,
			close: func() error {
				if silent.Load() {
					<-gone // a silent share's goodbye never comes back
				}
				return sh.Close()
			},
		}, nil
	}}
	m := newTestManager(t, conn, func(o *Options) { o.OpTimeout = 200 * time.Millisecond })
	ctx := context.Background()
	v, err := m.Add(ctx, Library{Name: "NAS", Host: "198.51.100.10", Share: "games"})
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if err := m.Assign("emu", "roms", v.ID, ""); err != nil {
		t.Fatalf("Assign: %v", err)
	}
	f, err := m.Open(ctx, "emu", "roms", "game.d64", true)
	if err != nil {
		t.Fatalf("online Open: %v", err)
	}
	_ = f.Close()

	silent.Store(true)
	start := time.Now()
	if _, _, err := m.List(ctx, "emu", "roms", "", "", 0); !errors.Is(err, serve.ErrLibraryUnreachable) {
		t.Errorf("List on a silent share = %v, want unreachable", err)
	}
	if _, err := m.Stat(ctx, "emu", "roms", "game.d64"); !errors.Is(err, serve.ErrLibraryUnreachable) {
		t.Errorf("Stat on a silent share = %v, want unreachable", err)
	}
	f, err = m.Open(ctx, "emu", "roms", "game.d64", true)
	if err != nil {
		t.Fatalf("Open(keep) on a silent share: %v", err)
	}
	if got := readAllLibraryFile(t, f); !bytes.Equal(got, payload) {
		t.Errorf("payload = %q", got)
	}
	if el := time.Since(start); el > 5*time.Second {
		t.Errorf("silent share held the calls %v", el)
	}
}
