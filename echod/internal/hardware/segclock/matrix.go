package segclock

// The Echo Dot 5th gen with clock (cheesecake) has a 5x21 dot matrix in place of the Echo Dot 4th gen's
// seven-segment readout: 105 LEDs and the timer and alarm dots, each one color, on three 36-channel drivers
// (AWINIC AW21036 on the units seen most) that the kernel lists as the LEDs frame_0, frame_1 and frame_2.
// The same Face is drawn on it, so everything that shows something on the readout works on the matrix too.
//
// The wiring and the digit shapes are graetzu's, from techo5-cheesecake (MIT),
// https://github.com/graetzu/techo5-cheesecake, checked there on running units.

import (
	"encoding/hex"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// ledsDir is where the kernel lists LEDs; a variable for the tests.
var ledsDir = "/sys/class/leds"

const (
	matrixCols  = 21
	matrixRows  = 5
	matrixChips = 3

	// The LEDs run down each column in turn, left to right, then the two dots. Channel 0 of the first
	// driver is unconnected, so an LED is one channel on from its number.
	matrixTimerDot = matrixCols * matrixRows
	matrixAlarmDot = matrixTimerDot + 1

	// whiteBalanceAttr is the AW21036 driver's scale for all its LEDs, a value for each of three colors.
	whiteBalanceAttr = "whitebalance"

	// Below minFrame the white balance dims the matrix, as the module brightness does the four-digit
	// readout (drive), over dots held at matrixDim. At white balance 1, the least, that was picked by eye
	// for a dark bedroom on one unit (2026-12-30).
	matrixDim = 32
)

// matrixCells is the column each of the four characters starts at, and matrixColon the colon's.
var matrixCells = [Digits]int{0, 5, 12, 17}

const matrixColon = 10

// matrixFont is each character Check allows, four LEDs wide: a row to a byte, the left LED the highest bit.
var matrixFont = map[rune][matrixRows]uint8{
	'0': {0b0110, 0b1001, 0b1001, 0b1001, 0b0110},
	'1': {0b0010, 0b0110, 0b0010, 0b0010, 0b0111},
	'2': {0b1110, 0b0001, 0b0110, 0b1000, 0b1111},
	'3': {0b1110, 0b0001, 0b0110, 0b0001, 0b1110},
	'4': {0b1001, 0b1001, 0b1111, 0b0001, 0b0001},
	'5': {0b1111, 0b1000, 0b1110, 0b0001, 0b1110},
	'6': {0b0111, 0b1000, 0b1110, 0b1001, 0b0110},
	'7': {0b1111, 0b0001, 0b0010, 0b0100, 0b0100},
	'8': {0b0110, 0b1001, 0b0110, 0b1001, 0b0110},
	'9': {0b0110, 0b1001, 0b0111, 0b0001, 0b1110},
	'-': {0, 0, 0b0110, 0, 0},
	'°': {0b0110, 0b1001, 0b0110, 0, 0},
	' ': {},
}

// matrixFrames is a value per channel of each driver.
type matrixFrames [matrixChips][LEDs]byte

// matrixFace draws f with every lit LED at level, as Face.Frame does for the four-digit readout.
func matrixFace(f Face, level byte) matrixFrames {
	var out matrixFrames
	light := func(led int) {
		at := led + 1
		out[at/LEDs][at%LEDs] = level
	}
	if f.Message != "" {
		for col, bits := range messageAt(f.Message, f.Shift) {
			for row := range matrixRows {
				if bits&(1<<row) != 0 {
					light(col*matrixRows + row)
				}
			}
		}
		f.Text, f.Colon = "", false
	}
	text := []rune(f.Text)
	if len(text) > Digits {
		text = text[len(text)-Digits:]
	}
	for i, r := range text {
		col := matrixCells[Digits-len(text)+i]
		for row, bits := range digitShape(r, f.Style) {
			for x := range 4 {
				if bits&(1<<(3-x)) != 0 {
					light((col+x)*matrixRows + row)
				}
			}
		}
	}
	if f.Colon {
		light(matrixColon*matrixRows + 1)
		light(matrixColon*matrixRows + 3)
	}
	if f.Timer {
		light(matrixTimerDot)
	}
	if f.Alarm {
		light(matrixAlarmDot)
	}
	return out
}

// driveMatrix is drive for the matrix. The white balance is taken to scale the light evenly, where the
// readout's module brightness is on a logarithmic scale: each level is about the same ratio over the one
// below it, so that the steps look alike. The curve reaches minFrame's own light at minFrame.
func driveMatrix(level byte) (dots, whiteBalance byte) {
	if level >= minFrame {
		return level, 255
	}
	share := float64(max(level, 1)-1) / (minFrame - 1)
	return matrixDim, byte(math.Round(math.Pow(255*minFrame/matrixDim, share)))
}

// findMatrix is the dot matrix under dir, nil where the three frame LEDs are not all there.
func findMatrix(dir string) *Clock {
	var chips []string
	for i := range matrixChips {
		found, _ := filepath.Glob(filepath.Join(dir, "*:frame_"+strconv.Itoa(i)))
		if len(found) == 0 || !isFile(filepath.Join(found[0], frameAttr)) {
			return nil
		}
		chips = append(chips, found[0])
	}
	return &Clock{path: filepath.Join(chips[0], frameAttr), matrix: chips, whiteBalance: findWhiteBalance(chips)}
}

// findWhiteBalance is the white balance attribute of each driver, nil unless they all have one that reads
// as three values: the matrix is also made with other drivers.
func findWhiteBalance(chips []string) []string {
	var out []string
	for _, chip := range chips {
		path := filepath.Join(chip, "device", whiteBalanceAttr)
		b, err := os.ReadFile(path)
		if err != nil || len(strings.Fields(string(b))) != 3 {
			return nil
		}
		out = append(out, path)
	}
	return out
}

// writeWhiteBalance scales every dot. Each driver's own brightness is written again after it, as it was when
// the levels were picked, so as not to count on the driver applying a white balance by itself.
func (c *Clock) writeWhiteBalance(v byte) error {
	for i, path := range c.whiteBalance {
		if err := os.WriteFile(path, fmt.Appendf(nil, "%d %d %d\n", v, v, v), 0o644); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(c.matrix[i], brightnessAttr), []byte("255"), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// Matrix is whether the readout is the dot matrix, which takes a Face only.
func (c *Clock) Matrix() bool { return c.matrix != nil }

// showMatrixLocked writes the frames unless the readout already shows them. Each driver's own brightness
// is set to full before the first write: the level is carried by the frame, and by the white balance below
// minFrame.
func (c *Clock) showMatrixLocked(f matrixFrames) error {
	if c.lastMatrix != nil && *c.lastMatrix == f {
		return nil
	}
	first := c.lastMatrix == nil
	c.lastMatrix = nil
	for i, chip := range c.matrix {
		if first {
			if err := os.WriteFile(filepath.Join(chip, brightnessAttr), []byte("255"), 0o644); err != nil {
				return err
			}
		}
		if err := os.WriteFile(filepath.Join(chip, frameAttr), []byte(hex.EncodeToString(f[i][:])), 0o644); err != nil {
			return err
		}
	}
	c.lastMatrix = &f
	return nil
}
