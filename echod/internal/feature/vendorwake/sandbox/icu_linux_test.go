//go:build linux

package sandbox

import (
	"os"
	"path/filepath"
	"testing"
)

// The store's system tree gets an empty usr/icu, so the Echo Show 8 2nd gen's libc finds no ICU and
// goes on instead of dying before main (#866); an existing one is left as it is, and a symlink at
// either step is refused rather than followed out of the store.
func TestEnsureICUDir(t *testing.T) {
	sys := t.TempDir()
	if err := ensureICUDir(sys); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Lstat(filepath.Join(sys, "usr", "icu")); err != nil || !st.IsDir() {
		t.Fatalf("usr/icu: %v, %v", st, err)
	}
	keep := filepath.Join(sys, "usr", "icu", "keep")
	if err := os.WriteFile(keep, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ensureICUDir(sys); err != nil {
		t.Fatalf("second time: %v", err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("an existing usr/icu was changed: %v", err)
	}

	for _, at := range []string{"usr", "usr/icu"} {
		sys := t.TempDir()
		outside := t.TempDir()
		if at == "usr/icu" {
			if err := os.Mkdir(filepath.Join(sys, "usr"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Symlink(outside, filepath.Join(sys, at)); err != nil {
			t.Fatal(err)
		}
		if err := ensureICUDir(sys); err == nil {
			t.Errorf("a symlink at %s was followed", at)
		}
		if entries, _ := os.ReadDir(outside); len(entries) != 0 {
			t.Errorf("a symlink at %s: something was made outside the store: %v", at, entries)
		}
	}
}
