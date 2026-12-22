//go:build !dot && !spot && !panel

package camera

import (
	"os"
	"path/filepath"
	"testing"
)

// The build host runs a mainline kernel and the layout takes it for a Show 5, so layout.CronosMainline
// reads true there: the package's own tests stay on the 4.9 nodes and athena's chain, as before the
// cronos chain existed, and the tests below ask for the cronos one by name.
func init() {
	sensor.v4l2 = false
	v4l2SpecFor = func() v4l2Spec { return athenaV4L2 }
}

// The 2nd gen Show 5 on its mainline kernel: the chain as the 6.18 desk unit names it (2026-12-13).
func TestFindChainCronos(t *testing.T) {
	dir := t.TempDir()
	was, wasSpec := v4l2Sysfs, v4l2SpecFor
	v4l2Sysfs, v4l2SpecFor = dir, func() v4l2Spec { return cronosV4L2 }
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
	if _, err := findChain(); err == nil {
		t.Error("no sensor: want an error")
	}
	node("v4l-subdev2", "ov02b10 0-003c")
	c, err := findChain()
	if err != nil {
		t.Fatal(err)
	}
	if c.sensor != "/dev/v4l-subdev2" || c.seninf != "/dev/v4l-subdev1" || c.camsv != "/dev/v4l-subdev0" || c.video != "/dev/video0" {
		t.Errorf("%+v", c)
	}
	// athena's names do not pass for cronos, nor cronos's for athena.
	v4l2SpecFor = func() v4l2Spec { return athenaV4L2 }
	if _, err := findChain(); err == nil {
		t.Error("athena spec found a chain on cronos names")
	}
}

// The Show 5's 1/64 gain steps on the OV02B10's 16-per-1x register, inside its 0x10..0xf8 range.
func TestCronosV4L2Gain(t *testing.T) {
	for in, want := range map[int]int32{0: 0x10, 64: 0x10, 128: 0x20, 256: 0x40, 992: 0xf8, 5000: 0xf8} {
		if got := cronosV4L2.gain(in); got != want {
			t.Errorf("gain %d -> %#x, want %#x", in, got, want)
		}
	}
	if athenaV4L2.gain(64) != 128 {
		t.Error("athena 1x is 128")
	}
	if cronosV4L2.mbus != mbusSRGGB10 || cronosV4L2.pix != pixSRGGB10P || !cronosV4L2.vblank {
		t.Errorf("cronos spec %+v", cronosV4L2)
	}
}

// The frame grows before a longer shutter and shrinks only after a shorter one, never below the
// sensor's default frame (VTS 1236 = 1200 + 36).
func TestCronosNextVblank(t *testing.T) {
	useSensor(t, pickSensor(false))
	{
		for _, tc := range []struct {
			cur     int32
			shutter int
			grow    bool
			want    int32
			wantSet bool
		}{
			{0, 100, true, 36, true},   // first write: the default frame
			{36, 100, true, 36, false}, // unchanged
			{36, 16000, true, 16008 - 1200, true},
			{16008 - 1200, 500, true, 16008 - 1200, false}, // before a shorter shutter: keep the long frame
			{16008 - 1200, 500, false, 36, true},           // after it: back to the default
			{36, 1229, true, 36, false},                    // 1229 + 7 = 1236 still fits the default
			{36, 1230, true, 38, true},                     // 1237 rounds up to 1238
		} {
			got, set := nextVblank(tc.cur, tc.shutter, cronosV4L2.margin, cronosV4L2.extra, tc.grow)
			if got != tc.want || set != tc.wantSet {
				t.Errorf("cur %d shutter %d grow %v: got %d %v, want %d %v", tc.cur, tc.shutter, tc.grow, got, set, tc.want, tc.wantSet)
			}
		}
	}
}
