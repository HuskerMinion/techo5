package delta

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"sort"
)

// File is what the builder writes a file through.
type File interface {
	io.Writer
	Sync() error
	Close() error
}

// Builder makes the new tree in the target slot. Every name it touches goes through os.Root: on the
// target (Target), and for hard links from the running slot, on the directory holding both slots (Slots,
// with the slots' names RunName and TargetName), so no path of the index can reach outside them, and
// a symlink in the tree is never followed out. Parse has already refused absolute paths, "..", entries
// given twice and entries whose parent is not a directory of the index.
type Builder struct {
	Index      *Index
	Plan       *Plan
	Target     *os.Root
	Slots      *os.Root
	Run        *os.Root // the running slot, read for copies
	RunName    string
	TargetName string

	// Create opens a new file in the target for writing; a test puts a failing one here. The default
	// creates it with O_EXCL, mode 0600, until it is proved and renamed.
	Create func(name string) (File, error)
	// Room, when set, is asked after every RoomEvery bytes written and after each file; an error stops
	// the build at once (no room left for the rest without eating the margin the unit needs for its own
	// state), and what was half written is removed.
	Room      func() error
	RoomEvery int64 // default 4 MiB
	// SyncEvery is how often a file being written is synced (fsync), so a filesystem that reserves
	// room for unwritten data uncompressed (UBIFS) gives back what the data does not take once it is
	// written. A Room check that fails syncs the file first and asks again, so it never stops a build
	// on room that is only reserved. Default 4 MiB; negative: never.
	SyncEvery int64
	// RoomFor, when set, is asked before a fetched file is written, with its size and the bytes of its
	// blob spooled beside it while it is written (0 for a blob held in memory); an error stops the build
	// before anything of the file is written.
	RoomFor func(out, spool int64) error
	// InMemory says whether a blob (s, the first file built from it) is held in memory to be hashed
	// before it is decompressed; one that is not is written into the target first (spooled). The caller
	// decides once, when it plans, so the room it counted is the room the build takes. Default: blobs up
	// to MemBlob.
	InMemory func(s Step) bool
	// MemBlob is InMemory's default limit. Default 4 MiB.
	MemBlob int64

	made map[int64]string // blob offset -> the first path built from it
}

func (b *Builder) create(name string) (File, error) {
	if b.Create != nil {
		return b.Create(name)
	}
	return b.Target.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
}

// Prepare makes the directories (owner-writable until Finish), the symlinks, the links to the running
// slot, the copies from it and the empty files. What is left is the fetched files (Blob) and the tree's
// own hard links and directory modes (Finish).
func (b *Builder) Prepare(ctx context.Context) error {
	b.made = map[int64]string{}
	for _, e := range b.Index.Entries {
		if e.Type == TypeDir {
			if err := b.Target.Mkdir(e.Path, 0o700); err != nil {
				return Local(fmt.Errorf("delta: making %s: %w", e.Path, err))
			}
		}
	}
	for _, e := range b.Index.Entries {
		if e.Type == TypeSymlink {
			if err := b.Target.Symlink(e.Link, e.Path); err != nil {
				return Local(fmt.Errorf("delta: making the symlink %s: %w", e.Path, err))
			}
			if err := b.Target.Lchown(e.Path, e.UID, e.GID); err != nil && !alreadyOwner(b.Target, e) {
				return Local(fmt.Errorf("delta: owning %s: %w", e.Path, err))
			}
		}
	}
	for _, s := range b.Plan.Steps {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		switch s.How {
		case Link:
			if err := b.Slots.Link(b.RunName+"/"+s.From, b.TargetName+"/"+s.Path); err != nil {
				return Local(fmt.Errorf("delta: linking %s: %w", s.Path, err))
			}
		case Copy:
			if err := b.copyLocal(s); err != nil {
				return err
			}
		}
	}
	return nil
}

// copyLocal writes a file from the running slot's copy (or an empty one), proved by its hash like a
// fetched one.
func (b *Builder) copyLocal(s Step) error {
	var r io.Reader = bytes.NewReader(nil)
	if s.Size > 0 {
		f, err := b.Run.Open(s.From)
		if err != nil {
			return Local(fmt.Errorf("delta: reading %s for %s: %w", s.From, s.Path, err))
		}
		defer f.Close()
		r = f
	}
	return b.write(s.Entry, r)
}

