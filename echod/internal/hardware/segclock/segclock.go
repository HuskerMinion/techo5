// Package segclock drives the four-digit LED clock of the Echo Dot 4th gen with clock: the same board as
// the Echo Dot 4th gen's, with a seven-segment readout added. Every segment, the colon and the two dots at
// the right-hand end are LEDs of one 36-LED frame, which the unit's stock kernel takes whole through the
// frame attribute of its lp5036 frame driver's I2C device. The LED ids and the frame's format below are
// as measured on one unit. A clock on any other chip is not found, and stays dark.
//
// The Echo Dot 5th gen with clock's dot matrix is driven here too, and shows the same Face (matrix.go).
package segclock

import (
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const (
	// DevicesDir is where the kernel lists I2C devices; the lp5036 frame driver's is 0-0030, measured on
	// one unit.
	DevicesDir = "/sys/bus/i2c/devices"

	// frameName is the lp5036 frame driver's device name, and frameDriver the driver it is bound to.
	frameName   = "lp5036-frame"
	frameDriver = "lp5036"

	// frameAttr is the attribute the frame is written to, in the device's directory.
	frameAttr = "frame"

	// brightnessAttr is the attribute beside it with a brightness for each group of three LEDs (a module).
	brightnessAttr = "brightness"

	// minFrame is the least frame value that is sure to be seen, on a readout dimmed by the frame alone:
	// the driver scales what it is given.
	minFrame = 0x10

	// Below minFrame the module brightness dims instead, over segments held at dimSegments. The driver
	// leaves the chip on its logarithmic scale, so even steps of it look even. minModule is about as dim
	// as Fire OS has the clock at night. dimModule is where segments at dimSegments look as bright as
	// ones at minFrame under full brightness: matched by eye on one unit (2026-12-23).
	dimSegments = 111
	minModule   = 7
	dimModule   = 180
)

// LEDs is how many values a frame holds: one per LED id, most of them lit by nothing.
const LEDs = 36

// Digits is how many characters the readout has.
const Digits = 4

// The LED ids, which are the frame's indices, as walked on one unit (2026-12-21), one id at a time. Each
// digit is seven ids in segment order a to g: a the top, b the top right, c the bottom right, d the
// bottom, e the bottom left, f the top left, g the middle. Ids 0 and 1 light nothing, nor do 34 and 35.
var digitIDs = [Digits]int{2, 9, 18, 25}

// colonIDs are the colon's two dots.
var colonIDs = [2]int{16, 17}

const (
	// TimerDot is the upper dot at the right-hand end of the readout, which this package lights for a
	// running timer.
	TimerDot = 32

	// AlarmDot is the lower one, lit for an alarm that is set.
	AlarmDot = 33
)

// A digit's segments, as bits.
const (
	segA uint8 = 1 << iota
	segB
	segC
	segD
	segE
	segF
	segG
)

// font is each character the readout can show: the standard seven-segment digits, a dark digit, '-',
// and '°', the upper four segments as a ring, for a temperature.
var font = map[rune]uint8{
	'0': segA | segB | segC | segD | segE | segF,
	'1': segB | segC,
	'2': segA | segB | segD | segE | segG,
	'3': segA | segB | segC | segD | segG,
	'4': segB | segC | segF | segG,
	'5': segA | segC | segD | segF | segG,
	'6': segA | segC | segD | segE | segF | segG,
	'7': segA | segB | segC,
	'8': segA | segB | segC | segD | segE | segF | segG,
	'9': segA | segB | segC | segD | segF | segG,
	'-': segG,
	'°': segA | segB | segF | segG,
	' ': 0,
}

// Frame is a value per LED id, 0 dark to 255 at the driver's full scale.
type Frame [LEDs]byte

// String is the frame as the driver takes it: each value as two uppercase hex digits, 72 in all, then a
// newline. Reading the attribute back gives lowercase hex, each value scaled by the driver's calibration,
// so it is never compared with what was written.
func (f Frame) String() string {
	return strings.ToUpper(hex.EncodeToString(f[:])) + "\n"
}

// Face is what the readout shows: a character in each digit, the colon, and the two dots.
type Face struct {
	// Style is how the digits look on the dot matrix, one of Styles. Empty is the default.
	Style string

	// Text is the characters left to right: digits, '-', '°' and ' ', which is a dark digit. Fewer than four
	// are put to the right, with dark digits before them.
	Text  string
	Colon bool

	// Timer and Alarm are the two dots.
	Timer, Alarm bool

	// Iris-only fields, ignored on the LP5036 readout. Temperature and Humidity are two-character
	// strings of digits; Weekday is 0–6 (Sunday–Saturday), -1 for none; WeatherIcon indexes into
	// the IS31FL3279 weather column's rows, -1 for none; PM is 0 for AM, 1 for PM, -1 for off
	// (24-hour mode); Thunder lights the thunderstorm icon (0x1a); Rain lights
	// the rain icon (0x0a); Celsius selects °C vs °F; Negative and Hundred are the minus sign and the 1
	// before the temperature.
	Temperature  string
	Humidity     string
	Weekday      int
	WeatherIcon  int
	WeatherIcon2 int // second weather icon row, -1 for none
	PM           int
	Thunder      bool
	Rain         bool
	Celsius      bool
	Negative     bool
	Hundred      bool
	// Message is words shown in place of Text and the colon, and Shift how far a long one has scrolled.
	// Only the dot matrix shows them (message.go).
	Message string
	Shift   int
}

// Frame is the face with every lit LED at level. A character the readout has no shape for is left dark:
// Check says which those are.
func (f Face) Frame(level byte) Frame {
	var out Frame
	text := []rune(f.Text)
	if len(text) > Digits {
		text = text[len(text)-Digits:]
	}
	for i, r := range text {
		at := digitIDs[Digits-len(text)+i]
		segs := font[r]
		for s := range 7 {
			if segs&(1<<s) != 0 {
				out[at+s] = level
			}
		}
	}
	if f.Colon {
		for _, id := range colonIDs {
			out[id] = level
		}
	}
	if f.Timer {
		out[TimerDot] = level
	}
	if f.Alarm {
		out[AlarmDot] = level
	}
	return out
}

// Check reports whether the readout can show text: four characters at most, each a digit, '-', '°' or
// ' '.
func Check(text string) error {
	if n := len([]rune(text)); n > Digits {
		return fmt.Errorf("segclock: %q is %d characters; the clock has %d", text, n, Digits)
	}
	for _, r := range text {
		if _, ok := font[r]; !ok {
			return fmt.Errorf("segclock: the clock cannot show %q", r)
		}
	}
	return nil
}

// altBackend is an alternative display backend (e.g. IS31FL3279 on the Iris).
type altBackend interface {
	showFace(Face, byte) error
	show(Frame) error
	off() error
}

// Clock is the readout: the frame and, when available, the module brightness attribute.
type Clock struct {
	path           string
	brightnessPath string

	// alt is a non-sysfs backend, non-nil on devices like the Iris (IS31FL3279). When set, Show
	// and ShowFace go through it instead of the sysfs frame path.
	alt altBackend

	mu sync.Mutex
	// last is what was written, so a frame identical to it is skipped: the readout holds a frame with
	// nothing driving it, and a clock redrawn every second would otherwise be an I2C write every second.
	// Nil until the first write, since what is on the readout before that is not ours to assume.
	last *Frame
	// lastBrightness is the module brightness written (the matrix's white balance), nil until the first and
	// after a failed write, and lastSegments the value the lit segments were last given with it.
	lastBrightness *byte
	lastSegments   byte

	// matrix is the dot matrix's three driver directories (matrix.go), nil on the four-digit readout, and
	// lastMatrix what was last written to them. whiteBalance is each driver's white balance attribute, which
	// dims the matrix as the module brightness does the readout; nil where the drivers have none.
	matrix       []string
	lastMatrix   *matrixFrames
	whiteBalance []string
}

// New is the readout written through the frame attribute at path: for the tests, and the tools'
// --path.
func New(path string) *Clock {
	c := &Clock{path: path}
	brightness := filepath.Join(filepath.Dir(path), brightnessAttr)
	if isFile(brightness) {
		c.brightnessPath = brightness
	}
	return c
}

// Path is the frame attribute it writes.
func (c *Clock) Path() string { return c.path }

// Show writes f, unless it is what the readout already shows.
func (c *Clock) Show(f Frame) error {
	if c.alt != nil {
		return c.alt.show(f)
	}
	if c.matrix != nil {
		return errors.New("segclock: the dot matrix takes a face, not a frame of the four-digit readout")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.showLocked(f)
}

// MinLevel is the least level ShowFace lights the readout at that is sure to be seen in a dark room.
func (c *Clock) MinLevel() int {
	if c.matrix != nil {
		return 1
	}
	if c.brightnessPath == "" {
		return minFrame
	}
	return 1
}

// drive is what a level from 1 to 255 is written as: the lit segments' value and the module brightness.
func drive(level byte) (segments, module byte) {
	if level >= minFrame {
		return level, 255
	}
	// Level 1 is minModule, and the step from 15 to minFrame is one like the others.
	return dimSegments, byte(minModule + (int(level)-1)*(dimModule-minModule)/(minFrame-1))
}

// ShowFace shows f with its lit LEDs at level: 0 dark, 1 very dim, 255 the driver's full scale. A readout
// with no module brightness, or a matrix with no white balance, is dimmed by the frame alone.
func (c *Clock) ShowFace(f Face, level byte) error {
	if c.alt != nil {
		return c.alt.showFace(f, level)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.dims() || level == 0 {
		return c.showFaceLocked(f, level)
	}
	segments, module := drive(level)
	if c.matrix != nil {
		segments, module = driveMatrix(level)
	}
	// The two are written one after the other. Whichever goes down is first, so that crossing minFrame
	// does not flash. On a dark readout it is the module brightness, whatever the segments last had.
	down := !c.darkLocked() && segments < c.lastSegments
	if down {
		if err := c.showFaceLocked(f, segments); err != nil {
			return err
		}
	}
	if err := c.setBrightnessLocked(module); err != nil {
		return err
	}
	c.lastSegments = segments
	if down {
		return nil
	}
	return c.showFaceLocked(f, segments)
}

// dims is whether there is a second control below minFrame: the readout's module brightness, or the
// matrix's white balance.
func (c *Clock) dims() bool { return c.brightnessPath != "" || c.whiteBalance != nil }

// darkLocked is whether what was last written lights nothing.
func (c *Clock) darkLocked() bool {
	if c.matrix != nil {
		return c.lastMatrix != nil && *c.lastMatrix == matrixFrames{}
	}
	return c.last != nil && *c.last == Frame{}
}

// showFaceLocked writes f with its lit LEDs at value, by the frame alone.
func (c *Clock) showFaceLocked(f Face, value byte) error {
	if c.matrix != nil {
		return c.showMatrixLocked(matrixFace(f, value))
	}
	return c.showLocked(f.Frame(value))
}

func (c *Clock) setBrightnessLocked(level byte) error {
	if c.lastBrightness == nil || *c.lastBrightness != level {
		if err := c.writeBrightness(level); err != nil {
			c.lastBrightness = nil
			return err
		}
		c.lastBrightness = &level
	}
	return nil
}

func (c *Clock) writeBrightness(level byte) error {
	if c.matrix != nil {
		return c.writeWhiteBalance(level)
	}
	value := fmt.Sprintf("%02X", level)
	return os.WriteFile(c.brightnessPath, []byte(strings.Repeat(value, LEDs/3)+"\n"), 0o644)
}

func (c *Clock) showLocked(f Frame) error {
	if c.last != nil && *c.last == f {
		return nil
	}
	if err := os.WriteFile(c.path, []byte(f.String()), 0o644); err != nil {
		// What the readout shows now is not known: let the next frame be written whatever it is.
		c.last = nil
		return err
	}
	c.last = &f
	return nil
}

// Off darkens the whole readout and restores full module brightness if this clock controlled it.
// The next daemon, including one that uses only frame values, can start with the driver's full scale.
func (c *Clock) Off() error {
	if c.alt != nil {
		return c.alt.off()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.showFaceLocked(Face{}, 0); err != nil {
		return err
	}
	if c.lastBrightness != nil {
		return c.setBrightnessLocked(255)
	}
	return nil
}

// Find is the readout this device has, nil on a device with none this package drives.
func Find() *Clock {
	if c := findIris(); c != nil {
		return c
	}
	// The matrix first: its drivers may be LP5036s too, which the search by I2C device would take for the
	// four-digit readout.
	if c := findMatrix(ledsDir); c != nil {
		return c
	}
	return find(DevicesDir)
}

func find(devices string) *Clock {
	dirs, _ := filepath.Glob(filepath.Join(devices, "[0-9]*-*"))
	for _, dir := range dirs {
		if isFrameDevice(dir) {
			return New(filepath.Join(dir, frameAttr))
		}
	}
	return nil
}

// isFrameDevice is whether the I2C device at dir is the lp5036 frame driver's: a frame attribute, and a
// device that says whose it is, by its name or by the driver bound to it. The address alone says
// nothing: the Echo Input's LP5562 is at 0-0030 too (hardware/led's SinglePath), and has no frame.
func isFrameDevice(dir string) bool {
	if !isFile(filepath.Join(dir, frameAttr)) {
		return false
	}
	name, err := os.ReadFile(filepath.Join(dir, "name"))
	if err == nil && strings.TrimSpace(string(name)) == frameName {
		return true
	}
	target, err := os.Readlink(filepath.Join(dir, "driver"))
	return err == nil && filepath.Base(target) == frameDriver
}

func isFile(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Mode().IsRegular()
}

// ErrNone is the tools' answer on a device with no clock this package drives.
var ErrNone = errors.New("segclock: no lp5036 frame clock found")
