package speaker

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A made-up unit file: the speaker's music rises by 3 or 4 a step to 100, the jack's differently.
func testVolumeFile(t *testing.T, steps int) string {
	t.Helper()
	var music, jack []string
	for s := range steps {
		music = append(music, fmt.Sprint(s*100/(steps-1)))
		jack = append(jack, fmt.Sprint(s*50/(steps-1)))
	}
	doc := fmt.Sprintf(`<volume_curves><speaker><music curve="%s"/></speaker><lineout><music curve="%s"/></lineout></volume_curves>`,
		strings.Join(music, ","), strings.Join(jack, ","))
	p := filepath.Join(t.TempDir(), "VolumeCurves.xml")
	if err := os.WriteFile(p, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func withVolumeFiles(t *testing.T, files ...string) {
	was := vendorVolumeFiles
	vendorVolumeFiles = files
	t.Cleanup(func() { vendorVolumeFiles = was })
}

// The Echo 2nd gen takes the speaker's music row: step 0 mute, the top step at 0 dB, each step's level
// for the filter, and nothing quieter than the step below.
func TestVendorVolumeFollowsTheUnitsCurves(t *testing.T) {
	withVolumeFiles(t, filepath.Join(t.TempDir(), "missing.xml"), testVolumeFile(t, VolumeSteps+1))
	curve, level, ok := vendorVolume("radar")
	if !ok {
		t.Fatal("the unit's curves were not taken")
	}
	if curve[0] != mute || curve[VolumeSteps] != 0 || level[VolumeSteps] != 1 {
		t.Errorf("step 0 at %g dB, top at %g dB and level %g", curve[0], curve[VolumeSteps], level[VolumeSteps])
	}
	for s := 1; s <= VolumeSteps; s++ {
		if curve[s] < curve[s-1] || level[s] < level[s-1] {
			t.Errorf("step %d at %g dB (level %g), quieter than step %d at %g dB", s, curve[s], level[s], s-1, curve[s-1])
		}
	}
	if want := float64(15*100/VolumeSteps) / 100; level[15] != want {
		t.Errorf("step 15 at level %g, want %g", level[15], want)
	}
}

// Without the unit's file the Echo Dot 5th gen still chooses its volume EQ by its own row's levels,
// not by the step's share of the dial: step 15 is level 73, the bucket up to 80 rather than 50.
func TestTheDot5HasBuiltInLevels(t *testing.T) {
	level, ok := builtinLevel("cannoli")
	if !ok {
		t.Fatal("no built-in levels")
	}
	if level[0] != 0 || level[15] != 0.73 || level[VolumeSteps] != 1 {
		t.Errorf("steps 0, 15 and the top at levels %g, %g and %g", level[0], level[15], level[VolumeSteps])
	}
	for s := 1; s <= VolumeSteps; s++ {
		if level[s] <= level[s-1] {
			t.Errorf("step %d at level %g, not above step %d's %g", s, level[s], s-1, level[s-1])
		}
	}
	if _, ok := builtinLevel("dot"); ok {
		t.Error("the Dot's tuning has built-in levels")
	}
}

// Only the sets that play this way take it, and a file with another number of steps is
// passed over: they keep firstCurves.
func TestVendorVolumeOnlyWhereItBelongs(t *testing.T) {
	withVolumeFiles(t, testVolumeFile(t, VolumeSteps+1))
	if _, _, ok := vendorVolume("dot"); ok {
		t.Error("the Dot's tuning took the curves")
	}
	withVolumeFiles(t, testVolumeFile(t, 16))
	if _, _, ok := vendorVolume("radar"); ok {
		t.Error("a 16-step file was taken")
	}
}
