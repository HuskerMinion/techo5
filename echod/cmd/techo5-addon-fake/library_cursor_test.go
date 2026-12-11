package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/libraries"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// The fake and the device page library.list the same way: over one folder, every cursor an add-on
// can send gets the same names, the same next cursor and the same refusal from both, so an add-on
// that pages on the fake pages on a device.
func TestTheFakeAndTheDeviceAgreeOnListCursors(t *testing.T) {
	share := t.TempDir()
	names := []string{"alpha.rom", "bravo.rom", "charlie.rom", "delta.rom", "echo.rom", "Zulu.rom", "10.rom", "9.rom"}
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(share, n), []byte(n), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(share, "zfolder"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(share, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(share, ".hidden"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	total := len(names) + 2

	state := t.TempDir()
	opts := libraries.Options{
		ConfigPath: filepath.Join(state, "libraries.json"),
		CacheDir:   filepath.Join(state, "cache"),
		ViewsDir:   filepath.Join(state, "views"),
		Connector:  libraries.NewDirConnector(share),
		FreeSpace:  func(string) (int64, error) { return 10 << 30, nil },
	}
	if os.Geteuid() != 0 {
		opts.Chown = func(string, int, int) error { return nil }
	}
	device, err := libraries.New(opts)
	if err != nil {
		t.Fatalf("libraries.New: %v", err)
	}
	t.Cleanup(func() { _ = device.Close() })
	ctx := context.Background()
	v, err := device.Add(ctx, libraries.Library{Name: "Games", Host: "198.51.100.10", Share: "games"})
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if err := device.Assign("emu", "roms", v.ID, ""); err != nil {
		t.Fatalf("Assign: %v", err)
	}
	fake := &fakeLibrary{dirs: map[string]string{"roms": share}}

	type answer struct {
		Names []string
		Next  string
		Code  string
		Msg   string
	}
	ask := func(list func(context.Context, string, string, string, string, int) ([]addonapi.LibraryEntry, string, error), path, cursor string, max int) answer {
		entries, next, err := list(ctx, "emu", "roms", path, cursor, max)
		a := answer{Next: next}
		if err != nil {
			var apiErr *addonapi.Error
			if !errors.As(err, &apiErr) {
				t.Fatalf("list(%q, cursor %q, max %d): %v is not an API error", path, cursor, max, err)
			}
			a.Code, a.Msg = apiErr.Code, apiErr.Message
			return a
		}
		if entries == nil {
			t.Errorf("list(%q, cursor %q, max %d) gave nil entries, want an empty list", path, cursor, max)
		}
		a.Names = []string{}
		for _, e := range entries {
			a.Names = append(a.Names, e.Name)
		}
		return a
	}

	// Every cursor either side hands out, at several page sizes, plus the ones neither does: past
	// the end, a name (what the fake once used), negative, signed, spaced, fractional, too large.
	cursors := []string{"", "0", "1", "2", fmt.Sprint(total - 1), fmt.Sprint(total), fmt.Sprint(total + 1), "007",
		"+3", "-1", "-0", " 2", "2 ", "1.5", "0x2", "bravo.rom", "zfolder", "not-a-number", "99999999999999999999999"}
	for _, path := range []string{"", "empty"} {
		for _, max := range []int{-1, 0, 1, 2, 3, total, total + 1, addonapi.MaxLibraryList, addonapi.MaxLibraryList + 1} {
			for _, c := range cursors {
				d, f := ask(device.List, path, c, max), ask(fake.List, path, c, max)
				if !reflect.DeepEqual(d, f) {
					t.Errorf("list(%q, cursor %q, max %d): device %+v, fake %+v", path, c, max, d, f)
				}
			}
		}
	}

	// Walking the folder by each side's own cursors gives the same pages, and each side takes the
	// other's cursor.
	for _, max := range []int{1, 2, 3, 4} {
		dc, fc := "", ""
		for page := 0; ; page++ {
			d, f := ask(device.List, "", dc, max), ask(fake.List, "", fc, max)
			if !reflect.DeepEqual(d, f) {
				t.Fatalf("max %d page %d: device %+v, fake %+v", max, page, d, f)
			}
			if d.Code != "" {
				t.Fatalf("max %d page %d: refused: %+v", max, page, d)
			}
			if d.Next == "" {
				break
			}
			if page > total {
				t.Fatalf("max %d: the walk does not end", max)
			}
			dc, fc = f.Next, d.Next
		}
	}

	// The refusal is the device's: bad_request, in its words.
	bad := ask(fake.List, "", "bravo.rom", 2)
	if bad.Code != addonapi.CodeBadRequest || bad.Msg != "the cursor is not valid" {
		t.Errorf("fake refusal of a name cursor = %+v", bad)
	}
}
