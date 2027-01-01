//go:build !dot && !spot && !panel

package camera

import (
	"os"
	"path/filepath"
	"testing"
)

// The 1st gen Show 5 on its mainline kernel: the OV9734's chain by name. No unit has run it yet.
func TestFindChainCheckers(t *testing.T) {
	dir := t.TempDir()
	was, wasSpec := v4l2Sysfs, v4l2SpecFor
	v4l2Sysfs, v4l2SpecFor = dir, func() v4l2Spec { return checkersV4L2 }
	t.Cleanup(func() { v4l2Sysfs, v4l2SpecFor = was, wasSpec })
	node := func(n, name string) {
		if err := os.MkdirAll(filepath.Join(dir, n), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, n, "name"), []byte(name+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	node("v4l-subdev0", "15004000.cam")
	node("v4l-subdev1", "15008000.seninf")
	node("video0", "15004000.cam video stream")
	node("v4l-subdev2", "ov02b10 0-003c")
	if _, err := findChain(); err == nil {
		t.Error("cronos's sensor passed for checkers's")
	}
	node("v4l-subdev3", "ov9734 0-0036")
	c, err := findChain()
	if err != nil {
		t.Fatal(err)
	}
	if c.sensor != "/dev/v4l-subdev3" || c.video != "/dev/video0" {
		t.Errorf("%+v", c)
	}
}

// BGGR packed 10-bit, the OV9734's 16-per-1x gain inside 0x10..0xf8, and a frame of 802 lines that
// stretches to hold the shutter plus 4.
func TestCheckersV4L2(t *testing.T) {
	if checkersV4L2.mbus != mbusSBGGR10 || checkersV4L2.pix != pixSBGGR10P || !checkersV4L2.vblank {
		t.Errorf("spec %+v", checkersV4L2)
	}
	for in, want := range map[int]int32{0: 0x10, 64: 0x10, 128: 0x20, 992: 0xf8, 5000: 0xf8} {
		if got := checkersV4L2.gain(in); got != want {
			t.Errorf("gain %d -> %#x, want %#x", in, got, want)
		}
	}
	useSensor(t, pickSensor(true))
	for _, tc := range []struct {
		cur     int32
		shutter int
		grow    bool
		want    int32
		wantSet bool
	}{
		{0, 100, true, 802 - 720, true},
		{802 - 720, 798, true, 802 - 720, false},
		{802 - 720, 4000, true, 4004 - 720, true},
		{4004 - 720, 100, true, 4004 - 720, false},
		{4004 - 720, 100, false, 802 - 720, true},
	} {
		got, set := nextVblank(tc.cur, tc.shutter, checkersV4L2.margin, checkersV4L2.extra, tc.grow)
		if got != tc.want || set != tc.wantSet {
			t.Errorf("cur %d shutter %d grow %v: got %d %v, want %d %v", tc.cur, tc.shutter, tc.grow, got, set, tc.want, tc.wantSet)
		}
	}
	// The sensor on 4.9 (and the Show 8, which shares it) stays off V4L2; the test host is neither.
	if pickSensor(true).v4l2 {
		t.Error("the OV9734 reads as V4L2 off a 6.18 1st gen Show 5")
	}
}
