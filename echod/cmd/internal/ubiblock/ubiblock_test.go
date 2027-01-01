//go:build linux

package ubiblock

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The usage line is how techo5-dot's tools tell a ubiblock with update from an older one: they run it
// with no arguments and look for "update" in what it prints.
func TestUsage(t *testing.T) {
	for _, args := range [][]string{nil, {"create"}, {"remove", "a", "b"}, {"update", "/dev/ubi0_0"}, {"wipe", "/dev/ubi0_0"}} {
		var stderr bytes.Buffer
		if got := Main(args, &stderr); got != 2 {
			t.Errorf("Main(%q) = %d, want 2", args, got)
		}
		if !strings.Contains(stderr.String(), "ubiblock update") {
			t.Errorf("Main(%q) printed %q, not the usage naming update", args, stderr.String())
		}
	}
}

// Not a UBI volume: the ioctl fails and says on what, with exit status 1.
func TestNotAVolume(t *testing.T) {
	dir := t.TempDir()
	vol := filepath.Join(dir, "vol")
	img := filepath.Join(dir, "img")
	for _, p := range []string{vol, img} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"create", vol}, {"remove", vol}, {"update", vol, img}, {"create", filepath.Join(dir, "none")}} {
		var stderr bytes.Buffer
		if got := Main(args, &stderr); got != 1 {
			t.Errorf("Main(%q) = %d, want 1", args, got)
		}
		if !strings.HasPrefix(stderr.String(), "ubiblock") {
			t.Errorf("Main(%q) printed %q", args, stderr.String())
		}
	}
	// update reads the image before it touches the volume: a missing image leaves the volume alone.
	if b, _ := os.ReadFile(vol); string(b) != "x" {
		t.Errorf("volume changed to %q", b)
	}
}
