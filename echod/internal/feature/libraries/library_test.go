package libraries

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi/serve"
)

func assertBadRequest(t *testing.T, err error, desc string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: expected bad_request, got nil", desc)
	}
	var apiErr *addonapi.Error
	if !errors.As(err, &apiErr) || apiErr.Code != addonapi.CodeBadRequest {
		t.Fatalf("%s: err = %v, want CodeBadRequest", desc, err)
	}
}

func TestUnassignedReturnsErrLibraryNone(t *testing.T) {
	m := newTestManager(t, NewDirConnector(t.TempDir()))
	ctx := context.Background()

	st := m.Status("games", []addonapi.LibraryUse{{ID: "roms"}, {ID: "saves"}})
	if len(st) != 2 || st[0].State != addonapi.LibraryNone || st[0].Name != "" || st[1].State != addonapi.LibraryNone {
		t.Fatalf("Status = %+v", st)
	}
	if _, _, err := m.List(ctx, "games", "roms", "", "", 10); !errors.Is(err, serve.ErrLibraryNone) {
		t.Errorf("List err = %v, want ErrLibraryNone", err)
	}
	if _, err := m.Stat(ctx, "games", "roms", "a.rom"); !errors.Is(err, serve.ErrLibraryNone) {
		t.Errorf("Stat err = %v, want ErrLibraryNone", err)
	}
	if _, err := m.Open(ctx, "games", "roms", "a.rom", false); !errors.Is(err, serve.ErrLibraryNone) {
		t.Errorf("Open err = %v, want ErrLibraryNone", err)
	}
}

