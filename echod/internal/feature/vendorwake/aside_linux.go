package vendorwake

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// A store with room for hardly more than one system (the 2019 Echo Dot 3rd gen's) can be too full to
// build an update in while it also holds Amazon's wake engine (techo5-dot#189). The engine's folder can
// then be set aside in memory for the minutes that takes: a checked copy in a tmpfs is mounted over the
// folder, the engine is started again from it, and only then do the files on the flash go. The words
// keep listening, and nothing that looks for the copy misses it.
//
// PutBack writes the files to the flash again beside the folder, and puts them in its place once they are
// all there. Until then the copy in memory is the only one: a power cut in between loses it. What the
// unit's own Fire OS has is copied again at the next start; words imported from a file are not.

const (
	// backName is a whole copy written back to the flash and not yet in the folder's place; with
	// partSuffix it is one still being written.
	backName   = DirName + ".back"
	partSuffix = ".part"

	// asideSlack is the tmpfs's room beyond the files' bytes, for its folders and the last pages.
	asideSlack = 2 << 20
)

var (
	// asideDir is where the tmpfs with the copy is mounted.
	asideDir = "/run/techo5/vendor-wake-aside"

	// The mounts, swapped in tests that cannot mount.
	mountTmpfs = func(dir string, size int64) error {
		return unix.Mount("tmpfs", dir, "tmpfs", unix.MS_NOSUID|unix.MS_NODEV, fmt.Sprintf("mode=0755,size=%d", size))
	}
	mountOver = func(src, dst string) error { return unix.Mount(src, dst, "", unix.MS_BIND, "") }
	// unmount is lazy: a helper that still has files of the mount open does not hold it up.
	unmount = func(dir string) error { return unix.Unmount(dir, unix.MNT_DETACH|unix.UMOUNT_NOFOLLOW) }
	// mounted is whether dir is a mount point of its own.
	mounted = func(dir string) bool {
		var at, up unix.Stat_t
		if unix.Lstat(dir, &at) != nil || unix.Lstat(filepath.Dir(dir), &up) != nil {
			return false
		}
		return at.Dev != up.Dev
	}

	// engineStopWait bounds how long an engine is waited for before its files are taken from under it.
	engineStopWait = 15 * time.Second
)

// Aside is the store's wake engine files while they are set aside (SetAside).
type Aside struct {
	store string
	mu    sync.Mutex
	done  bool
	lock  func() // lets go of the adopt lock; nil while it is not held
}

// StoreFilesDir is the folder in store that SetAside sets aside.
func StoreFilesDir(store string) string { return filepath.Join(filepath.Clean(store), DirName) }

// IsAside is whether the store's copy is in memory, or not yet back in its place on the flash.
func IsAside(store string) bool {
	store = filepath.Clean(store)
	_, err := os.Lstat(filepath.Join(store, backName))
	return err == nil || mounted(StoreFilesDir(store))
}

// SetAside moves the store's copy of Amazon's engine into memory and frees its room on the flash. On an
// error the files are on the flash as they were, or IsAside says that they are not. The caller must call
// PutBack.
func SetAside(ctx context.Context, store string) (*Aside, error) {
	store = filepath.Clean(store)
	dir := StoreFilesDir(store)
	lock, err := tryAdoptLock(store)
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			lock()
		}
	}()
	if fi, err := os.Lstat(dir); err != nil {
		return nil, err
	} else if !fi.IsDir() {
		return nil, fmt.Errorf("%s is not a folder", dir)
	}
	if mounted(dir) || mounted(asideDir) {
		return nil, errors.New("the vendor engine is set aside already")
	}
	if _, err := os.Stat(filepath.Join(dir, ManifestName)); err != nil {
		return nil, err
	}
	size, err := TreeBytes(dir)
	if err != nil {
		return nil, err
	}
	// The folder on the flash, still reached through this once the copy is mounted over it.
	flash, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer flash.Close()
	if err := os.MkdirAll(asideDir, 0o755); err != nil {
		return nil, err
	}
	if err := mountTmpfs(asideDir, size+asideSlack); err != nil {
		return nil, fmt.Errorf("making room in memory: %w", err)
	}
	defer func() {
		if !ok {
			unmount(asideDir)
		}
	}()
	if err := copyTree(ctx, dir, asideDir); err != nil {
		return nil, fmt.Errorf("copying to memory: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := mountOver(asideDir, dir); err != nil {
		return nil, fmt.Errorf("mounting the copy in memory: %w", err)
	}
	// The flash gives a file's room back only once nothing has it open: the engine goes first, and comes
	// up again from the copy.
	err = restartEngines(engineStopWait)
	if err == nil {
		err = ctx.Err() // the last moment nothing has gone from the flash yet
	}
	if err != nil {
		unmount(dir)
		restartEngines(engineStopWait)
		return nil, err
	}
	a := &Aside{store: store, lock: lock}
	ok = true
	// From here the copy in memory is the one that counts. The list of languages stays on the flash, so a
	// start after a power cut copies them from the unit's Fire OS again.
	if err := emptyRoot(flash, WantName); err != nil {
		return nil, errors.Join(fmt.Errorf("freeing the flash: %w", err), a.PutBack())
	}
	unix.Sync()
	slog.Info("vendor wake: the engine's files are in memory while an update is built", "bytes", size)
	return a, nil
}

