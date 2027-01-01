package led

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

// makeColorRing makes n modules named as the Echo 4th gen's LP5036s do (lp5036:ledmod_N, with the colon
// left out of the path as classRing does), each taking its color as "R G B" in a color attribute, as
// Amazon's 4.9 kernel has it.
func makeColorRing(t *testing.T, chip string, n int) string {
	t.Helper()
	prefix := filepath.Join(t.TempDir(), chip+"-ledmod_")
	for i := range n {
		dir := prefix + strconv.Itoa(i)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for name, v := range map[string]string{"color": "0 0 0\n", "brightness": "0\n",
			"max_brightness": "255\n", "trigger": "none\n"} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(v), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	return prefix
}

// The Echo 4th gen's twenty-four LP5036 modules are its ring: segment s (clockwise from the back, 30
// degrees apart) is ledmod_(24-2s) mod 24, the modules running counterclockwise, and the module between two
// segments shows their average.
func TestTheLaserRingTakesTwelveSegmentsOnTwentyFourLEDs(t *testing.T) {
	prefix := makeColorRing(t, "lp5036", laserModules)
	r, ok := newClassRing(prefix)
	if !ok {
		t.Fatal("the twenty-four-LED ring was not taken")
	}
	if !r.Present() || !r.Class() || r.Single() || len(r.classDirs) != laserModules {
		t.Fatalf("not taken for twenty-four class devices: %d", len(r.classDirs))
	}
	// It is found by the same scan as the others, whatever its chip is called.
	if r, ok := findClassRing(filepath.Dir(prefix)); !ok || len(r.classDirs) != laserModules {
		t.Error("the ring was not found by the scan")
	}

	frame := make([]byte, Channels)
	set := func(seg int, rgb ...byte) { copy(frame[3*seg:], rgb) }
	set(0, 200, 0, 0)  // the back: ledmod_0
	set(3, 0, 100, 0)  // 90 degrees clockwise (9 o'clock from above): ledmod_18
	set(9, 0, 0, 255)  // 270 degrees clockwise (3 o'clock): ledmod_6
	set(6, 10, 20, 30) // the front (12 o'clock): ledmod_12
	if err := r.SetFrame(frame); err != nil {
		t.Fatal(err)
	}
	for k, want := range map[int]string{
		0:  "200 0 0",
		23: "100 0 0", // between segment 0 and segment 1
		1:  "100 0 0", // between segment 11 and segment 0
		22: "0 0 0",   // segment 1
		18: "0 100 0",
		17: "0 50 0", // between segment 3 and segment 4
		6:  "0 0 255",
		7:  "0 0 128", // between segment 8 and segment 9, rounded
		12: "10 20 30",
	} {
		if got := readAttr(t, prefix+strconv.Itoa(k)+"/color"); got != want {
			t.Errorf("ledmod_%d %q, want %q", k, got, want)
		}
	}
	if got := readAttr(t, prefix+"23/brightness"); got != "255" {
		t.Errorf("ledmod_23 brightness %q", got)
	}

	// Only the modules a changed segment reaches are written again.
	if err := os.WriteFile(prefix+"0/color", []byte("marker"), 0o644); err != nil {
		t.Fatal(err)
	}
	set(6, 0, 0, 0)
	if err := r.SetFrame(frame); err != nil {
		t.Fatal(err)
	}
	if got := readAttr(t, prefix+"12/color"); got != "0 0 0" {
		t.Errorf("ledmod_12 %q", got)
	}
	if got := readAttr(t, prefix+"0/color"); got != "marker" {
		t.Errorf("an unchanged LED was written again: %q", got)
	}
}

// Only twenty-four LP5036 modules are the Echo 4th gen's ring: other counts of them, and twenty-four of
// another chip, are taken as a ring of twelve, and a full twelve of an LP5036 is still the Dot's ring.
func TestOnlyTwentyFourLP5036ModulesAreTheLaserRing(t *testing.T) {
	for _, c := range []struct {
		chip string
		n    int
	}{{"lp5036", 13}, {"lp5036", 23}, {"is31fl3246", 24}} {
		r, ok := newClassRing(makeColorRing(t, c.chip, c.n))
		if !ok || len(r.classDirs) != Segments {
			t.Errorf("%s with %d modules was taken as %d", c.chip, c.n, len(r.classDirs))
		}
	}
	r, ok := newClassRing(makeColorRing(t, "lp5036", Segments))
	if !ok || len(r.classDirs) != Segments {
		t.Error("twelve LP5036 modules are not the ring")
	}
	if r, ok := newClassRing(makeColorRing(t, "lp5036", 25)); ok && len(r.classDirs) == laserModules {
		t.Error("twenty-five LP5036 modules were taken as the Echo 4th gen's ring")
	}
}
