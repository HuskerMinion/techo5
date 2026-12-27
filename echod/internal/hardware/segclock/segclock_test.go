package segclock

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// lit is the LED ids a frame lights.
func lit(f Frame) []int {
	var ids []int
	for id, v := range f {
		if v != 0 {
			ids = append(ids, id)
		}
	}
	return ids
}

// The frame goes as the driver takes it: 36 values as 72 uppercase hex digits, then a newline.
func TestTheFrameIsUppercaseHexAndANewline(t *testing.T) {
	var f Frame
	f[0], f[16], f[35] = 0xab, 0x60, 0x0f
	s := f.String()
	if !regexp.MustCompile(`^[0-9A-F]{72}\n$`).MatchString(s) {
		t.Fatalf("frame %q is not 72 uppercase hex digits and a newline", s)
	}
	if s[:2] != "AB" || s[32:34] != "60" || s[70:72] != "0F" {
		t.Errorf("frame %q has its values in the wrong places", s)
	}
}

// 12:34 lights what a unit showed as 12:34.
func TestTwelveThirtyFour(t *testing.T) {
	got := lit(Face{Text: "1234", Colon: true}.Frame(0x60))
	want := []int{3, 4, 9, 10, 12, 13, 15, 16, 17, 18, 19, 20, 21, 24, 26, 27, 30, 31}
	if !slices.Equal(got, want) {
		t.Errorf("12:34 lights %v, want %v", got, want)
	}
}

// Each digit's segments are seven ids in a to g order, from 2, 9, 18 and 25; the colon is 16 and 17; the
// timer's dot 32 and the alarm's 33; 0, 1, 34 and 35 are never lit.
func TestTheLEDIds(t *testing.T) {
	eights := lit(Face{Text: "8888"}.Frame(1))
	var want []int
	for _, base := range []int{2, 9, 18, 25} {
		for s := range 7 {
			want = append(want, base+s)
		}
	}
	if !slices.Equal(eights, want) {
		t.Errorf("8888 lights %v, want %v", eights, want)
	}
	if got := lit(Face{Text: "    ", Colon: true}.Frame(1)); !slices.Equal(got, []int{16, 17}) {
		t.Errorf("the colon lights %v", got)
	}
	if got := lit(Face{Timer: true}.Frame(1)); !slices.Equal(got, []int{32}) {
		t.Errorf("the timer dot lights %v", got)
	}
	if got := lit(Face{Alarm: true}.Frame(1)); !slices.Equal(got, []int{33}) {
		t.Errorf("the alarm dot lights %v", got)
	}
	all := Face{Text: "8888", Colon: true, Timer: true, Alarm: true}.Frame(0xff)
	for _, id := range []int{0, 1, 34, 35} {
		if all[id] != 0 {
			t.Errorf("id %d is lit", id)
		}
	}
}

// The font is the standard seven-segment one: segment a is a digit's first id and g its last.
func TestTheFont(t *testing.T) {
	for r, want := range map[rune][]int{
		'0': {0, 1, 2, 3, 4, 5}, '1': {1, 2}, '2': {0, 1, 3, 4, 6}, '3': {0, 1, 2, 3, 6}, '4': {1, 2, 5, 6},
		'5': {0, 2, 3, 5, 6}, '6': {0, 2, 3, 4, 5, 6}, '7': {0, 1, 2}, '8': {0, 1, 2, 3, 4, 5, 6},
		'9': {0, 1, 2, 3, 5, 6}, '-': {6}, '°': {0, 1, 5, 6}, ' ': nil,
	} {
		var got []int
		for _, id := range lit(Face{Text: string(r)}.Frame(1)) {
			got = append(got, id-25) // one character is the rightmost digit
		}
		if !slices.Equal(got, want) {
			t.Errorf("%q lights segments %v, want %v", r, got, want)
		}
	}
}

// Fewer than four characters go to the right; every lit LED is at the level asked for.
func TestShortTextIsRightAlignedAtTheLevel(t *testing.T) {
	f := Face{Text: "1"}.Frame(0x2a)
	if got := lit(f); !slices.Equal(got, []int{26, 27}) {
		t.Errorf("1 lights %v, want the rightmost digit's b and c", got)
	}
	if f[26] != 0x2a || f[27] != 0x2a {
		t.Errorf("lit at %#x and %#x, want 0x2a", f[26], f[27])
	}
}

func TestCheck(t *testing.T) {
	for _, ok := range []string{"1234", " 9-5", "", "--"} {
		if err := Check(ok); err != nil {
			t.Errorf("Check(%q): %v", ok, err)
		}
	}
	for _, bad := range []string{"12345", "12a4", "12:3"} {
		if Check(bad) == nil {
			t.Errorf("Check(%q) passed", bad)
		}
	}
}

