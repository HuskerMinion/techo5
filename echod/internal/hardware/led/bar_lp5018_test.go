package led

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

// makeBar makes n multicolor modules named as the Echo Pop's LP5018 does (lp5018:ledmod_N, with the
// colon left out of the path as classRing does), each with the multi_index the kernel reads "red green
// blue" and a multi_intensity.
func makeBar(t *testing.T, chip string, n int) string {
	t.Helper()
	if chip != "" {
		chip += "-"
	}
	prefix := filepath.Join(t.TempDir(), chip+"ledmod_")
	for i := range n {
		dir := prefix + strconv.Itoa(i)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for name, v := range map[string]string{"multi_intensity": "0 0 0\n", "multi_index": "red green blue\n",
			"brightness": "0\n", "max_brightness": "255\n", "trigger": "none\n"} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(v), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	return prefix
}

// The Echo Pop's five LP5018 modules are a bar: taken, in index order, with each LED showing the
// brightest of the segments it covers (0-1, 2-3, 4-6, 7-8, 9-11) and an unchanged LED not written again.
func TestTheLP5018BarTakesTwelveSegmentsOnFiveLEDs(t *testing.T) {
	prefix := makeBar(t, "lp5018", 5)
	r, ok := newClassRing(prefix)
	if !ok {
		t.Fatal("the five-LED bar was not taken")
	}
	if !r.Present() || !r.Class() || r.Single() || len(r.classDirs) != 5 {
		t.Fatalf("not taken for five class devices: %d", len(r.classDirs))
	}

	frame := make([]byte, Channels)
	set := func(seg int, rgb ...byte) { copy(frame[3*seg:], rgb) }
	set(0, 10, 0, 0)
	set(1, 20, 5, 0) // LED 0: the brightest of each channel
	set(3, 0, 0, 30) // LED 1
	set(8, 1, 2, 3)  // LED 3
	set(11, 7, 8, 9) // LED 4
	if err := r.SetFrame(frame); err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"20 5 0", "0 0 30", "0 0 0", "1 2 3", "7 8 9"} {
		if got := readAttr(t, prefix+strconv.Itoa(i)+"/multi_intensity"); got != want {
			t.Errorf("ledmod_%d %q, want %q", i, got, want)
		}
		if got := readAttr(t, prefix+strconv.Itoa(i)+"/brightness"); got != "255" {
			t.Errorf("ledmod_%d brightness %q", i, got)
		}
	}

	// Only LED 2 changes: the others keep what was written.
	if err := os.WriteFile(prefix+"0/multi_intensity", []byte("marker"), 0o644); err != nil {
		t.Fatal(err)
	}
	set(5, 4, 4, 4)
	if err := r.SetFrame(frame); err != nil {
		t.Fatal(err)
	}
	if got := readAttr(t, prefix+"2/multi_intensity"); got != "4 4 4" {
		t.Errorf("ledmod_2 %q", got)
	}
	if got := readAttr(t, prefix+"0/multi_intensity"); got != "marker" {
		t.Errorf("an unchanged LED was written again: %q", got)
	}

	if err := r.SetBootAnimation(false); err != nil {
		t.Fatal(err)
	}
}

// Only the bar's own chip and count are taken: an LP5018 with some other number of modules, or five
// modules of another chip, are an incomplete ring, as before.
func TestOnlyTheLP5018BarOfFiveIsTaken(t *testing.T) {
	for _, c := range []struct {
		chip string
		n    int
	}{{"lp5018", 3}, {"lp5018", 4}, {"lp5018", 7}, {"lp5018", 8}, {"lp5018", 11}, {"is31fl3246", 5}, {"is31fl3246", 6}, {"lp5036", 5}} {
		if _, ok := newClassRing(makeBar(t, c.chip, c.n)); ok {
			t.Errorf("%s with %d modules was taken", c.chip, c.n)
		}
	}
	// A full twelve of an LP5018 is still a ring.
	r, ok := newClassRing(makeBar(t, "lp5018", Segments))
	if !ok || len(r.classDirs) != Segments {
		t.Error("twelve LP5018 modules are not the ring")
	}
}

// The bar is found by the same scan as the ring, whatever it is called.
func TestTheBarIsFoundByItsSuffix(t *testing.T) {
	prefix := makeBar(t, "lp5018", 5)
	if r, ok := findClassRing(filepath.Dir(prefix)); !ok || len(r.classDirs) != 5 {
		t.Error("the bar was not found")
	}
}

// An LP5018 lists six modules and the bar is the first five: the sixth is left alone.
func TestTheBarIgnoresTheLP5018SixthModule(t *testing.T) {
	prefix := makeBar(t, "lp5018", 6)
	r, ok := newClassRing(prefix)
	if !ok || len(r.classDirs) != 5 {
		t.Fatalf("six LP5018 modules: taken %v", ok)
	}
	frame := make([]byte, Channels)
	for i := range frame {
		frame[i] = 9
	}
	if err := r.SetFrame(frame); err != nil {
		t.Fatal(err)
	}
	if got := readAttr(t, prefix+"5/multi_intensity"); got != "0 0 0\n" {
		t.Errorf("the sixth module was written: %q", got)
	}
	if got := readAttr(t, prefix+"5/brightness"); got != "0\n" {
		t.Errorf("the sixth module was lit: %q", got)
	}
}

// The channel order comes from multi_index, here "green red blue": the frame's R, G, B are written in
// the order the chip lists them.
func TestTheBarFollowsMultiIndex(t *testing.T) {
	prefix := makeBar(t, "lp5018", 5)
	for i := range 5 {
		if err := os.WriteFile(prefix+strconv.Itoa(i)+"/multi_index", []byte("green red blue\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	r, ok := newClassRing(prefix)
	if !ok {
		t.Fatal("not taken")
	}
	frame := make([]byte, Channels)
	frame[0], frame[1], frame[2] = 10, 20, 30 // segment 0: R 10, G 20, B 30
	if err := r.SetFrame(frame); err != nil {
		t.Fatal(err)
	}
	if got := readAttr(t, prefix+"0/multi_intensity"); got != "20 10 30" {
		t.Errorf("ledmod_0 %q, want green first: 20 10 30", got)
	}
}

func TestPlainAW21018Bar(t *testing.T) {
	for _, tc := range []struct {
		chip string
		n    int
		want bool
	}{{"aw21018", 5, true}, {"aw21018", 4, false}, {"aw21018", 6, false}, {"lp5036", 5, false}, {"", 5, false}} {
		prefix := makeBar(t, "", tc.n)
		if tc.chip != "" {
			if err := os.Mkdir(prefix+"0/device", 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(prefix+"0/device/name", []byte(tc.chip+"\n"), 0644); err != nil {
				t.Fatal(err)
			}
		}
		r, ok := findClassRing(filepath.Dir(prefix))
		if ok != tc.want {
			t.Fatalf("parent %q, %d modules: got %t, want %t", tc.chip, tc.n, ok, tc.want)
		}
		if !ok {
			continue
		}
		if err := r.SetAll(Color{R: 12, G: 34, B: 56}); err != nil {
			t.Fatal(err)
		}
		if got := readAttr(t, prefix+"4/multi_intensity"); got != "12 34 56" {
			t.Errorf("last module got %q", got)
		}
	}
}