// PutBack writes the files to the flash again and ends the copy in memory. Where it fails (no room) the copy
// stays in use, the adopt lock is let go, and PutBack can be called again, as RecoverAside can; once the files
// are back it does nothing more.
func (a *Aside) PutBack() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.done {
		return nil
	}
	if a.lock == nil {
		lock, err := tryAdoptLock(a.store)
		if err != nil {
			return err
		}
		a.lock = lock
	}
	defer func() {
		a.lock()
		a.lock = nil
	}()
	if IsAside(a.store) { // not put back by RecoverAside meanwhile
		if err := putBack(a.store); err != nil {
			return err
		}
	}
	a.done = true
	return nil
}

// RecoverAside finishes what a daemon that ended between SetAside and PutBack left: it puts the files back
// from the copy in memory, or from one already whole on the flash. Called at the start, when nothing else of an
// update is in the store any more, and again while IsAside.
func RecoverAside(store string) {
	store = filepath.Clean(store)
	dir := StoreFilesDir(store)
	_, err := os.Lstat(filepath.Join(store, backName))
	back := err == nil
	_, err = os.Lstat(filepath.Join(store, backName+partSuffix))
	if !back && err != nil && !mounted(dir) && !mounted(asideDir) {
		return
	}
	lock, err := tryAdoptLock(store)
	if err != nil {
		slog.Warn("vendor wake: files set aside for an update wait for the next start", "why", err)
		return
	}
	defer lock()
	switch {
	case back || mounted(dir):
		if err := putBack(store); err != nil {
			slog.Error("vendor wake: the engine's files could not be put back after an update", "err", err)
			return
		}
		slog.Info("vendor wake: put the engine's files back after an update that was cut off")
	default: // a copy that was never used, or never finished
		if mounted(asideDir) {
			unmount(asideDir)
		}
		os.RemoveAll(filepath.Join(store, backName+partSuffix))
	}
}

// putBack writes the copy in memory to the flash (unless a whole one is there already) and puts it in the
// folder's place. Called with the adopt lock held.
func putBack(store string) error {
	dir, back := StoreFilesDir(store), filepath.Join(store, backName)
	part := back + partSuffix
	if _, err := os.Lstat(back); errors.Is(err, fs.ErrNotExist) {
		if !mounted(dir) {
			return errors.New("there is no copy of Amazon's wake engine in memory")
		}
		if err := os.RemoveAll(part); err != nil {
			return err
		}
		if err := copyTree(context.Background(), dir, part); err != nil {
			os.RemoveAll(part)
			unix.Sync()
			return fmt.Errorf("writing Amazon's wake engine back: %w", err)
		}
		unix.Sync()
		if err := os.Rename(part, back); err != nil {
			os.RemoveAll(part)
			return err
		}
		unix.Sync()
	} else if err != nil {
		return err
	}
	// Whole and on the flash: from here every step that is cut off is finished by RecoverAside.
	if mounted(dir) {
		if err := unmount(dir); err != nil {
			return fmt.Errorf("unmounting the copy in memory: %w", err)
		}
		if mounted(dir) {
			return errors.New("the copy in memory is still mounted")
		}
	}
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if err := os.Rename(back, dir); err != nil {
		return err
	}
	unix.Sync()
	if err := restartEngines(engineStopWait); err != nil {
		slog.Warn("vendor wake: the engine still runs from memory", "err", err)
	}
	if mounted(asideDir) {
		unmount(asideDir)
	}
	return nil
}

