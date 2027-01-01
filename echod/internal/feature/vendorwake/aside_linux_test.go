package vendorwake

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/sandbox"
)

// asideStore is a store with a small copy of the engine: files, a hard link, a symbolic link, modes.
// Mounting takes root, so the mounts are stood in for: a folder mounted over is moved to <dir>.under and a
// copy put in its place, which an os.Root opened before still sees as the kernel would show it. With
// TECHO5_REAL_MOUNTS=1 (under unshare -rm) the kernel's own are used.
func asideStore(t *testing.T) string {
	t.Helper()
	store := t.TempDir()
	dir := filepath.Join(store, DirName)
	for name, body := range map[string]string{
		ManifestName: `{"version":1}`, WantName: "de-DE\n",
		"system/lib/libpryon.so": strings.Repeat("engine", 9000), "system/bin/linker": "linker",
		"system/local/models/keyword/de-DE/ZIGGY/pryon.manifest": "imported",
	} {
		p := filepath.Join(dir, name)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	os.Chmod(filepath.Join(dir, "system/bin/linker"), 0o755)
	os.Link(filepath.Join(dir, "system/lib/libpryon.so"), filepath.Join(dir, "system/lib/libpryon.AMAZON.so"))
	os.Symlink("../lib", filepath.Join(dir, "system/bin/lib"))
	old := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	os.Chtimes(filepath.Join(dir, "system/lib/libpryon.so"), old, old)

	was := asideDir
	asideDir = filepath.Join(t.TempDir(), "aside")
	t.Cleanup(func() { asideDir = was })
	if os.Getenv("TECHO5_REAL_MOUNTS") == "1" {
		t.Cleanup(func() { unmount(dir); unmount(asideDir) })
		return store
	}
	mt, mo, um, md := mountTmpfs, mountOver, unmount, mounted
	t.Cleanup(func() { mountTmpfs, mountOver, unmount, mounted = mt, mo, um, md })
	on := map[string]bool{}
	mounted = func(d string) bool { return on[d] }
	mountTmpfs = func(d string, _ int64) error { on[d] = true; return nil }
	mountOver = func(src, dst string) error {
		if err := os.Rename(dst, dst+".under"); err != nil {
			return err
		}
		on[dst] = true
		return copyTree(context.Background(), src, dst)
	}
	unmount = func(d string) error {
		on[d] = false
		if err := os.RemoveAll(d); err != nil {
			return err
		}
		if err := os.Rename(d+".under", d); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	return store
}

// tree is a folder's every file, as a string to compare: type and mode, time, content.
func tree(t *testing.T, dir string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.Walk(dir, func(p string, fi os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		b.WriteString(rel + " " + fi.Mode().String() + " ")
		switch {
		case fi.Mode().IsRegular():
			c, _ := os.ReadFile(p)
			b.WriteString(fi.ModTime().String() + " " + string(c[:min(len(c), 20)]))
			b.WriteString(" names " + string(rune('0'+fi.Sys().(*syscall.Stat_t).Nlink)))
		case fi.Mode()&os.ModeSymlink != 0:
			at, _ := os.Readlink(p)
			b.WriteString(at)
		}
		b.WriteString("\n")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// onFlash is what the folder holds on the flash while a copy is mounted over it.
func onFlash(t *testing.T, r *os.Root) []string {
	t.Helper()
	d, err := r.Open(".")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	names, _ := d.Readdirnames(-1)
	return names
}

func TestWakeFilesSetAsideAndPutBack(t *testing.T) {
	store := asideStore(t)
	dir := StoreFilesDir(store)
	before := tree(t, dir)
	flash, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer flash.Close()
	a, err := SetAside(context.Background(), store)
	if err != nil {
		t.Fatal(err)
	}
	if got := tree(t, dir); got != before {
		t.Errorf("while aside the folder reads\n%s\nwant\n%s", got, before)
	}
	if got := onFlash(t, flash); len(got) != 1 || got[0] != WantName {
		t.Errorf("the flash still holds %v, want only %s", got, WantName)
	}
	if _, err := SetAside(context.Background(), store); err == nil {
		t.Error("set aside twice")
	}
	for range 2 {
		if err := a.PutBack(); err != nil {
			t.Fatal(err)
		}
	}
	if got := tree(t, dir); got != before {
		t.Errorf("put back\n%s\nwant\n%s", got, before)
	}
	if mounted(dir) || mounted(asideDir) {
		t.Error("the copy in memory is still mounted")
	}
	left, _ := os.ReadDir(store)
	for _, e := range left {
		if e.Name() != DirName && e.Name() != adoptLockName {
			t.Errorf("left in the store: %s", e.Name())
		}
	}
	// The lock is let go: the next one works.
	if a, err = SetAside(context.Background(), store); err != nil {
		t.Fatal(err)
	}
	if err := a.PutBack(); err != nil {
		t.Fatal(err)
	}
}

func TestWakeFilesAreNotSetAsideWhereTheyCannotBe(t *testing.T) {
	t.Run("a copy is being made", func(t *testing.T) {
		store := asideStore(t)
		before := tree(t, StoreFilesDir(store))
		unlock, err := acquireAdoptLock(store)
		if err != nil {
			t.Fatal(err)
		}
		defer unlock()
		if _, err := SetAside(context.Background(), store); err == nil {
			t.Error("set aside under an adoption")
		}
		if got := tree(t, StoreFilesDir(store)); got != before {
			t.Error("the files changed")
		}
	})
	t.Run("a restart comes as it is done", func(t *testing.T) {
		store := asideStore(t)
		before := tree(t, StoreFilesDir(store))
		ctx, cancel := context.WithCancel(context.Background())
		over := mountOver
		defer func() { mountOver = over }()
		mountOver = func(src, dst string) error { cancel(); return over(src, dst) }
		if _, err := SetAside(ctx, store); !errors.Is(err, context.Canceled) {
			t.Errorf("went on: %v", err)
		}
		if got := tree(t, StoreFilesDir(store)); got != before || IsAside(store) || mounted(asideDir) {
			t.Error("the files are not as they were")
		}
	})
	t.Run("the engine does not stop", func(t *testing.T) {
		store := asideStore(t)
		before := tree(t, StoreFilesDir(store))
		was := engineStopWait
		engineStopWait = 20 * time.Millisecond
		defer func() { engineStopWait = was }()
		_, end := beginEngine(context.Background())
		defer end()
		if _, err := SetAside(context.Background(), store); err == nil {
			t.Error("set aside under a running engine")
		}
		if got := tree(t, StoreFilesDir(store)); got != before {
			t.Error("the files changed")
		}
		if mounted(StoreFilesDir(store)) || mounted(asideDir) {
			t.Error("still mounted")
		}
	})
}

func TestWakeFilesThatDoNotFitStayInUseAndGoBackLater(t *testing.T) {
	store := asideStore(t)
	dir := StoreFilesDir(store)
	before := tree(t, dir)
	a, err := SetAside(context.Background(), store)
	if err != nil {
		t.Fatal(err)
	}
	// A store that takes nothing: the folder the copy is written to cannot be made.
	roomAgain := fill(t, store)
	if err := a.PutBack(); err == nil {
		t.Fatal("put back into a store that takes nothing")
	}
	if got := tree(t, dir); got != before {
		t.Error("the copy in memory is not in use any more")
	}
	if !IsAside(store) {
		t.Error("not said to be aside")
	}
	if unlock, err := tryAdoptLock(store); err != nil {
		t.Errorf("the lock is still held: %v", err)
	} else {
		unlock()
	}
	roomAgain()
	if err := a.PutBack(); err != nil {
		t.Fatal(err)
	}
	if got := tree(t, dir); got != before {
		t.Errorf("put back\n%s\nwant\n%s", got, before)
	}
}

// fill makes the store take no new name until the function it returns is called.
func fill(t *testing.T, store string) func() {
	t.Helper()
	if os.Getuid() == 0 {
		t.Skip("root writes anywhere")
	}
	if err := os.Chmod(store, 0o555); err != nil {
		t.Fatal(err)
	}
	roomAgain := func() { os.Chmod(store, 0o755) }
	t.Cleanup(roomAgain)
	return roomAgain
}

func TestTheStartPutsBackWhatACutOffUpdateLeft(t *testing.T) {
	cut := func(t *testing.T) (store, before string) {
		store = asideStore(t)
		before = tree(t, StoreFilesDir(store))
		a, err := SetAside(context.Background(), store)
		if err != nil {
			t.Fatal(err)
		}
		a.lock() // the daemon that held it is gone
		if !IsAside(store) {
			t.Error("not said to be aside")
		}
		return store, before
	}
	t.Run("the daemon ended", func(t *testing.T) {
		store, before := cut(t)
		os.MkdirAll(filepath.Join(store, backName+partSuffix, "system"), 0o755) // half written
		RecoverAside(store)
		if got := tree(t, StoreFilesDir(store)); got != before {
			t.Errorf("got\n%s\nwant\n%s", got, before)
		}
		if mounted(StoreFilesDir(store)) || mounted(asideDir) {
			t.Error("still mounted")
		}
	})
	t.Run("the power went once all was written", func(t *testing.T) {
		store, before := cut(t)
		dir := StoreFilesDir(store)
		if err := copyTree(context.Background(), dir, filepath.Join(store, backName)); err != nil {
			t.Fatal(err)
		}
		unmount(dir) // what a restart does
		unmount(asideDir)
		RecoverAside(store)
		if got := tree(t, dir); got != before {
			t.Errorf("got\n%s\nwant\n%s", got, before)
		}
	})
	t.Run("the power went before", func(t *testing.T) {
		store, _ := cut(t)
		dir := StoreFilesDir(store)
		unmount(dir)
		unmount(asideDir)
		part := filepath.Join(store, backName+partSuffix)
		os.MkdirAll(part, 0o755)
		RecoverAside(store)
		if b, err := os.ReadFile(filepath.Join(dir, WantName)); err != nil || !bytes.Equal(b, []byte("de-DE\n")) {
			t.Errorf("the languages to copy again: %q, %v", b, err)
		}
		if _, err := os.Lstat(part); !errors.Is(err, os.ErrNotExist) {
			t.Error("half a copy left in the store")
		}
	})
	t.Run("nothing was left", func(t *testing.T) {
		store := asideStore(t)
		before := tree(t, StoreFilesDir(store))
		RecoverAside(store)
		if got := tree(t, StoreFilesDir(store)); got != before {
			t.Error("the files changed")
		}
	})
}

// An engine whose files move comes up again at once, as often as they move, and that is never a crash.
func TestARestartedEngineIsNotACrash(t *testing.T) {
	r, spawned := restartRunner(t)
	defer r.Stop()
	for i := int32(1); i <= crashCap+2; i++ {
		for end := time.Now().Add(5 * time.Second); spawned.Load() < i || !r.Ready(); {
			if time.Now().After(end) {
				t.Fatalf("engine %d never came up", i)
			}
			time.Sleep(time.Millisecond)
		}
		if err := restartEngines(5 * time.Second); err != nil {
			t.Fatal(err)
		}
	}
	if why, failed := r.Failed(); failed {
		t.Errorf("given up: %s", why)
	}
}

// restartRunner is a Runner on stand-in helpers, counting those started.
func restartRunner(t *testing.T) (*Runner, *atomic.Int32) {
	t.Helper()
	store := adoptedStore(t)
	var n atomic.Int32
	swap(t, &startSettle, time.Duration(0))
	swap(t, &spawn, func(context.Context, string, []WordSet) (helper, error) {
		n.Add(1)
		return &fakeHelper{lines: make(chan sandbox.Detection)}, nil
	})
	return Start(store, "", nil, nil), &n
}
