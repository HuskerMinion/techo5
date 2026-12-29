package extract

import (
	"bytes"
	"debug/elf"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"path"
	"slices"
	"sort"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/keywords"
)

// maxModelLib bounds one library a model set has the engine open: Fire OS's are under 200 KiB.
const maxModelLib = 4 << 20

// maxModelLibs bounds what is held of them in memory at once: Fire OS's come to about 1 MB, and the reader has
// little memory on a Dot.
const maxModelLibs = 16 << 20

// modelLibs copies the libraries a model set has the engine open (keywords.ModelLib), and what only they
// need, after everything the engine must have. They are read into memory first, and one is copied only when
// it and all it needs are there, are what they should be and fit: none of them can fail a copy, or push a
// model out of it.
type modelLibs struct {
	fsys   FS
	lim    StageLimits
	starts []string // the libraries themselves, sorted
	found  map[string]*modelLib
	bytes  int64 // what the ones found hold, read or to be read
}

type modelLib struct {
	src    string
	ent    Entry
	data   []byte
	needed []string
	err    error // why it can't be taken
}

func newModelLibs(fsys FS, lim StageLimits, entries []Entry) *modelLibs {
	m := &modelLibs{fsys: fsys, lim: lim, found: map[string]*modelLib{}}
	var names []string
	for _, e := range entries {
		if isSafeStageBaseName(e.Name) && keywords.ModelLib(e.Name) {
			names = append(names, e.Name)
		}
	}
	sort.Strings(names)
	for _, n := range names {
		if m.find(n) {
			m.starts = append(m.starts, n)
		}
	}
	if left := len(names) - len(m.starts); left > 0 {
		slog.Warn("vendor wake: libraries a wake word may need were left out", "count", left)
	}
	return m
}

// find resolves a library, once, while there is room for one more. It reports whether it is new.
func (m *modelLibs) find(name string) bool {
	if m.found[name] != nil || len(m.found) >= m.lim.MaxLibs {
		return false
	}
	l := &modelLib{}
	m.found[name] = l
	switch l.src, l.ent, l.err = resolveLibInFS(m.fsys, name, m.lim); {
	case l.err != nil:
	case !l.ent.Mode.IsRegular():
		l.err = fmt.Errorf("%w: not a regular file", ErrFormat)
	case l.ent.Size < 0 || l.ent.Size > maxModelLib:
		l.err = fmt.Errorf("%w: %d bytes", ErrLimit, l.ent.Size)
	case m.bytes+l.ent.Size > min(maxModelLibs, m.lim.MaxBytes):
		l.err = fmt.Errorf("%w: %d bytes over the %d held", ErrLimit, l.ent.Size, m.bytes)
	default:
		m.bytes += l.ent.Size
	}
	return true
}

// unread is the libraries found and not read yet, sorted.
func (m *modelLibs) unread() []string {
	var out []string
	for name, l := range m.found {
		if l.err == nil && l.data == nil {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// read takes a library into memory.
func (m *modelLibs) read(name string) {
	l := m.found[name]
	rc, err := m.fsys.Open(l.src)
	if err != nil {
		m.bytes -= l.ent.Size
		l.err = err
		return
	}
	if c, ok := rc.(io.Closer); ok {
		defer c.Close()
	}
	data, err := io.ReadAll(io.LimitReader(rc, l.ent.Size+1))
	if err == nil && (int64(len(data)) != l.ent.Size || len(data) == 0) {
		err = fmt.Errorf("%w: read %d bytes of %d", ErrFormat, len(data), l.ent.Size)
	}
	if err == nil {
		var info ELFInfo
		if info, err = InspectELFBytes(data, openSystemMaxELFNeeded); err == nil && (info.Class != elf.ELFCLASS32 || info.Machine != elf.EM_ARM) {
			err = fmt.Errorf("%w: not a 32-bit ARM library", ErrFormat)
		}
		if err == nil { // what a library that is not taken needs, nobody does
			l.needed = info.Needed
		}
	}
	if err != nil {
		m.bytes -= l.ent.Size
		l.err = err
		return
	}
	l.data = data
}

// follow finds what the libraries read need besides what is staged. It reports whether that is anything new.
func (m *modelLibs) follow(staged map[string]bool) bool {
	more := false
	for _, name := range slices.Sorted(maps.Keys(m.found)) {
		for _, dep := range m.found[name].needed {
			if !staged[dep] && isSafeStageBaseName(dep) && m.find(dep) {
				more = true
			}
		}
	}
	return more
}

// closure is what taking a library adds to what is staged, itself first, or why it can't be taken.
func (m *modelLibs) closure(name string, staged map[string]bool) ([]string, error) {
	out := []string{name}
	in := map[string]bool{name: true}
	for i := 0; i < len(out); i++ {
		l := m.found[out[i]]
		if l == nil {
			return nil, fmt.Errorf("%s was not looked for", out[i])
		}
		if l.err != nil {
			return nil, fmt.Errorf("%s: %w", out[i], l.err)
		}
		if l.data == nil {
			return nil, fmt.Errorf("%s was not read", out[i])
		}
		for _, dep := range l.needed {
			if !staged[dep] && !in[dep] {
				in[dep] = true
				out = append(out, dep)
			}
		}
	}
	return out, nil
}

// copyTo stages the libraries that can be taken. staged is the libraries already there, and left what is left
// of the copy's size. A failure to write is the copy's own.
func (m *modelLibs) copyTo(target stageTarget, seen map[string]bool, out *Staged, left int64) error {
	for _, name := range m.starts {
		if seen[name] {
			continue
		}
		add, err := m.closure(name, seen)
		var size int64
		for _, n := range add {
			size += m.found[n].ent.Size
		}
		switch {
		case err != nil:
		case len(seen)+len(add) > m.lim.MaxLibs:
			err = fmt.Errorf("%w: over %d libraries", ErrLimit, m.lim.MaxLibs)
		case size > left:
			err = fmt.Errorf("%w: %d bytes and %d left", ErrLimit, size, left)
		}
		if err != nil {
			slog.Warn("vendor wake: a library a wake word may need was left out", "library", name, "err", err)
			continue
		}
		for _, n := range add {
			l := m.found[n]
			if _, _, err := target.copyFile(readFS{m.fsys, l.data}, l.src, l.ent, path.Join("lib", n), left, false); err != nil {
				return err
			}
			seen[n] = true
			left -= l.ent.Size
			out.Bytes += l.ent.Size
			out.Files++
			out.Libs++
		}
	}
	return nil
}

// readFS is a file already read.
type readFS struct {
	FS
	data []byte
}

func (r readFS) Open(string) (io.Reader, error) { return bytes.NewReader(r.data), nil }