func TestPathAndSymlinkConfinement(t *testing.T) {
	outer := t.TempDir()
	outsideFile := filepath.Join(outer, "outside.txt")
	if err := os.WriteFile(outsideFile, []byte("outside secret"), 0o644); err != nil {
		t.Fatal(err)
	}

	shareRoot := filepath.Join(outer, "share")
	otherDir := filepath.Join(shareRoot, "other")
	snesDir := filepath.Join(shareRoot, "games", "snes")
	subDir := filepath.Join(snesDir, "sub")
	for _, d := range []string{otherDir, subDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(otherDir, "secret.txt"), []byte("other folder"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(snesDir, "zelda.sfc"), []byte("hyrule"), 0o644); err != nil {
		t.Fatal(err)
	}

	m := newTestManager(t, NewDirConnector(shareRoot))
	ctx := context.Background()

	v, err := m.Add(ctx, Library{
		Name:   "NAS Games",
		Host:   "198.51.100.10",
		Share:  "media",
		Folder: "games",
	})
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if err := m.Assign("emu", "roms", v.ID, "snes"); err != nil {
		t.Fatalf("Assign: %v", err)
	}

	// Lexical traversal and invalid paths are refused on List, Stat, and Open.
	for _, bad := range []string{
		"..",
		"../secret.txt",
		"../../other/secret.txt",
		"sub/../../other/secret.txt",
		"sub/../zelda.sfc",
		"/etc/passwd",
		`sub\zelda.sfc`,
		"bad\x00name",
	} {
		_, _, err := m.List(ctx, "emu", "roms", bad, "", 10)
		assertBadRequest(t, err, "List "+bad)
		_, err = m.Stat(ctx, "emu", "roms", bad)
		assertBadRequest(t, err, "Stat "+bad)
		_, err = m.Open(ctx, "emu", "roms", bad, false)
		assertBadRequest(t, err, "Open "+bad)
	}

	if runtime.GOOS == "windows" {
		return
	}

	// Symbolic links inside the assignment folder work; links escaping it or looping are refused.
	links := [][2]string{
		{filepath.Join(subDir, "good.sfc"), "../zelda.sfc"},
		{filepath.Join(snesDir, "escape_rel.txt"), "../../other/secret.txt"},
		{filepath.Join(snesDir, "escape_abs.txt"), outsideFile},
		{filepath.Join(snesDir, "escape_dir"), "../../other"},
		{filepath.Join(snesDir, "loop_a"), "loop_b"},
		{filepath.Join(snesDir, "loop_b"), "loop_a"},
	}
	for _, l := range links {
		if err := os.Symlink(l[1], l[0]); err != nil {
			t.Fatalf("Symlink(%s -> %s): %v", l[0], l[1], err)
		}
	}

	// In-folder symlink works.
	f, err := m.Open(ctx, "emu", "roms", "sub/good.sfc", false)
	if err != nil {
		t.Fatalf("Open in-folder symlink: %v", err)
	}
	buf := make([]byte, 6)
	if n, err := f.ReadAt(buf, 0); err != nil || n != 6 || string(buf) != "hyrule" {
		t.Fatalf("ReadAt good symlink = (%d, %q, %v)", n, string(buf), err)
	}
	_ = f.Close()

	// Escaping symlinks and loops are refused.
	for _, bad := range []string{
		"escape_rel.txt",
		"escape_abs.txt",
		"escape_dir/secret.txt",
		"loop_a",
	} {
		_, err := m.Stat(ctx, "emu", "roms", bad)
		assertBadRequest(t, err, "Stat symlink "+bad)
		_, err = m.Open(ctx, "emu", "roms", bad, false)
		assertBadRequest(t, err, "Open symlink "+bad)
	}
	_, _, err = m.List(ctx, "emu", "roms", "escape_dir", "", 10)
	assertBadRequest(t, err, "List escape_dir")
}

func TestListSortedPagingAndHidden(t *testing.T) {
	shareRoot := t.TempDir()
	for _, name := range []string{
		"charlie.rom",
		"alpha.rom",
		"echo.rom",
		"bravo.rom",
		"delta.rom",
		".DS_Store",
		".hidden",
		"thumbs.db",
		"desktop.ini",
	} {
		if err := os.WriteFile(filepath.Join(shareRoot, name), []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(shareRoot, "zfolder"), 0o755); err != nil {
		t.Fatal(err)
	}

	conn := &DirConnector{
		Root: shareRoot,
		Hidden: map[string]bool{
			"thumbs.db":   true,
			"desktop.ini": true,
		},
	}
	m := newTestManager(t, conn)
	ctx := context.Background()

	v, err := m.Add(ctx, Library{Name: "Games", Host: "198.51.100.10", Share: "games"})
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if err := m.Assign("emu", "roms", v.ID, ""); err != nil {
		t.Fatalf("Assign: %v", err)
	}

	var got []string
	cursor := ""
	pages := 0
	for {
		entries, next, err := m.List(ctx, "emu", "roms", "", cursor, 2)
		if err != nil {
			t.Fatalf("List page %d: %v", pages, err)
		}
		pages++
		for _, e := range entries {
			got = append(got, e.Name)
			if e.Name == "zfolder" && (!e.Dir || e.Size != 0) {
				t.Errorf("zfolder entry = %+v, want Dir=true Size=0", e)
			}
		}
		if next == "" {
			break
		}
		cursor = next
	}

	want := []string{"alpha.rom", "bravo.rom", "charlie.rom", "delta.rom", "echo.rom", "zfolder"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("entry[%d] = %q, want %q", i, got[i], want[i])
		}
	}
	if pages != 3 {
		t.Errorf("pages = %d, want 3", pages)
	}

	// Bad cursor returns bad_request.
	_, _, err = m.List(ctx, "emu", "roms", "", "not-a-number", 10)
	assertBadRequest(t, err, "bad cursor")
	_, _, err = m.List(ctx, "emu", "roms", "", "-1", 10)
	assertBadRequest(t, err, "negative cursor")
}

func TestStatAndDirectOpen(t *testing.T) {
	shareRoot := t.TempDir()
	folder := filepath.Join(shareRoot, "secret-owner-folder")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	content := []byte("abcdefghijklmnopqrstuvwxyz0123456789")
	if err := os.WriteFile(filepath.Join(folder, "disc.bin"), content, 0o644); err != nil {
		t.Fatal(err)
	}

	m := newTestManager(t, NewDirConnector(shareRoot))
	ctx := context.Background()

	v, err := m.Add(ctx, Library{
		Name:   "Media",
		Host:   "198.51.100.10",
		Share:  "media",
		Folder: "secret-owner-folder",
	})
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if err := m.Assign("emu", "roms", v.ID, ""); err != nil {
		t.Fatalf("Assign: %v", err)
	}

	// Stat("") must not leak the owner's underlying folder name.
	rootStat, err := m.Stat(ctx, "emu", "roms", "")
	if err != nil {
		t.Fatalf("Stat root: %v", err)
	}
	if !rootStat.Dir || rootStat.Name != "" {
		t.Errorf("Stat root = %+v, want Dir=true Name=\"\"", rootStat)
	}

	// Missing path maps to ErrLibraryNotFound.
	if _, err := m.Stat(ctx, "emu", "roms", "nope.bin"); !errors.Is(err, serve.ErrLibraryNotFound) {
		t.Errorf("Stat missing err = %v, want ErrLibraryNotFound", err)
	}
	if _, err := m.Open(ctx, "emu", "roms", "nope.bin", false); !errors.Is(err, serve.ErrLibraryNotFound) {
		t.Errorf("Open missing err = %v, want ErrLibraryNotFound", err)
	}
	if _, err := m.Open(ctx, "emu", "roms", "", false); err == nil {
		t.Error("Open root folder succeeded")
	}

	// Open without keep serves concurrent range reads and writes nothing to the cache.
	f, err := m.Open(ctx, "emu", "roms", "disc.bin", false)
	if err != nil {
		t.Fatalf("Open direct: %v", err)
	}
	defer f.Close()
	if f.Size() != int64(len(content)) {
		t.Fatalf("Size = %d, want %d", f.Size(), len(content))
	}

	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(off int64) {
			defer wg.Done()
			buf := make([]byte, 8)
			n, err := f.ReadAt(buf, off)
			if err != nil || n != 8 || string(buf) != string(content[off:off+8]) {
				t.Errorf("ReadAt(%d) = (%d, %q, %v)", off, n, string(buf), err)
			}
		}(int64(i * 3))
	}
	wg.Wait()

	if m.BytesUsed() != 0 || m.BytesWrittenToday() != 0 {
		t.Errorf("direct open wrote to cache: used=%d written=%d", m.BytesUsed(), m.BytesWrittenToday())
	}
}
