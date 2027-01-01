package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

func TestLibraryFlags(t *testing.T) {
	var f libraryFlags
	if err := f.Set("roms=/tmp/roms"); err != nil {
		t.Fatal(err)
	}
	if err := f.Set("bios=/tmp/bios"); err != nil {
		t.Fatal(err)
	}
	if f["roms"] != "/tmp/roms" || f["bios"] != "/tmp/bios" {
		t.Fatalf("flags = %v", f)
	}
	for _, bad := range []string{"", "roms", "roms=", "=dir", "BadName=/tmp"} {
		if err := f.Set(bad); err == nil {
			t.Errorf("Set(%q) succeeded, want error", bad)
		}
	}
}

// With -library use=DIR, the fake serves local folders through the device's library ops and data
// socket, leaving unchosen uses as none and refusing escapes and write uses.
func TestTheFakeServesLibraries(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("the API refuses root")
	}
	dir, err := os.MkdirTemp("", "afake")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)

	romsDir := filepath.Join(dir, "nas_games")
	if err := os.MkdirAll(filepath.Join(romsDir, "snes"), 0o755); err != nil {
		t.Fatal(err)
	}
	romData := []byte("super-nintendo-rom-bytes")
	if err := os.WriteFile(filepath.Join(romsDir, "snes", "zelda.sfc"), romData, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(romsDir, ".DS_Store"), []byte("hidden"), 0o644); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(dir, "secret.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(romsDir, "escape.txt")); err != nil {
		t.Fatal(err)
	}

	man := filepath.Join(dir, "addon.json")
	if err := os.WriteFile(man, []byte(`{"id":"games","version":"0.1.0","command":["games"],"ports":[],"root":false,
	 "memory_mb":20,"api":1,"capabilities":["library.read"],
	 "libraries":[{"id":"roms","for":"Your game collection"},{"id":"bios","for":"System firmware"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}

	in, keys := io.Pipe()
	out := &syncBuffer{}
	done := make(chan error, 1)
	go func() {
		done <- runWith(man, "", filepath.Join(dir, "run"), "show", nil, in, out, drawing{}, map[string]string{"roms": romsDir})
	}()
	waitFor(t, out, "export TECHO5_ADDON_API=")
	apiPath := regexp.MustCompile(`TECHO5_ADDON_API=(\S+)`).FindStringSubmatch(out.String())[1]

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := addonapi.Dial(ctx, apiPath)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	statuses, err := c.LibraryStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(statuses) != 2 ||
		statuses[0] != (addonapi.LibraryStatus{Use: "roms", State: addonapi.LibraryOK, Name: "nas_games"}) ||
		statuses[1] != (addonapi.LibraryStatus{Use: "bios", State: addonapi.LibraryNone}) {
		t.Fatalf("statuses = %+v", statuses)
	}

	// Hidden files and symlinks leading outside are omitted from listing.
	rootList, err := c.LibraryList(ctx, "roms", "", "")
	if err != nil || len(rootList.Entries) != 1 || rootList.Entries[0].Name != "snes" || !rootList.Entries[0].Dir {
		t.Fatalf("root list = %+v %v", rootList, err)
	}
	snesList, err := c.LibraryList(ctx, "roms", "snes", "")
	if err != nil || len(snesList.Entries) != 1 || snesList.Entries[0].Name != "zelda.sfc" || snesList.Entries[0].Size != int64(len(romData)) {
		t.Fatalf("snes list = %+v %v", snesList, err)
	}

	// Unchosen use answers unavailable; symlink escaping the folder is refused.
	if _, err := c.LibraryList(ctx, "bios", "", ""); addonapi.CodeOf(err) != addonapi.CodeUnavailable {
		t.Errorf("unchosen use: %v", err)
	}
	if _, err := c.LibraryOpen(ctx, "roms", "escape.txt", false); err == nil {
		t.Error("symlink escaping folder was opened")
	}

	st, err := c.LibraryStat(ctx, "roms", "snes/zelda.sfc")
	if err != nil || st.Name != "zelda.sfc" || st.Dir || st.Size != int64(len(romData)) {
		t.Fatalf("stat = %+v %v", st, err)
	}

	h, err := c.LibraryOpen(ctx, "roms", "snes/zelda.sfc", true)
	if err != nil || h.Handle != 1 || h.Size != int64(len(romData)) {
		t.Fatalf("open = %+v %v", h, err)
	}
	ld, err := addonapi.DialLibraryData(ctx, filepath.Join(filepath.Dir(apiPath), addonapi.LibrarySocketName))
	if err != nil {
		t.Fatal(err)
	}
	defer ld.Close()

	got := make([]byte, 8)
	if n, err := ld.ReadAt(h.Handle, got, 6); err != nil || n != 8 || !bytes.Equal(got, romData[6:14]) {
		t.Fatalf("range read: n=%d err=%v got=%q", n, err, got)
	}
	tail := make([]byte, 16)
	if n, err := ld.ReadAt(h.Handle, tail, int64(len(romData)-5)); !errors.Is(err, io.EOF) || n != 5 || !bytes.Equal(tail[:5], romData[len(romData)-5:]) {
		t.Fatalf("eof read: n=%d err=%v", n, err)
	}
	if err := c.LibraryClose(ctx, h.Handle); err != nil {
		t.Fatal(err)
	}

	_, _ = io.WriteString(keys, "quit\n")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestTheFakeRejectsInvalidLibraryManifest(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{
		"cap without libraries": `{"id":"games","version":"0.1.0","command":["games"],"ports":[],"root":false,"memory_mb":20,"api":1,"capabilities":["library.read"]}`,
		"libraries without cap": `{"id":"games","version":"0.1.0","command":["games"],"ports":[],"root":false,"memory_mb":20,"api":1,"capabilities":["timers"],"libraries":[{"id":"roms","for":"Games"}]}`,
		"write in library1":     `{"id":"games","version":"0.1.0","command":["games"],"ports":[],"root":false,"memory_mb":20,"api":1,"capabilities":["library.read"],"libraries":[{"id":"saves","for":"Saves","write":true}]}`,
	} {
		man := filepath.Join(dir, name+".json")
		if err := os.WriteFile(man, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := runWith(man, "", "", "show", nil, strings.NewReader(""), io.Discard, drawing{}, nil); err == nil {
			t.Errorf("%s: manifest was taken", name)
		}
	}
}
