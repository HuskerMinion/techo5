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
	"sort"
	"strconv"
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

// Sum is one line of a slot's SumsFile: a file that may share its inode with the other slot, with the
// content, mode and owner it had when the list was written.
type Sum struct {
	Path     string
	SHA256   string
	Mode     uint32
	UID, GID int
}

// SumsOf is the list a tree built from x keeps: its regular files Linkable says may be shared.
func SumsOf(x *Index) []Sum {
	var out []Sum
	for _, e := range x.Files() {
		if Linkable(e.Path) {
			out = append(out, Sum{e.Path, e.SHA256, e.Mode, e.UID, e.GID})
		}
	}
	return out
}

// LinkedSums is the list for the running slot: the files of it the plan links into the new slot, as they
// were hashed and checked when they were planned. A slot installed from a tarball has no list of its own,
// and these are the files of it a rollback depends on.
func (p *Plan) LinkedSums() []Sum {
	var out []Sum
	seen := map[string]bool{}
	for _, s := range p.Steps {
		if s.How == Link && !seen[s.From] {
			seen[s.From] = true
			out = append(out, Sum{s.From, s.SHA256, s.Mode, s.UID, s.GID})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// sumsHeader starts a SumsFile: the format, how many lines follow and the sha256 of all of them, so a
// list cut short, emptied or edited is told from a whole one.
const sumsHeader = "# techo5-files 1"

// WriteSums writes SumsFile into root: the header (sumsHeader, the count, the sha256 of the lines), then
// one line per file: "<sha256> <mode, octal> <uid> <gid> <path>".
func WriteSums(root *os.Root, sums []Sum) error {
	if len(sums) == 0 {
		return fmt.Errorf("delta: no files for %s", SumsFile)
	}
	var body bytes.Buffer
	for _, s := range sums {
		fmt.Fprintf(&body, "%s %o %d %d %s\n", s.SHA256, s.Mode, s.UID, s.GID, s.Path)
	}
	var b bytes.Buffer
	fmt.Fprintf(&b, "%s %d %s\n", sumsHeader, len(sums), sum(body.Bytes()))
	b.Write(body.Bytes())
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

// ReadSums reads a slot's SumsFile. found is false for a slot without one; any other failure to read it,
// a missing or wrong header, a count or digest that does not match, or a line that does not parse is an
// error, so a list cut short or emptied never reads as a shorter list.
func ReadSums(root *os.Root) (sums []Sum, found bool, err error) {
	// Anything at the name is a list that must be read: only nothing at all is "no list". A symlink, a
	// directory or a dangling link is refused, never taken for an absent list.
	fi, err := root.Lstat(SumsFile)
	if os.IsNotExist(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, true, err
	}
	if !fi.Mode().IsRegular() {
		return nil, true, fmt.Errorf("delta: %s is not a regular file", SumsFile)
	}
	f, err := root.Open(SumsFile)
	if err != nil {
		// It was there a moment ago (Lstat above): gone now or not, it is a list that can't be read,
		// never "no list", which would let a new one be written in its place.
		return nil, true, fmt.Errorf("delta: %s: %w", SumsFile, err)
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, MaxIndexRaw+1))
	if err != nil {
		return nil, true, err
	}
	if len(raw) > MaxIndexRaw {
		return nil, true, fmt.Errorf("delta: %s is larger than %d bytes", SumsFile, MaxIndexRaw)
	}
	head, body, ok := bytes.Cut(raw, []byte("\n"))
	var count int
	var digest string
	if ok {
		rest, has := strings.CutPrefix(string(head), sumsHeader+" ")
		n, d, two := strings.Cut(rest, " ")
		c, cerr := strconv.Atoi(n)
		// A list is written only for a slot that shares files: one that lists none is not one of ours.
		ok = has && two && cerr == nil && c >= 1 && c <= MaxEntries && usableHash(d)
		count, digest = c, d
	}
	if !ok {
		return nil, true, fmt.Errorf("delta: %s has no header", SumsFile)
	}
	if sum(body) != digest {
		return nil, true, fmt.Errorf("delta: %s is not the list that was written (cut short or changed)", SumsFile)
	}
	sc := bufio.NewScanner(bytes.NewReader(body))
	sc.Buffer(make([]byte, 0, 4096), maxLine)
	for sc.Scan() {
		s, ok := parseSum(sc.Text())
		if !ok {
			return nil, true, fmt.Errorf("delta: %s line %d is not a sums line", SumsFile, len(sums)+2)
		}
		if sums = append(sums, s); len(sums) > count {
			break
		}
	}
	if err := sc.Err(); err != nil {
		return nil, true, err
	}
	if len(sums) != count {
		return nil, true, fmt.Errorf("delta: %s lists %d files, its header says %d", SumsFile, len(sums), count)
	}
	return sums, true, nil
}

func parseSum(line string) (Sum, bool) {
	fields := strings.SplitN(line, " ", 5)
	if len(fields) != 5 {
		return Sum{}, false
	}
	m, e1 := strconv.ParseUint(fields[1], 8, 32)
	u, e2 := strconv.Atoi(fields[2])
	g, e3 := strconv.Atoi(fields[3])
	s := Sum{fields[4], fields[0], uint32(m), u, g}
	return s, e1 == nil && e2 == nil && e3 == nil && usableHash(s.SHA256) && ValidPath(s.Path) == nil
}

// MergeSums is have with every file of add it does not list yet, in path order. A file listed in both
// keeps have's line: it is what the file was when it was first shared.
func MergeSums(have, add []Sum) []Sum {
	seen := map[string]bool{}
	var out []Sum
	for _, s := range have {
		if !seen[s.Path] {
			seen[s.Path] = true
			out = append(out, s)
		}
	}
	for _, s := range add {
		if !seen[s.Path] {
			seen[s.Path] = true
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// CheckSums checks a slot against its SumsFile: every file listed still a regular file with its content,
// mode and owner. found is false for a slot without one, which is not checked.
func CheckSums(ctx context.Context, root *os.Root) (found bool, err error) {
	sums, found, err := ReadSums(root)
	if !found || err != nil {
		return found, err
	}
	for _, s := range sums {
		if ctx.Err() != nil {
			return true, ctx.Err()
		}
		fi, err := root.Lstat(s.Path)
		if err != nil || !fi.Mode().IsRegular() {
			return true, fmt.Errorf("delta: %s, listed in %s, is not a regular file", s.Path, SumsFile)
		}
		if unixMode(fi.Mode()) != s.Mode {
			return true, fmt.Errorf("delta: %s has mode %o, it had %o", s.Path, unixMode(fi.Mode()), s.Mode)
		}
		if uid, gid, _, ok := owner(fi); ok && (uid != s.UID || gid != s.GID) {
			return true, fmt.Errorf("delta: %s is owned by %d:%d, it was %d:%d", s.Path, uid, gid, s.UID, s.GID)
		}
		if got, err := hashFile(root, s.Path); err != nil || got != s.SHA256 {
			return true, fmt.Errorf("delta: %s changed since the slot was built", s.Path)
		}
	}
	return true, nil
}
