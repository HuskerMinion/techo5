package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/feature/addons/catalog"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi/serve"
)

// libraryFlags collects repeatable -library use=DIR flags.
type libraryFlags map[string]string

func (f *libraryFlags) String() string {
	if len(*f) == 0 {
		return ""
	}
	parts := make([]string, 0, len(*f))
	for k, v := range *f {
		parts = append(parts, k+"="+v)
	}
	slices.Sort(parts)
	return strings.Join(parts, ",")
}

func (f *libraryFlags) Set(v string) error {
	use, dir, ok := strings.Cut(v, "=")
	if !ok || use == "" || dir == "" {
		return fmt.Errorf("want use=DIR, got %q", v)
	}
	if !addonapi.ValidName(use) {
		return fmt.Errorf("library use %q is not a valid name", use)
	}
	if *f == nil {
		*f = map[string]string{}
	}
	(*f)[use] = dir
	return nil
}

// parseFakeManifest parses addon.json as the device does, and also reads its "libraries" list even
// before catalog.Manifest knows library1, so add-on authors can test against the fake daemon.
func parseFakeManifest(b []byte) (catalog.Manifest, []addonapi.LibraryUse, error) {
	m, err := catalog.ParseManifest(b)
	if err == nil {
		libs, lerr := readManifestLibraries(b)
		if lerr != nil {
			return m, nil, lerr
		}
		return m, libs, nil
	}
	var raw map[string]json.RawMessage
	if json.Unmarshal(b, &raw) != nil {
		return m, nil, err
	}
	libs, hasLibsKey, lerr := extractManifestLibraries(raw)
	if lerr != nil {
		return m, nil, lerr
	}
	var caps []string
	hasLibCap := false
	if capRaw, ok := raw["capabilities"]; ok {
		if json.Unmarshal(capRaw, &caps) != nil {
			return m, nil, err
		}
		seenLibCap := 0
		for _, c := range caps {
			if c == addonapi.CapLibraryRead {
				seenLibCap++
			}
		}
		if seenLibCap > 1 {
			return m, nil, fmt.Errorf("addon.json: the capability %s is named twice", addonapi.CapLibraryRead)
		}
		hasLibCap = seenLibCap == 1
	}
	if !hasLibsKey && !hasLibCap {
		return m, nil, err
	}
	if hasLibCap != (len(libs) > 0) {
		return m, nil, errors.New("addon.json: libraries is listed with the library.read capability, and only with it")
	}
	if err := addonapi.ValidLibraryUses(libs); err != nil {
		return m, nil, fmt.Errorf("addon.json: %w", err)
	}
	// Strip library1 fields that catalog.ParseManifest does not yet know, validate the rest of the
	// manifest strictly, then restore the add-on's capabilities.
	clean := make(map[string]json.RawMessage, len(raw))
	for k, v := range raw {
		if k == "libraries" {
			continue
		}
		clean[k] = v
	}
	if hasLibCap {
		other := make([]string, 0, len(caps))
		for _, c := range caps {
			if c != addonapi.CapLibraryRead {
				other = append(other, c)
			}
		}
		if len(other) == 0 {
			other = []string{addonapi.CapTimers}
		}
		cb, merr := json.Marshal(other)
		if merr != nil {
			return m, nil, merr
		}
		clean["capabilities"] = cb
	}
	stripped, merr := json.Marshal(clean)
	if merr != nil {
		return m, nil, merr
	}
	m, err = catalog.ParseManifest(stripped)
	if err != nil {
		return m, nil, err
	}
	if hasLibCap {
		m.Capabilities = caps
	}
	return m, libs, nil
}

func readManifestLibraries(b []byte) ([]addonapi.LibraryUse, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, err
	}
	libs, _, err := extractManifestLibraries(raw)
	if err != nil {
		return nil, err
	}
	if err := addonapi.ValidLibraryUses(libs); err != nil {
		return nil, fmt.Errorf("addon.json: %w", err)
	}
	return libs, nil
}

func extractManifestLibraries(raw map[string]json.RawMessage) ([]addonapi.LibraryUse, bool, error) {
	v, ok := raw["libraries"]
	if !ok {
		return nil, false, nil
	}
	var libs []addonapi.LibraryUse
	if err := addonapi.Unmarshal(v, &libs); err != nil {
		return nil, true, fmt.Errorf("addon.json: libraries: %w", err)
	}
	return libs, true, nil
}

// fakeLibrary serves local folders given by -library use=DIR as an add-on's network libraries.
type fakeLibrary struct {
	dirs map[string]string
}

func (l *fakeLibrary) Status(_ string, uses []addonapi.LibraryUse) []addonapi.LibraryStatus {
	out := make([]addonapi.LibraryStatus, 0, len(uses))
	for _, u := range uses {
		dir, ok := l.dirs[u.ID]
		if !ok {
			out = append(out, addonapi.LibraryStatus{Use: u.ID, State: addonapi.LibraryNone})
			continue
		}
		name := filepath.Base(filepath.Clean(dir))
		if fi, err := os.Stat(dir); err == nil && fi.IsDir() {
			out = append(out, addonapi.LibraryStatus{Use: u.ID, State: addonapi.LibraryOK, Name: name})
		} else {
			out = append(out, addonapi.LibraryStatus{Use: u.ID, State: addonapi.LibraryUnreachable, Name: name})
		}
	}
	return out
}

