package vendorwake

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWriteWantLocalesContentAndMode(t *testing.T) {
	store := t.TempDir()
	wantPath := filepath.Join(store, DirName, WantName)

	if err := WriteWantLocales(store, "es-MX"); err != nil {
		t.Fatalf("WriteWantLocales(es-MX): %v", err)
	}
	got, err := os.ReadFile(wantPath)
	if err != nil {
		t.Fatalf("read want: %v", err)
	}
	if string(got) != "es-MX\n" {
		t.Fatalf("want content = %q, want %q", got, "es-MX\n")
	}
	st, err := os.Lstat(wantPath)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o644 {
		t.Errorf("want mode = %#o, want 0644", st.Mode().Perm())
	}
	if _, err := os.Lstat(wantPath + ".tmp"); !os.IsNotExist(err) {
		t.Errorf("temporary file %s.tmp left behind (err=%v)", wantPath, err)
	}

	// Multiple locales are sorted, deduplicated, one per line, with en-US omitted (always adopted).
	if err := WriteWantLocales(store, "es-MX", Locale, "en-GB", "es-MX"); err != nil {
		t.Fatalf("WriteWantLocales(multi): %v", err)
	}
	got, err = os.ReadFile(wantPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "en-GB\nes-MX\n" {
		t.Fatalf("multi want content = %q, want %q", got, "en-GB\nes-MX\n")
	}
	// Verify exact compatibility with boot.sh's reader: strip whitespace, drop blank lines, join with ','.
	lines := strings.Split(strings.TrimSuffix(string(got), "\n"), "\n")
	if joined := strings.Join(lines, ","); joined != "en-GB,es-MX" {
		t.Fatalf("boot.sh joined locales = %q, want %q", joined, "en-GB,es-MX")
	}
}

func TestWriteWantLocalesNoRewriteWhenUnchanged(t *testing.T) {
	store := t.TempDir()
	wantPath := filepath.Join(store, DirName, WantName)

	if err := WriteWantLocales(store, "es-MX"); err != nil {
		t.Fatal(err)
	}
	past := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := os.Chtimes(wantPath, past, past); err != nil {
		t.Fatal(err)
	}

	if err := WriteWantLocales(store, "es-MX"); err != nil {
		t.Fatalf("second WriteWantLocales: %v", err)
	}
	if err := WriteWantLocales(store, Locale, "es-MX"); err != nil {
		t.Fatalf("equivalent WriteWantLocales: %v", err)
	}
	st, err := os.Lstat(wantPath)
	if err != nil {
		t.Fatal(err)
	}
	if !st.ModTime().Equal(past) {
		t.Fatalf("want was rewritten when unchanged: mtime %v, want %v", st.ModTime(), past)
	}
	if _, err := os.Lstat(wantPath + ".tmp"); !os.IsNotExist(err) {
		t.Errorf("temporary file created on unchanged write (err=%v)", err)
	}
}

func TestWriteWantLocalesRemovalForDefault(t *testing.T) {
	store := t.TempDir()
	dir := filepath.Join(store, DirName)
	wantPath := filepath.Join(dir, WantName)

	// Calling for en-US before vendor-wake exists is a no-op and creates nothing.
	if err := WriteWantLocales(store, Locale); err != nil {
		t.Fatalf("en-US on empty store: %v", err)
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Fatalf("vendor-wake directory should not be created for en-US (err=%v)", err)
	}

	if err := WriteWantLocales(store, "es-MX"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(wantPath); err != nil {
		t.Fatalf("want missing after write: %v", err)
	}

	// Switching back to plain en-US removes the file.
	if err := WriteWantLocales(store, Locale); err != nil {
		t.Fatalf("WriteWantLocales(en-US): %v", err)
	}
	if _, err := os.Lstat(wantPath); !os.IsNotExist(err) {
		t.Fatalf("want should be removed for en-US (err=%v)", err)
	}

	// Removing again when already absent succeeds.
	if err := WriteWantLocales(store, Locale); err != nil {
		t.Fatalf("second removal for en-US: %v", err)
	}
	if err := WriteWantLocales(store); err != nil {
		t.Fatalf("empty locales when absent: %v", err)
	}
}

func TestWriteWantLocalesRefusesSymlink(t *testing.T) {
	t.Run("want is symlink", func(t *testing.T) {
		store := t.TempDir()
		dir := filepath.Join(store, DirName)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		outside := filepath.Join(t.TempDir(), "target")
		if err := os.WriteFile(outside, []byte("keep\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		wantPath := filepath.Join(dir, WantName)
		if err := os.Symlink(outside, wantPath); err != nil {
			t.Fatal(err)
		}

		if err := WriteWantLocales(store, "es-MX"); err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Fatalf("write over symlink want: err = %v, want symlink error", err)
		}
		if err := WriteWantLocales(store, Locale); err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Fatalf("remove symlink want: err = %v, want symlink error", err)
		}
		got, err := os.ReadFile(outside)
		if err != nil || string(got) != "keep\n" {
			t.Fatalf("outside target modified: got %q err=%v", got, err)
		}
		st, err := os.Lstat(wantPath)
		if err != nil || st.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("want symlink altered: st=%v err=%v", st, err)
		}
	})

	t.Run("want.tmp is symlink", func(t *testing.T) {
		store := t.TempDir()
		dir := filepath.Join(store, DirName)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		outside := filepath.Join(t.TempDir(), "target")
		if err := os.WriteFile(outside, []byte("keep\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		tmpPath := filepath.Join(dir, WantName+".tmp")
		if err := os.Symlink(outside, tmpPath); err != nil {
			t.Fatal(err)
		}

		if err := WriteWantLocales(store, "es-MX"); err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Fatalf("write via symlink want.tmp: err = %v, want symlink error", err)
		}
		got, err := os.ReadFile(outside)
		if err != nil || string(got) != "keep\n" {
			t.Fatalf("outside target modified through want.tmp: got %q err=%v", got, err)
		}
		if _, err := os.Lstat(filepath.Join(dir, WantName)); !os.IsNotExist(err) {
			t.Fatalf("want should not be created when want.tmp is a symlink (err=%v)", err)
		}
	})

	t.Run("vendor-wake dir is symlink", func(t *testing.T) {
		store := t.TempDir()
		outsideDir := t.TempDir()
		if err := os.Symlink(outsideDir, filepath.Join(store, DirName)); err != nil {
			t.Fatal(err)
		}

		if err := WriteWantLocales(store, "es-MX"); err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Fatalf("write through symlink dir: err = %v, want symlink error", err)
		}
		if err := WriteWantLocales(store, Locale); err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Fatalf("remove through symlink dir: err = %v, want symlink error", err)
		}
		if _, err := os.Lstat(filepath.Join(outsideDir, WantName)); !os.IsNotExist(err) {
			t.Fatalf("want written into symlink target dir (err=%v)", err)
		}
	})
}

func TestWriteWantLocalesRejectsInvalidLocale(t *testing.T) {
	store := t.TempDir()
	for _, bad := range []string{"../es-MX", "es-MX\nen-GB", "es-MX,en-GB", "es MX", "-es", "es-"} {
		if err := WriteWantLocales(store, bad); err == nil {
			t.Errorf("WriteWantLocales(%q) succeeded, want error", bad)
		}
	}
}
