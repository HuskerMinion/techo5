// Package segclock drives the four-digit LED clock of the Echo Dot 4th gen with clock: the same board as
// the Echo Dot 4th gen's, with a seven-segment readout added. Every segment, the colon and the two dots at
// the right-hand end are LEDs of one 36-LED frame, which the unit's stock kernel takes whole through the
// frame attribute of its lp5036 frame driver's I2C device. The LED ids and the frame's format below are
// as measured on one unit. A clock on any other chip is not found, and stays dark.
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

	// The LP5036 has a separate brightness for each group of three channels. Keeping the segment
	// intensity fixed gives a useful range of visible levels at the low end of the module brightness.
	segmentIntensity = 111
	minBrightness    = 7

	// minFrame is the least frame value that is sure to be seen, on a readout dimmed by the frame alone:
	// the driver scales what it is given.
	minFrame = 0x10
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

// font is each character the readout can show: the standard seven-segment digits, a dark digit, and '-'.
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
	// Text is the characters left to right: digits, '-' and ' ', which is a dark digit. Fewer than four
	// are put to the right, with dark digits before them.
	Text  string
	Colon bool

	// Timer and Alarm are the two dots.
	Timer, Alarm bool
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

// Check reports whether the readout can show text: four characters at most, each a digit, '-' or ' '.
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

// Clock is the readout: the frame and, when available, the module brightness attribute.
type Clock struct {
	path           string
	brightnessPath string

	mu sync.Mutex
	// last is what was written, so a frame identical to it is skipped: the readout holds a frame with
	// nothing driving it, and a clock redrawn every second would otherwise be an I2C write every second.
	// Nil until the first write, since what is on the readout before that is not ours to assume.
	last           *Frame
	lastBrightness *byte
}

// New is the readout written through the frame attribute at path: for the tests, and the tools'
// --path.
func New(path string) *Clock {
	c := &Clock{path: path}
	brightness := filepath.Join(filepath.Dir(path), "brightness")
	if isFile(brightness) {
		c.brightnessPath = brightness
	}
	return c
}

// Path is the frame attribute it writes.
func (c *Clock) Path() string { return c.path }

// Show writes f, unless it is what the readout already shows.
func (c *Clock) Show(f Frame) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.showLocked(f)
}

// MinLevel is the least level ShowFace lights the readout at that is sure to be seen in a dark room.
func (c *Clock) MinLevel() int {
	if c.brightnessPath == "" {
		return minFrame
	}
	return minBrightness
}

// ShowFace uses the LP5036's module brightness for dimming, with a fixed segment intensity.
// The intensity and minimum module brightness were tested on a Ganache in dark and lit rooms.
func (c *Clock) ShowFace(f Face, level byte) error {
	if c.brightnessPath == "" {
		return c.Show(f.Frame(level))
	}
	if level == 0 {
		return c.Show(Frame{})
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	level = max(level, minBrightness)
	if err := c.setBrightnessLocked(level); err != nil {
		return err
	}
	return c.showLocked(f.Frame(segmentIntensity))
}

func (c *Clock) setBrightnessLocked(level byte) error {
	if c.lastBrightness == nil || *c.lastBrightness != level {
		value := fmt.Sprintf("%02X", level)
		if err := os.WriteFile(c.brightnessPath, []byte(strings.Repeat(value, LEDs/3)+"\n"), 0o644); err != nil {
			c.lastBrightness = nil
			return err
		}
		c.lastBrightness = &level
	}
	return nil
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
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.showLocked(Frame{}); err != nil {
		return err
	}
	if c.lastBrightness != nil {
		return c.setBrightnessLocked(255)
	}
	return nil
}

// Find is the readout this device has, nil on a device with none this package drives.
func Find() *Clock { return find(DevicesDir) }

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
