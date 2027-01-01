package delta

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"io/fs"
	"os"
	"sort"
)

// How a regular file of the new tree is come by.
const (
	Fetch = iota // downloaded from the pack
	Link         // a hard link to the running slot's file with the same content and metadata
	Copy         // copied from the running slot's file with the same content
)

// Step is one regular file of the new tree and where it comes from. From is a path in the running slot
// for Link and Copy.
type Step struct {
	Entry
	How  int
	From string
}

// Plan is every regular file of the new tree with its step, in path order.
type Plan struct {
	Steps []Step

	// WriteBytes is what the build writes as file data: every file fetched or copied, by its size (a
	// file fetched under two names counts twice, since the second is a copy). Linked files write only
	// a name.
	WriteBytes int64
	// FetchBytes is the compressed bytes of the blobs to download, each blob once.
	FetchBytes int64
	// Fetched, Linked, Copied count the files by step.
	Fetched, Linked, Copied int
}

// Blobs is the blobs to download, each once, in pack order: the first step of each.
func (p *Plan) Blobs() []Step {
	var out []Step
	seen := map[int64]bool{}
	for _, s := range p.Steps {
		if s.How == Fetch && !seen[s.Offset] {
			seen[s.Offset] = true
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Offset < out[j].Offset })
	return out
}

// PlanOptions says what may be linked.
type PlanOptions struct {
	// Link allows hard links to the running slot (both slots on one filesystem).
	Link bool
	// Spare is the spare slot as it is now, or nil. A running file whose other names are all in it (the
	// two slots of an earlier delta update) may still be linked: the new tree is built beside the spare
	// (.next) and takes its place, so those names go with the spare when it is replaced, or earlier if
	// it is emptied to make room; the link count counts them either way.
	Spare *os.Root
}

// inode names a file across its names.
type inode struct{ dev, ino uint64 }

// names counts a running-slot inode's names, and whether every one of them may be shared.
type names struct {
	n        uint64
	linkable bool
}

// MakePlan finds, for each regular file of x, a file in the running slot (run) with the same content:
// the same path first, then any file of the same size. A candidate is hashed before it is believed (it
// may have been changed on the unit), and each file is hashed once at most. A match becomes a hard
// link only when sharing its inode can never let a write through one slot change the other:
//   - the new file and every other name the index gives it are under /usr, /lib, /bin or /sbin
//     (Linkable), and so is every name the running file has in the running slot;
//   - the running file has no names but those and ones in the spare slot (its link count says so);
//   - its mode and owner are the entry's.
//
// Any other match is copied; no match is fetched. Empty files are made, not fetched.
func MakePlan(ctx context.Context, x *Index, run *os.Root, o PlanOptions) (*Plan, error) {
	type local struct {
		path string
		fi   fs.FileInfo
	}
	bySize := map[int64][]local{}
	runNames := map[inode]*names{}
	spareNames := map[inode]uint64{}
	if run != nil {
		err := fs.WalkDir(run.FS(), ".", func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil // what cannot be read is not a candidate
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if d.Type().IsRegular() {
				if fi, err := d.Info(); err == nil {
					if id, ok := identOf(fi); ok {
						k := inode{id.dev, id.ino}
						if runNames[k] == nil {
							runNames[k] = &names{linkable: true}
						}
						runNames[k].n++
						runNames[k].linkable = runNames[k].linkable && Linkable(p)
					}
					if fi.Size() > 0 {
						bySize[fi.Size()] = append(bySize[fi.Size()], local{p, fi})
					}
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	if o.Spare != nil && o.Link {
		fs.WalkDir(o.Spare.FS(), ".", func(p string, d fs.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() {
				if fi, err := d.Info(); err == nil {
					if id, ok := identOf(fi); ok {
						spareNames[inode{id.dev, id.ino}]++
					}
				}
			}
			return nil
		})
	}
	// The tree's own hard links: a file one of whose names may not be shared is never linked.
	shareable := map[string]bool{}
	for _, e := range x.Entries {
		if e.Type == TypeFile {
			if _, seen := shareable[e.Path]; !seen {
				shareable[e.Path] = Linkable(e.Path)
			}
		}
	}
	for _, e := range x.Entries {
		if e.Type == TypeHardlink && !Linkable(e.Path) {
			shareable[e.Link] = false
		}
	}
	hashes := map[string]string{}
	hash := func(p string) string {
		if h, ok := hashes[p]; ok {
			return h
		}
		h := ""
		if f, err := run.Open(p); err == nil {
			s := sha256.New()
			if _, err := io.Copy(s, f); err == nil {
				h = hex.EncodeToString(s.Sum(nil))
			}
			f.Close()
		}
		hashes[p] = h
		return h
	}
	mayLink := func(e Entry, c local) bool {
		id, ok := identOf(c.fi)
		if !ok || !o.Link || !shareable[e.Path] || !Linkable(c.path) {
			return false
		}
		k := inode{id.dev, id.ino}
		rn := runNames[k]
		if rn == nil || !rn.linkable || id.nlink != rn.n+spareNames[k] {
			return false
		}
		return id.uid == e.UID && id.gid == e.GID && unixMode(c.fi.Mode()) == e.Mode
	}

	p := &Plan{}
	written := map[int64]bool{} // blobs already counted as fetched
	for _, e := range x.Files() {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		s := Step{Entry: e, How: Fetch}
		if e.Size == 0 {
			s.How = Copy // nothing to copy: the builder makes it empty
			p.Copied++
			p.Steps = append(p.Steps, s)
			continue
		}
		var cands []local
		for _, c := range bySize[e.Size] {
			if c.path == e.Path {
				cands = append([]local{c}, cands...)
			} else {
				cands = append(cands, c)
			}
		}
		var copyFrom string
		for _, c := range cands {
			if hash(c.path) != e.SHA256 {
				continue
			}
			if mayLink(e, c) {
				s.How, s.From = Link, c.path
				break
			}
			if copyFrom == "" {
				copyFrom = c.path
			}
		}
		if s.How == Fetch && copyFrom != "" {
			s.How, s.From = Copy, copyFrom
		}
		switch s.How {
		case Link:
			p.Linked++
		case Copy:
			p.Copied++
			p.WriteBytes += e.Size
		case Fetch:
			p.Fetched++
			p.WriteBytes += e.Size
			if !written[e.Offset] {
				written[e.Offset] = true
				p.FetchBytes += e.Length
			}
		}
		p.Steps = append(p.Steps, s)
	}
	return p, nil
}