// tryAdoptLock is acquireAdoptLock without waiting: a copy being made right now is not set aside.
func tryAdoptLock(store string) (func(), error) {
	f, err := os.OpenFile(filepath.Join(store, adoptLockName), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("the vendor engine is being copied: %w", err)
	}
	return func() {
		syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
	}, nil
}

// emptyRoot removes everything in root but keep.
func emptyRoot(root *os.Root, keep string) error {
	d, err := root.Open(".")
	if err != nil {
		return err
	}
	names, err := d.Readdirnames(-1)
	d.Close()
	if err != nil {
		return err
	}
	for _, n := range names {
		if n == keep {
			continue
		}
		if err := root.RemoveAll(n); err != nil {
			return err
		}
	}
	return nil
}

type inode struct{ dev, ino uint64 }

func inodeOf(fi fs.FileInfo) (inode, *syscall.Stat_t, error) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return inode{}, nil, errors.New("no file status")
	}
	return inode{uint64(st.Dev), uint64(st.Ino)}, st, nil
}

// TreeBytes is what a tree's files take in a tmpfs, whole pages, a file of several names once.
func TreeBytes(dir string) (int64, error) {
	seen := map[inode]bool{}
	var n int64
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		n += 4096
		if !fi.Mode().IsRegular() {
			return nil
		}
		id, _, err := inodeOf(fi)
		if err != nil || seen[id] {
			return err
		}
		seen[id] = true
		n += (fi.Size() + 4095) &^ 4095
		return nil
	})
	return n, err
}

// copyTree copies src into dst (made when missing) with owners, modes, times, symbolic links and files of
// several names as they are, and reads every file back. Anything but files, folders and links stops it.
func copyTree(ctx context.Context, src, dst string) error {
	links := map[inode]string{}
	type folder struct {
		path string
		fi   fs.FileInfo
	}
	var folders []folder
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		to := filepath.Join(dst, rel)
		fi, err := d.Info()
		if err != nil {
			return err
		}
		id, st, err := inodeOf(fi)
		if err != nil {
			return err
		}
		switch {
		case fi.IsDir():
			if err := os.Mkdir(to, 0o700); err != nil && !(rel == "." && errors.Is(err, fs.ErrExist)) {
				return err
			}
			folders = append(folders, folder{to, fi})
			return os.Lchown(to, int(st.Uid), int(st.Gid))
		case fi.Mode()&fs.ModeSymlink != 0:
			at, err := os.Readlink(p)
			if err != nil {
				return err
			}
			if err := os.Symlink(at, to); err != nil {
				return err
			}
			return os.Lchown(to, int(st.Uid), int(st.Gid))
		case fi.Mode().IsRegular():
			if first, ok := links[id]; ok {
				return os.Link(first, to)
			}
			links[id] = to
			if err := copyFile(p, to, fi); err != nil {
				return err
			}
			if err := os.Lchown(to, int(st.Uid), int(st.Gid)); err != nil {
				return err
			}
			if err := os.Chmod(to, fi.Mode().Perm()); err != nil {
				return err
			}
			return os.Chtimes(to, fi.ModTime(), fi.ModTime())
		}
		return fmt.Errorf("%s is not a file, a folder or a link", rel)
	})
	if err != nil {
		return err
	}
	// Folders last, the deepest first: making a file in one changes its time.
	for i := len(folders) - 1; i >= 0; i-- {
		f := folders[i]
		if err := os.Chmod(f.path, f.fi.Mode().Perm()); err != nil {
			return err
		}
		if err := os.Chtimes(f.path, f.fi.ModTime(), f.fi.ModTime()); err != nil {
			return err
		}
	}
	return nil
}

func copyFile(src, dst string, fi fs.FileInfo) (err error) {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := out.Close(); err == nil {
			err = cerr
		}
	}()
	want := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, want), in)
	if err != nil {
		return err
	}
	if n != fi.Size() {
		return fmt.Errorf("%s changed while it was copied", src)
	}
	if err := out.Sync(); err != nil {
		return err
	}
	if _, err := out.Seek(0, io.SeekStart); err != nil {
		return err
	}
	got := sha256.New()
	if _, err := io.Copy(got, out); err != nil {
		return err
	}
	if !bytes.Equal(got.Sum(nil), want.Sum(nil)) {
		return fmt.Errorf("%s read back wrong", strings.TrimPrefix(dst, "/"))
	}
	return nil
}