func (l *fakeLibrary) openRoot(use string) (*os.Root, error) {
	dir, ok := l.dirs[use]
	if !ok {
		return nil, serve.ErrLibraryNone
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, serve.ErrLibraryUnreachable
	}
	return root, nil
}

func mapLibraryErr(err error) error {
	if errors.Is(err, os.ErrNotExist) {
		return serve.ErrLibraryNotFound
	}
	if strings.Contains(err.Error(), "escapes") {
		return addonapi.Errorf(addonapi.CodeBadRequest, "the path leads out of the library folder")
	}
	return err
}

// List pages the way the device does (libraries.Manager.List): the cursor is the number of entries
// already given, anything else is refused with the device's error, and max is held to
// addonapi.MaxLibraryList. An add-on that pages here pages the same on a device.
func (l *fakeLibrary) List(_ context.Context, _, use, p, cursor string, max int) ([]addonapi.LibraryEntry, string, error) {
	root, err := l.openRoot(use)
	if err != nil {
		return nil, "", err
	}
	defer root.Close()

	offset := 0
	if cursor != "" {
		n, perr := strconv.Atoi(cursor)
		if perr != nil || n < 0 {
			return nil, "", addonapi.Errorf(addonapi.CodeBadRequest, "the cursor is not valid")
		}
		offset = n
	}
	if max <= 0 || max > addonapi.MaxLibraryList {
		max = addonapi.MaxLibraryList
	}

	target := "."
	if p != "" {
		target = p
	}
	f, err := root.Open(target)
	if err != nil {
		return nil, "", mapLibraryErr(err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, "", mapLibraryErr(err)
	}
	if !fi.IsDir() {
		return nil, "", addonapi.Errorf(addonapi.CodeBadRequest, "%q is not a folder", p)
	}
	des, err := f.ReadDir(-1)
	if err != nil {
		return nil, "", err
	}
	entries := make([]addonapi.LibraryEntry, 0, len(des))
	for _, de := range des {
		name := de.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		rel := name
		if p != "" {
			rel = p + "/" + name
		}
		efi, err := root.Stat(rel)
		if err != nil {
			continue
		}
		var sz int64
		if !efi.IsDir() {
			sz = efi.Size()
		}
		entries = append(entries, addonapi.LibraryEntry{
			Name:  name,
			Dir:   efi.IsDir(),
			Size:  sz,
			MTime: efi.ModTime().Unix(),
		})
	}
	slices.SortFunc(entries, func(a, b addonapi.LibraryEntry) int { return cmp.Compare(a.Name, b.Name) })
	if offset >= len(entries) {
		return []addonapi.LibraryEntry{}, "", nil
	}
	end := min(offset+max, len(entries))
	next := ""
	if end < len(entries) {
		next = strconv.Itoa(end)
	}
	return entries[offset:end], next, nil
}

func (l *fakeLibrary) Stat(_ context.Context, _, use, p string) (addonapi.LibraryEntry, error) {
	root, err := l.openRoot(use)
	if err != nil {
		return addonapi.LibraryEntry{}, err
	}
	defer root.Close()

	target := "."
	name := ""
	if p != "" {
		target = p
		name = path.Base(p)
	}
	fi, err := root.Stat(target)
	if err != nil {
		return addonapi.LibraryEntry{}, mapLibraryErr(err)
	}
	var sz int64
	if !fi.IsDir() {
		sz = fi.Size()
	}
	return addonapi.LibraryEntry{Name: name, Dir: fi.IsDir(), Size: sz, MTime: fi.ModTime().Unix()}, nil
}

type localLibraryFile struct {
	f    *os.File
	size int64
	view string // the file's own path, when opened with keep
}

func (lf *localLibraryFile) ReadAt(p []byte, off int64) (int, error) { return lf.f.ReadAt(p, off) }
func (lf *localLibraryFile) Size() int64                             { return lf.size }
func (lf *localLibraryFile) Close() error                            { return lf.f.Close() }

// ViewPath is the local file itself for a file opened with keep: the fake keeps nothing, and the
// folder it serves is the author's own, so the path a device would give is the real one here.
func (lf *localLibraryFile) ViewPath() string { return lf.view }

// Forget does nothing: the fake keeps no cache.
func (l *fakeLibrary) Forget(_, _, _ string) error { return nil }

func (l *fakeLibrary) Open(_ context.Context, _, use, p string, keep bool) (serve.LibraryFile, error) {
	root, err := l.openRoot(use)
	if err != nil {
		return nil, err
	}
	defer root.Close()

	f, err := root.Open(p)
	if err != nil {
		return nil, mapLibraryErr(err)
	}
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, mapLibraryErr(err)
	}
	if fi.IsDir() {
		_ = f.Close()
		return nil, addonapi.Errorf(addonapi.CodeBadRequest, "%q is a folder, not a file", p)
	}
	out := &localLibraryFile{f: f, size: fi.Size()}
	if keep {
		if dir, ok := l.dirs[use]; ok {
			out.view = filepath.Join(dir, filepath.FromSlash(p))
		}
	}
	return out, nil
}
