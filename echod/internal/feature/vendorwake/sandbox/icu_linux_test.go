//go:build linux

package sandbox

import (
	"os"
	"path/filepath"
	"syscall"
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

	// Under a umask that would leave them 0700, the directories still come out 0755, and an existing
	// one the helper's user cannot search is opened up: the helper runs as its own user.
	old := syscall.Umask(0o077)
	locked := t.TempDir()
	err := ensureICUDir(locked)
	syscall.Umask(old)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"usr", "usr/icu"} {
		if st, err := os.Stat(filepath.Join(locked, d)); err != nil || st.Mode().Perm() != 0o755 {
			t.Errorf("%s under umask 077: %v, %v", d, st.Mode().Perm(), err)
		}
	}
	shut := t.TempDir()
	if err := os.MkdirAll(filepath.Join(shut, "usr", "icu"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(shut, "usr"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := ensureICUDir(shut); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"usr", "usr/icu"} {
		if st, _ := os.Stat(filepath.Join(shut, d)); st.Mode().Perm()&0o005 != 0o005 {
			t.Errorf("existing %s left at %v", d, st.Mode().Perm())
		}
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
