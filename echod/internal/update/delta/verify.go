package delta

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
)

// SumsFile is the slot's own list of its shared files and their sha256, written once the tree is proved
// (sha256sum's format). A rollback to the slot checks it first: the slot's files under /usr, /lib, /bin
// and /sbin may share inodes with the slot after it, and a rollback must not go to a tree that changed.
const SumsFile = "etc/techo5-files.sha256"

// VerifyTree checks the whole tree in root against the index: every entry there with its type, mode and
// owner, every regular file's size and sha256, every symlink's target, every hard link the same file as
// its target, and nothing in the tree the index does not name.
func VerifyTree(ctx context.Context, root *os.Root, x *Index) error {
	for _, e := range x.Entries {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		fi, err := root.Lstat(e.Path)
		if err != nil {
			return fmt.Errorf("delta: %s is missing from the new slot: %w", e.Path, err)
		}
		want := e
		if e.Type == TypeHardlink {
			t, _ := x.Lookup(e.Link)
			tfi, err := root.Lstat(e.Link)
			if err != nil || !os.SameFile(fi, tfi) {
				return fmt.Errorf("delta: %s is not a hard link to %s", e.Path, e.Link)
			}
			want = t
			want.Path = e.Path
		}
		switch want.Type {
		case TypeDir:
			if !fi.IsDir() {
				return fmt.Errorf("delta: %s is not a directory", e.Path)
			}
		case TypeSymlink:
			if fi.Mode()&fs.ModeSymlink == 0 {
				return fmt.Errorf("delta: %s is not a symlink", e.Path)
			}
			if l, err := root.Readlink(e.Path); err != nil || l != e.Link {
				return fmt.Errorf("delta: the symlink %s points to %q, not %q", e.Path, l, e.Link)
			}
		case TypeFile:
			if !fi.Mode().IsRegular() || fi.Size() != want.Size {
				return fmt.Errorf("delta: %s is not the regular file of %d bytes the index names", e.Path, want.Size)
			}
			if e.Type == TypeFile {
				if h, err := hashFile(root, e.Path); err != nil || h != want.SHA256 {
					return fmt.Errorf("delta: %s does not hash to what the index says: %w", e.Path, ErrMismatch)
				}
			}
		}
		if want.Type != TypeSymlink && unixMode(fi.Mode()) != want.Mode {
			return fmt.Errorf("delta: %s has mode %o, the index says %o", e.Path, unixMode(fi.Mode()), want.Mode)
		}
		if uid, gid, _, ok := owner(fi); ok && (uid != want.UID || gid != want.GID) {
			return fmt.Errorf("delta: %s is owned by %d:%d, the index says %d:%d", e.Path, uid, gid, want.UID, want.GID)
		}
	}
	return fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == "." {
			return nil
		}
		if _, ok := x.Lookup(p); !ok {
			return fmt.Errorf("delta: %s is in the new slot and not in the index", p)
		}
		return nil
	})
}

func hashFile(root *os.Root, p string) (string, error) {
	f, err := root.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// WriteSums writes SumsFile into the proved tree: the regular files Linkable says may be shared.
func WriteSums(root *os.Root, x *Index) error {
	var b bytes.Buffer
	for _, e := range x.Files() {
		if Linkable(e.Path) {
			fmt.Fprintf(&b, "%s  %s\n", e.SHA256, e.Path)
		}
	}
	tmp := SumsFile + TmpSuffix
	root.Remove(tmp)
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = f.Write(b.Bytes())
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = root.Chmod(tmp, 0o644)
	}
	if err == nil {
		err = root.Rename(tmp, SumsFile)
	}
	if err != nil {
		root.Remove(tmp)
	}
	return err
}

// CheckSums checks a slot against its SumsFile. found is false for a slot without one (installed from a
// tarball), which is not checked.
func CheckSums(ctx context.Context, root *os.Root) (found bool, err error) {
	f, err := root.Open(SumsFile)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return true, err
	}
	defer f.Close()
	sc := bufio.NewScanner(io.LimitReader(f, MaxIndexRaw))
	sc.Buffer(make([]byte, 0, 4096), maxLine)
	n := 0
	for sc.Scan() {
		if ctx.Err() != nil {
			return true, ctx.Err()
		}
		want, p, ok := strings.Cut(sc.Text(), "  ")
		if !ok || !usableHash(want) || ValidPath(p) != nil {
			return true, fmt.Errorf("delta: %s line %d is not a sha256sum line", SumsFile, n+1)
		}
		if n++; n > MaxEntries {
			return true, fmt.Errorf("delta: %s lists more than %d files", SumsFile, MaxEntries)
		}
		fi, err := root.Lstat(p)
		if err != nil || !fi.Mode().IsRegular() {
			return true, fmt.Errorf("delta: %s, listed in %s, is not a regular file", p, SumsFile)
		}
		if got, err := hashFile(root, p); err != nil || got != want {
			return true, fmt.Errorf("delta: %s changed since the slot was built", p)
		}
	}
	return true, sc.Err()
}
