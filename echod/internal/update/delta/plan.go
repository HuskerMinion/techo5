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

	// WriteBytes is what the build writes as file data: the files fetched and the files copied (each blob
	// once). Linked files write only a name.
	WriteBytes int64
	// FetchBytes is the compressed bytes of the blobs to download.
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

// MakePlan finds, for each regular file of x, a file in the running slot (run) with the same content:
// the same path first, then any file of the same size. A candidate is hashed before it is believed (it
// may have been changed on the unit), and each file is hashed once at most. A match under /usr, /lib,
// /bin or /sbin (Linkable) whose mode and owner are the entry's, with link true, becomes a hard link; any
// other match is copied; no match is fetched. Empty files are made, not fetched.
func MakePlan(ctx context.Context, x *Index, run *os.Root, link bool) (*Plan, error) {
	type local struct {
		path string
		fi   fs.FileInfo
	}
	bySize := map[int64][]local{}
	if run != nil {
		err := fs.WalkDir(run.FS(), ".", func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil // what cannot be read is not a candidate
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if d.Type().IsRegular() {
				if fi, err := d.Info(); err == nil && fi.Size() > 0 {
					bySize[fi.Size()] = append(bySize[fi.Size()], local{p, fi})
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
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
	sameMeta := func(e Entry, fi fs.FileInfo) bool {
		uid, gid, _, ok := owner(fi)
		return ok && uid == e.UID && gid == e.GID && unixMode(fi.Mode()) == e.Mode
	}

	p := &Plan{}
	written := map[int64]bool{} // blobs already counted as written by a fetch or copy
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
			if link && Linkable(e.Path) && Linkable(c.path) && sameMeta(e, c.fi) {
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
