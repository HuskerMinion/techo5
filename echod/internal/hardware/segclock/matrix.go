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
	"os"
	"path/filepath"
	"strconv"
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
		for row, bits := range matrixFont[r] {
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
	return &Clock{path: filepath.Join(chips[0], frameAttr), matrix: chips}
}

// Matrix is whether the readout is the dot matrix, which takes a Face only.
func (c *Clock) Matrix() bool { return c.matrix != nil }

// showMatrixLocked writes the frames unless the readout already shows them. Each driver's own brightness
// is set to full before the first write: the level is carried by the frame.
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