// write puts r's bytes at e.Path through a temporary name, proving size and hash before the rename.
func (b *Builder) write(e Entry, r io.Reader) error {
	tmp := e.Path + TmpSuffix
	f, err := b.create(tmp)
	if err != nil {
		return Local(fmt.Errorf("delta: writing %s: %w", e.Path, err))
	}
	h := sha256.New()
	w := b.guard(f)
	n, err := io.Copy(io.MultiWriter(w, h), io.LimitReader(r, e.Size+1))
	if w.err != nil {
		err = w.err // the unit's own: no room, or a write that failed
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		b.Target.Remove(tmp)
		if _, ok := err.(decodeError); ok && w.err == nil {
			return fmt.Errorf("delta: %s: %w: %v", e.Path, ErrMismatch, err)
		}
		return Local(fmt.Errorf("delta: writing %s: %w", e.Path, err))
	}
	if n != e.Size || hex.EncodeToString(h.Sum(nil)) != e.SHA256 {
		b.Target.Remove(tmp)
		return fmt.Errorf("delta: %s came out as %d bytes that are not the file the index names: %w", e.Path, n, ErrMismatch)
	}
	if err := b.Target.Lchown(tmp, e.UID, e.GID); err != nil && !alreadyOwner(b.Target, Entry{Path: tmp, UID: e.UID, GID: e.GID}) {
		b.Target.Remove(tmp)
		return Local(fmt.Errorf("delta: owning %s: %w", e.Path, err))
	}
	if err := b.Target.Chmod(tmp, fileMode(e.Mode)); err != nil {
		b.Target.Remove(tmp)
		return Local(fmt.Errorf("delta: mode of %s: %w", e.Path, err))
	}
	if err := b.Target.Rename(tmp, e.Path); err != nil {
		b.Target.Remove(tmp)
		return Local(fmt.Errorf("delta: putting %s in place: %w", e.Path, err))
	}
	if b.Room != nil {
		if err := b.Room(); err != nil {
			return Local(err)
		}
	}
	return nil
}

// decodeError is a blob that passed its hash and still would not decompress.
type decodeError struct{ error }

// decoding passes a decoder's errors on marked as its own.
type decoding struct{ r io.Reader }

func (d decoding) Read(p []byte) (int, error) {
	n, err := d.r.Read(p)
	if err != nil && err != io.EOF {
		err = decodeError{err}
	}
	return n, err
}