// A frame the readout already shows is not written again; a changed one is, and so is any frame after a
// failed write.
func TestShowSkipsIdenticalFrames(t *testing.T) {
	path := filepath.Join(t.TempDir(), "frame")
	c := New(path)
	one := Face{Text: "1234", Colon: true}.Frame(0x60)

	if err := c.Show(one); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != one.String() {
		t.Fatalf("wrote %q, %v; want %q", b, err, one.String())
	}
	// Removing the file makes a second write seen: a write would make it again.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := c.Show(one); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("an identical frame was written again")
	}

	two := Face{Text: "1235", Colon: true}.Frame(0x60)
	if err := c.Show(two); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != two.String() {
		t.Fatalf("a changed frame was not written: %q", b)
	}

	// A write that fails leaves nothing believed shown: the same frame is written again once it can be.
	dir := filepath.Join(t.TempDir(), "device")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	flaky := New(filepath.Join(dir, "frame"))
	if err := flaky.Show(one); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if flaky.Show(two) == nil {
		t.Fatal("a write to a missing directory did not fail")
	}
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := flaky.Show(one); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(flaky.Path()); err != nil || string(b) != one.String() {
		t.Fatalf("the frame shown before a failed write was skipped after it: %q, %v", b, err)
	}
}

// A readout with no brightness attribute is dimmed by the frame, and not as low.
func TestShowFaceWithoutModuleBrightness(t *testing.T) {
	c := New(filepath.Join(t.TempDir(), "frame"))
	face := Face{Text: "1234", Colon: true}
	if err := c.ShowFace(face, 40); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(c.Path()); err != nil || string(got) != face.Frame(40).String() {
		t.Fatalf("frame = %q, %v", got, err)
	}
	if c.MinLevel() != 16 {
		t.Errorf("least level %d, want 16", c.MinLevel())
	}
}

// Every level is brighter than the one below it: from minFrame up as the frame alone has it, under full
// module brightness, and below it by the module brightness, down to the dimmest.
func TestDrive(t *testing.T) {
	for _, c := range []struct{ level, segments, module byte }{
		{255, 255, 255}, {102, 102, 255}, {16, 16, 255}, {15, 111, 168}, {8, 111, 87}, {1, 111, 7},
	} {
		if s, m := drive(c.level); s != c.segments || m != c.module {
			t.Errorf("level %d: segments %d, module %d; want %d and %d", c.level, s, m, c.segments, c.module)
		}
	}
	for l := byte(2); l < minFrame; l++ {
		_, below := drive(l - 1)
		if _, m := drive(l); m <= below || m >= dimModule {
			t.Errorf("level %d: module %d, after %d", l, m, below)
		}
	}
}

