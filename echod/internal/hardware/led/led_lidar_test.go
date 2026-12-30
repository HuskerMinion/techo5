package led

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func channelRingFixture(t *testing.T, max string) string {
	t.Helper()
	dir := t.TempDir()
	for seg := range Segments {
		for _, col := range ringChannelColors {
			ledDir := filepath.Join(dir, fmt.Sprintf("ring%d:%s", seg+1, col))
			if err := os.MkdirAll(ledDir, 0o755); err != nil {
				t.Fatal(err)
			}
			for name, v := range map[string]string{"brightness": "0\n", "max_brightness": max + "\n", "trigger": "[none]\n"} {
				if err := os.WriteFile(filepath.Join(ledDir, name), []byte(v), 0o644); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	return dir
}

func TestChannelRingWritesChangedChannelsAndScales(t *testing.T) {
	dir := channelRingFixture(t, "255")
	r, ok := findChannelRing(dir)
	if !ok || !r.Present() {
		t.Fatal("per-channel LED ring was not detected")
	}

	segs := make([]Color, Segments)
	segs[0] = Color{R: 12, G: 34, B: 56}
	segs[11] = Color{R: 255, G: 0, B: 128}
	if err := r.SetSegments(segs); err != nil {
		t.Fatal(err)
	}

	check := func(name, want string) {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(dir, name, "brightness"))
		if err != nil {
			t.Fatal(err)
		}
		if string(b) != want {
			t.Errorf("%s brightness = %q, want %q", name, string(b), want)
		}
	}
	check("ring1:red", "12")
	check("ring1:green", "34")
	check("ring1:blue", "56")
	check("ring12:red", "255")
	check("ring12:green", "0")
	check("ring12:blue", "128")

	// Unchanged channel files are not rewritten on subsequent frames.
	unchanged := filepath.Join(dir, "ring1:red", "brightness")
	if err := os.Remove(unchanged); err != nil {
		t.Fatal(err)
	}
	segs[11].G = 77
	if err := r.SetSegments(segs); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(unchanged); !os.IsNotExist(err) {
		t.Error("an unchanged LED channel was rewritten")
	}
	check("ring12:green", "77")

	frame, err := r.Frame()
	if err != nil || len(frame) != Channels || frame[3*11+1] != 77 {
		t.Errorf("Frame() = %v, %v; want cached 36-channel frame", frame, err)
	}
	if err := r.SetCurrent(0); err != nil {
		t.Errorf("SetCurrent: %v", err)
	}
	if err := r.SetBootAnimation(false); err != nil {
		t.Errorf("SetBootAnimation(false): %v", err)
	}
}

func TestChannelRingRejectsIncompleteRing(t *testing.T) {
	dir := channelRingFixture(t, "255")
	if err := os.RemoveAll(filepath.Join(dir, "ring12:blue")); err != nil {
		t.Fatal(err)
	}
	if _, ok := findChannelRing(dir); ok {
		t.Error("an incomplete per-channel ring was accepted")
	}
}