// Blob takes one blob as the fetcher hands it over (s is the first file of the plan built from it): its
// sha256 is checked before anything is decompressed, then it is decompressed to the file, and every other
// file of the plan with the same content is copied from that one.
func (b *Builder) Blob(s Step, r io.Reader) error {
	h := sha256.New()
	var src io.Reader
	mem := b.inMemory(s)
	if b.RoomFor != nil {
		spool := s.Length
		if mem {
			spool = 0
		}
		if err := b.RoomFor(s.Size, spool); err != nil {
			return Local(err)
		}
	}
	if mem {
		z := make([]byte, s.Length) // the blob's own size: no growing by doubling
		if _, err := io.ReadFull(io.TeeReader(r, h), z); err != nil {
			return err
		}
		src = bytes.NewReader(z)
	} else {
		spool := s.Path + spoolSuffix
		f, err := b.create(spool)
		if err != nil {
			return Local(fmt.Errorf("delta: spooling %s: %w", s.Path, err))
		}
		defer b.Target.Remove(spool)
		w := b.guard(f)
		_, err = io.Copy(io.MultiWriter(w, h), r)
		if cerr := f.Close(); w.err == nil && cerr != nil {
			w.err = cerr
		}
		if w.err != nil {
			return Local(fmt.Errorf("delta: spooling %s: %w", s.Path, w.err))
		}
		if err != nil {
			return err // the download, which the fetcher tries again
		}
		rf, err := b.Target.Open(spool)
		if err != nil {
			return Local(err)
		}
		defer rf.Close()
		src = rf
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != s.Blob {
		return fmt.Errorf("delta: the blob of %s hashes to %s, the index says %s: %w", s.Path, got, s.Blob, ErrMismatch)
	}
	d, err := NewDecoder(src)
	if err != nil {
		// zstd reads nothing until the first Read: this is the decoder's own setup, a local failure, not a
		// download the fetcher should try again (a blob that will not decompress is decodeError, in write)
		return Local(err)
	}
	defer d.Close()
	if err := b.write(s.Entry, decoding{d}); err != nil {
		return err
	}
	b.made[s.Offset] = s.Path
	return nil
}

func (b *Builder) inMemory(s Step) bool {
	if b.InMemory != nil {
		return b.InMemory(s)
	}
	mem := b.MemBlob
	if mem <= 0 {
		mem = 4 << 20
	}
	return s.Length <= mem
}

// guarded is a file being written: it remembers a failed write, so it can be told from a failed read,
// and asks the builder's Room every RoomEvery bytes, so a store running out of room stops the build in
// the middle of a large file rather than after it.
type guarded struct {
	to       io.Writer
	f        File
	b        *Builder
	since    int64 // bytes since the last Room check
	unsynced int64 // bytes since the last sync
	err      error
}

func (b *Builder) guard(f File) *guarded { return &guarded{to: f, f: f, b: b} }

func (g *guarded) sync() error {
	g.unsynced = 0
	return g.f.Sync()
}

func (g *guarded) Write(p []byte) (int, error) {
	if g.err != nil {
		return 0, g.err
	}
	n, err := g.to.Write(p)
	if err != nil {
		g.err = err
		return n, err
	}
	g.since += int64(n)
	g.unsynced += int64(n)
	if se := g.b.SyncEvery; se >= 0 {
		if se == 0 {
			se = 4 << 20
		}
		if g.unsynced >= se {
			if err := g.sync(); err != nil {
				g.err = err
				return n, err
			}
		}
	}
	every := g.b.RoomEvery
	if every <= 0 {
		every = 4 << 20
	}
	if g.since >= every && g.b.Room != nil {
		g.since = 0
		err := g.b.Room()
		if err != nil && g.unsynced > 0 {
			// Room held only for data not yet written may come back once it is: written, then asked again.
			if serr := g.sync(); serr != nil {
				g.err = serr
				return n, serr
			}
			err = g.b.Room()
		}
		if err != nil {
			g.err = err
			return n, err
		}
	}
	return n, nil
}

// Finish makes what depends on the fetched files: the other files with a fetched file's content (copied
// in the target), the tree's own hard links, and then the directories' owners and modes, deepest first.
func (b *Builder) Finish(ctx context.Context) error {
	for _, s := range b.Plan.Steps {
		if s.How != Fetch {
			continue
		}
		first, ok := b.made[s.Offset]
		if !ok {
			return fmt.Errorf("delta: the blob for %s never arrived", s.Path)
		}
		if first == s.Path {
			continue
		}
		f, err := b.Target.Open(first)
		if err != nil {
			return Local(err)
		}
		err = b.write(s.Entry, f)
		f.Close()
		if err != nil {
			return err
		}
	}
	for _, e := range b.Index.Entries {
		if e.Type == TypeHardlink {
			if err := b.Target.Link(e.Link, e.Path); err != nil {
				return Local(fmt.Errorf("delta: linking %s to %s: %w", e.Path, e.Link, err))
			}
		}
	}
	dirs := []Entry{}
	for _, e := range b.Index.Entries {
		if e.Type == TypeDir {
			dirs = append(dirs, e)
		}
	}
	sort.SliceStable(dirs, func(i, j int) bool { return dirs[i].Path > dirs[j].Path })
	for _, e := range dirs {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := b.Target.Lchown(e.Path, e.UID, e.GID); err != nil && !alreadyOwner(b.Target, e) {
			return Local(fmt.Errorf("delta: owning %s: %w", e.Path, err))
		}
		if err := b.Target.Chmod(e.Path, fileMode(e.Mode)); err != nil {
			return Local(fmt.Errorf("delta: mode of %s: %w", e.Path, err))
		}
	}
	return nil
}

// alreadyOwner is whether a chown that failed (a test running unprivileged) had nothing to do.
func alreadyOwner(root *os.Root, e Entry) bool {
	fi, err := root.Lstat(e.Path)
	if err != nil {
		return false
	}
	uid, gid, _, ok := owner(fi)
	return ok && uid == e.UID && gid == e.GID
}
