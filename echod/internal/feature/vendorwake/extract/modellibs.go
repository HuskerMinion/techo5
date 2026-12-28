package extract

import (
	"bytes"
	"fmt"
	"io"
	"log/slog"
	"path"
	"sort"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/keywords"
)

// maxModelLib bounds one library a model set has the engine open: Fire OS's are under 200 KiB.
const maxModelLib = 4 << 20

// modelLibs copies the libraries a model set has the engine open (keywords.ModelLib), and what only they
// need, after everything the engine must have. They are read into memory first, and one is copied only when
// it and all it needs are there, are what they should be and fit: none of them can fail a copy, or push a
// model out of it.
type modelLibs struct {
	fsys   FS
	lim    StageLimits
	starts []string // the libraries themselves, sorted
	found  map[string]*modelLib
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
	for _, e := range entries {
		if isSafeStageBaseName(e.Name) && keywords.ModelLib(e.Name) && m.find(e.Name) {
			m.starts = append(m.starts, e.Name)
		}
	}
	sort.Strings(m.starts)
	return m
}

// find resolves a library, once. It reports whether it is new.
func (m *modelLibs) find(name string) bool {
	if m.found[name] != nil {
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
		l.needed, err = inspectELFNeededBytes(data, openSystemMaxELFNeeded)
	}
	if err != nil {
		l.err = err
		return
	}
	l.data = data
}

// follow finds what the libraries read need besides what is staged. It reports whether that is anything new.
func (m *modelLibs) follow(staged map[string]bool) bool {
	more := false
	for _, l := range m.all() {
		for _, dep := range l.needed {
			if !staged[dep] && isSafeStageBaseName(dep) && len(m.found) < m.lim.MaxLibs && m.find(dep) {
				more = true
			}
		}
	}
	return more
}

func (m *modelLibs) all() []*modelLib {
	out := make([]*modelLib, 0, len(m.found))
	for _, l := range m.found {
		out = append(out, l)
	}
	return out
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
