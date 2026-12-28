package segclock

import (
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