func TestShowFaceUsesModuleBrightness(t *testing.T) {
	dir := t.TempDir()
	brightness := filepath.Join(dir, "brightness")
	if err := os.WriteFile(brightness, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	c := New(filepath.Join(dir, "frame"))
	face := Face{Text: "1234", Colon: true}
	check := func(what string, frame Frame, module string) {
		t.Helper()
		if got, err := os.ReadFile(c.Path()); err != nil || string(got) != frame.String() {
			t.Errorf("%s: frame %q, %v", what, got, err)
		}
		if got, err := os.ReadFile(brightness); err != nil || string(got) != strings.Repeat(module, 12)+"\n" {
			t.Errorf("%s: brightness %q, %v", what, got, err)
		}
	}
	show := func(level byte) {
		t.Helper()
		if err := c.ShowFace(face, level); err != nil {
			t.Fatal(err)
		}
	}
	if c.MinLevel() != 1 {
		t.Errorf("least level %d, want 1", c.MinLevel())
	}
	show(1)
	check("the dimmest", face.Frame(111), "07")
	show(102)
	check("the default", face.Frame(102), "FF")
	show(0)
	check("dark", Frame{}, "FF")
	show(8)
	check("dim", face.Frame(111), "57")

	// Dimming further leaves the frame alone.
	if err := os.Remove(c.Path()); err != nil {
		t.Fatal(err)
	}
	show(7)
	if _, err := os.Stat(c.Path()); !os.IsNotExist(err) {
		t.Error("an unchanged frame was written again")
	}

	if err := c.Off(); err != nil {
		t.Fatal(err)
	}
	check("off", Frame{}, "FF")
}

// Crossing minFrame, what goes down is written first, so the brighter segments are never lit under the
// brighter module: with the first write failing, the other is not made.
func TestCrossingDoesNotFlash(t *testing.T) {
	for _, c := range []struct {
		from, to byte
		first    string // the attribute written first
	}{{15, 16, "frame"}, {16, 15, "brightness"}, {1, 102, "frame"}} {
		dir := t.TempDir()
		for _, f := range []string{"frame", "brightness"} {
			if err := os.WriteFile(filepath.Join(dir, f), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		k := New(filepath.Join(dir, "frame"))
		face := Face{Text: "1234"}
		if err := k.ShowFace(face, c.from); err != nil {
			t.Fatal(err)
		}
		// A directory in the first one's place fails its write, and the other must not have been made.
		other := map[string]string{"frame": "brightness", "brightness": "frame"}[c.first]
		before, _ := os.ReadFile(filepath.Join(dir, other))
		at := filepath.Join(dir, c.first)
		if err := os.Remove(at); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(at, 0o755); err != nil {
			t.Fatal(err)
		}
		if k.ShowFace(face, c.to) == nil {
			t.Fatalf("%d to %d: a failed write was not reported", c.from, c.to)
		}
		if after, _ := os.ReadFile(filepath.Join(dir, other)); string(after) != string(before) {
			t.Errorf("%d to %d: %s was written before %s", c.from, c.to, other, c.first)
		}
	}
}

// Lit again dim after being dark, the module brightness is written before the segments, whatever they had
// before: the other way round they would show for a moment under full brightness.
func TestLitDimFromDarkDoesNotFlash(t *testing.T) {
	face := Face{Text: "1234"}
	for what, darken := range map[string]func(*Clock) error{
		"level 0":       func(c *Clock) error { return c.ShowFace(face, 0) },
		"Off":           func(c *Clock) error { return c.Off() },
		"an empty face": func(c *Clock) error { return c.ShowFace(Face{}, 255) },
	} {
		dir := t.TempDir()
		brightness := filepath.Join(dir, "brightness")
		if err := os.WriteFile(brightness, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		c := New(filepath.Join(dir, "frame"))
		if err := c.ShowFace(face, 255); err != nil {
			t.Fatal(err)
		}
		if err := darken(c); err != nil {
			t.Fatal(err)
		}
		// A directory in the brightness's place fails its write: the frame must still be dark.
		if err := os.Remove(brightness); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(brightness, 0o755); err != nil {
			t.Fatal(err)
		}
		if c.ShowFace(face, 5) == nil {
			t.Fatalf("%s: a failed write was not reported", what)
		}
		if got, _ := os.ReadFile(c.Path()); string(got) != (Frame{}).String() {
			t.Errorf("after %s the segments were lit before the brightness was down: %q", what, got)
		}
	}
}

// device makes an I2C device directory as sysfs lists it, with the files given and, if driver is not
// empty, a driver link.
func device(t *testing.T, root, name string, files map[string]string, driver string) string {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for f, v := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, f)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, f), []byte(v), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if driver != "" {
		target := filepath.Join("..", "..", "drivers", driver)
		if err := os.Symlink(target, filepath.Join(dir, "driver")); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// The lp5036 frame driver's device is the clock, found by its name or its driver.
func TestFindTheLP5036Frame(t *testing.T) {
	devices := t.TempDir()
	device(t, devices, "0-0031", map[string]string{"name": "lp50xx\n"}, "lp50xx") // the ring
	dir := device(t, devices, "0-0030", map[string]string{"name": "lp5036-frame\n", "frame": ""}, "lp5036")
	c := find(devices)
	if c == nil {
		t.Fatal("the clock was not found")
	}
	if c.Path() != filepath.Join(dir, "frame") {
		t.Errorf("writes %s, want %s", c.Path(), filepath.Join(dir, "frame"))
	}

	byDriver := t.TempDir()
	device(t, byDriver, "0-0030", map[string]string{"name": "something-else\n", "frame": ""}, "lp5036")
	if find(byDriver) == nil {
		t.Error("a frame device bound to lp5036 was not found")
	}
}

// What else may be at 0-0030 is not the clock: the Echo Input's LP5562, and anything with neither the
// name nor the driver, frame attribute or not.
func TestNotTheClock(t *testing.T) {
	for what, files := range map[string]map[string]string{
		"the Echo Input's LP5562": {
			"name": "lp5562\n", "leds/R/brightness": "0\n", "leds/G/brightness": "0\n", "leds/B/brightness": "0\n",
		},
		"an unrelated frame":     {"name": "some-panel\n", "frame": ""},
		"the name with no frame": {"name": "lp5036-frame\n"},
	} {
		devices := t.TempDir()
		driver := ""
		if what == "the Echo Input's LP5562" {
			driver = "lp5562"
		}
		device(t, devices, "0-0030", files, driver)
		if c := find(devices); c != nil {
			t.Errorf("%s: found %s; want nothing", what, c.Path())
		}
	}
	if c := find(filepath.Join(t.TempDir(), "none")); c != nil {
		t.Errorf("no sysfs at all: found %s", c.Path())
	}
}
