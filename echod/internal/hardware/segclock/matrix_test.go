package segclock

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func fakeMatrix(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for i := range 3 {
		chip := filepath.Join(dir, "aw21036:frame_"+strconv.Itoa(i))
		if err := os.MkdirAll(chip, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"frame", "brightness"} {
			if err := os.WriteFile(filepath.Join(chip, name), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	return dir
}

func matrixLit(f matrixFrames) int {
	n := 0
	for _, chip := range f {
		for _, v := range chip {
			if v != 0 {
				n++
			}
		}
	}
	return n
}

func TestMatrixDotsAndColon(t *testing.T) {
	// The dots are LEDs 105 and 106: channels 34 and 35 of the third driver. The colon is column 10.
	f := matrixFace(Face{Timer: true, Alarm: true, Colon: true}, 9)
	if f[2][34] != 9 || f[2][35] != 9 || f[1][16] != 9 || f[1][18] != 9 || matrixLit(f) != 4 {
		t.Errorf("the dots and the colon light %v", f)
	}
	if f := matrixFace(Face{Text: "8888", Timer: true, Alarm: true, Colon: true}, 1); f[0][0] != 0 {
		t.Error("channel 0 of the first driver is unconnected and was lit")
	}
}

func TestMatrixTextIsRightAligned(t *testing.T) {
	// One digit goes in the last cell, columns 17 to 20: all of them in the third driver's channels.
	f := matrixFace(Face{Text: "1"}, 1)
	if matrixLit(matrixFrames{f[0], f[1]}) != 0 || matrixLit(f) == 0 {
		t.Errorf("a single digit lights %v", f)
	}
}

func TestFindAndShowTheMatrix(t *testing.T) {
	dir := fakeMatrix(t)
	c := findMatrix(dir)
	if c == nil || !c.Matrix() || c.MinLevel() != 1 {
		t.Fatal("the matrix was not found")
	}
	if err := c.ShowFace(Face{Text: "1234", Colon: true}, 0x60); err != nil {
		t.Fatal(err)
	}
	frame, err := os.ReadFile(filepath.Join(dir, "aw21036:frame_1", "frame"))
	if err != nil || len(frame) != 2*LEDs || !strings.Contains(string(frame), "60") {
		t.Errorf("frame %q, %v", frame, err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "aw21036:frame_2", "brightness")); string(b) != "255" {
		t.Errorf("the driver's brightness is %q", b)
	}
	if err := c.Off(); err != nil {
		t.Fatal(err)
	}
	if frame, _ := os.ReadFile(filepath.Join(dir, "aw21036:frame_1", "frame")); strings.Trim(string(frame), "0") != "" {
		t.Errorf("off leaves %q", frame)
	}
	if err := c.Show(Frame{}); err == nil {
		t.Error("the matrix took a four-digit frame")
	}
}

func TestNoMatrixWithoutAllThreeDrivers(t *testing.T) {
	dir := fakeMatrix(t)
	if err := os.RemoveAll(filepath.Join(dir, "aw21036:frame_2")); err != nil {
		t.Fatal(err)
	}
	if findMatrix(dir) != nil {
		t.Error("a matrix was found with two drivers")
	}
}

// dimmableMatrix is fakeMatrix with the AW21036's white balance beside each driver's LED, as sysfs has it.
func dimmableMatrix(t *testing.T) string {
	t.Helper()
	dir := fakeMatrix(t)
	for i := range 3 {
		device := filepath.Join(dir, "aw21036:frame_"+strconv.Itoa(i), "device")
		if err := os.Mkdir(device, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(device, "whitebalance"), []byte("255 255 255 \n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// matrixShows checks what every driver was last given: its white balance, and dots at one value.
func matrixShows(t *testing.T, dir, what string, f Face, dots byte, whiteBalance int) {
	t.Helper()
	want := matrixFace(f, dots)
	for i := range 3 {
		chip := filepath.Join(dir, "aw21036:frame_"+strconv.Itoa(i))
		if got, err := os.ReadFile(filepath.Join(chip, "frame")); err != nil || string(got) != hex.EncodeToString(want[i][:]) {
			t.Errorf("%s: driver %d has frame %q, %v", what, i, got, err)
		}
		v := strconv.Itoa(whiteBalance)
		if got, err := os.ReadFile(filepath.Join(chip, "device", "whitebalance")); err != nil ||
			string(got) != v+" "+v+" "+v+"\n" {
			t.Errorf("%s: driver %d has white balance %q, %v; want %s", what, i, got, err, v)
		}
		if got, _ := os.ReadFile(filepath.Join(chip, "brightness")); string(got) != "255" {
			t.Errorf("%s: driver %d has brightness %q", what, i, got)
		}
	}
}

// From minFrame up the matrix is as it is with the frame alone, and below it no level is dimmer than the
// one under it, or brighter than minFrame.
func TestDriveMatrix(t *testing.T) {
	for l := minFrame; l <= 255; l++ {
		if d, w := driveMatrix(byte(l)); int(d) != l || w != 255 {
			t.Errorf("level %d: dots %d, white balance %d", l, d, w)
		}
	}
	if d, w := driveMatrix(1); d != 32 || w != 1 {
		t.Errorf("the dimmest: dots %d, white balance %d; want 32 and 1", d, w)
	}
	below := byte(1)
	for l := byte(1); l < minFrame; l++ {
		d, w := driveMatrix(l)
		if d != matrixDim || w < below || int(d)*int(w) >= minFrame*255 {
			t.Errorf("level %d: dots %d, white balance %d, after %d", l, d, w, below)
		}
		below = w
	}
}

func TestMatrixUsesWhiteBalance(t *testing.T) {
	dir := dimmableMatrix(t)
	c := findMatrix(dir)
	if c == nil || !c.dims() || c.MinLevel() != 1 {
		t.Fatal("the white balance was not found")
	}
	face := Face{Text: "1234", Colon: true}
	for _, s := range []struct {
		level        byte
		dots         byte
		whiteBalance int
	}{{1, 32, 1}, {102, 102, 255}, {15, 32, 92}, {16, 16, 255}, {1, 32, 1}, {0, 0, 1}, {102, 102, 255}, {8, 32, 10}} {
		if err := c.ShowFace(face, s.level); err != nil {
			t.Fatal(err)
		}
		matrixShows(t, dir, "level "+strconv.Itoa(int(s.level)), face, s.dots, s.whiteBalance)
	}
	if err := c.Off(); err != nil {
		t.Fatal(err)
	}
	matrixShows(t, dir, "off", face, 0, 255)
}

// Without a white balance on every driver, or with one in another form, the frame alone dims the matrix.
func TestMatrixWithoutWhiteBalance(t *testing.T) {
	missing, other := dimmableMatrix(t), dimmableMatrix(t)
	if err := os.Remove(filepath.Join(missing, "aw21036:frame_1", "device", "whitebalance")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "aw21036:frame_1", "device", "whitebalance"), []byte("ff"), 0o644); err != nil {
		t.Fatal(err)
	}
	for what, dir := range map[string]string{"none": fakeMatrix(t), "one missing": missing, "another form": other} {
		c := findMatrix(dir)
		if c == nil || c.dims() {
			t.Fatalf("%s: found %v", what, c)
		}
		face := Face{Text: "1234"}
		if err := c.ShowFace(face, 1); err != nil {
			t.Fatal(err)
		}
		want := matrixFace(face, 1)
		if got, _ := os.ReadFile(filepath.Join(dir, "aw21036:frame_0", "frame")); string(got) != hex.EncodeToString(want[0][:]) {
			t.Errorf("%s: frame %q", what, got)
		}
		if got, err := os.ReadFile(filepath.Join(dir, "aw21036:frame_0", "device", "whitebalance")); err == nil && string(got) != "255 255 255 \n" {
			t.Errorf("%s: the white balance was written: %q", what, got)
		}
	}
}

// What goes down is written first, on the matrix too: with that write failing, the other is not made.
func TestMatrixCrossingDoesNotFlash(t *testing.T) {
	for _, c := range []struct {
		from, to     byte
		first, other string
	}{
		{15, 16, "frame", "device/whitebalance"},
		{102, 8, "frame", "device/whitebalance"},
		{16, 15, "device/whitebalance", "frame"},
		{1, 102, "device/whitebalance", "frame"},
		{0, 1, "device/whitebalance", "frame"},
	} {
		dir := dimmableMatrix(t)
		k := findMatrix(dir)
		face := Face{Text: "1234"}
		for _, l := range []byte{255, c.from} {
			if err := k.ShowFace(face, l); err != nil {
				t.Fatal(err)
			}
		}
		chip := filepath.Join(dir, "aw21036:frame_0")
		before, _ := os.ReadFile(filepath.Join(chip, c.other))
		at := filepath.Join(chip, c.first)
		if err := os.Remove(at); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(at, 0o755); err != nil {
			t.Fatal(err)
		}
		if k.ShowFace(face, c.to) == nil {
			t.Fatalf("%d to %d: a failed write was not reported", c.from, c.to)
		}
		if after, _ := os.ReadFile(filepath.Join(chip, c.other)); string(after) != string(before) {
			t.Errorf("%d to %d: %s was written before %s", c.from, c.to, c.other, c.first)
		}
	}
}
