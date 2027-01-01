// Package led drives the Echo Dot's ring through the is31fl3236 driver's sysfs attributes, the Echo Dot
// 5th gen's through its ring chip's twelve RGB LED class devices (IS31FL3246 or LP5036), and the Echo Input's single LED
// through the LP5562's LED class devices.
//
// This deliberately bypasses Amazon's LedController service. A direct frame write works even
// when that service has brightness set to 0, and keeps working once the Amazon stack is
// disabled — which the binder path does not.
package led

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// DefaultPath is the is31fl3236 i2c device directory.
const DefaultPath = "/sys/bus/i2c/devices/0-003f"

// SinglePath is the Echo Input's LED: one RGB LED on a TI LP5562 at 0-0030, whose three channels are LED
// class devices of their own (R, G and B, each with brightness and max_brightness), as Amazon's
// libled_hal.so drives it (echo-dot-assist, docs/re-cupcake.md).
const SinglePath = "/sys/bus/i2c/devices/0-0030/leds"

// ClassRingDir holds the Echo Dot 5th gen's ring: twelve RGB modules at 0-0031 that are LED class
// devices of their own, <chip>:ledmod_0 to _11, each taking its color as "R G B" in its color attribute
// (Amazon's led-class-rgb, in the 6.5.5.5 GPL tree). The chip is the board's: an ISSI IS31FL3246 on the
// first unit (is31fl3246:ledmod_N), a TI LP5036 on others (lp5036:ledmod_N, the lp50xx driver, #780),
// so the ring is found by the labels' ledmod_ suffix, not by the chip's name. The device tree maps the
// labels onto the chip's modules and the R/G/B order (rgb-map), so a label is a place on the ring and
// segment n is ledmod_n. Walked on one unit (2026-11-21): ledmod_0 is at the back, over the power
// socket, and the numbers run clockwise seen from above, as segments do on every ring here.
const ClassRingDir = "/sys/class/leds"

// singleChannels are the Echo Input LED's class devices under SinglePath, in R, G, B order.
var singleChannels = [3]string{"R", "G", "B"}

// ringChannelColors are the color suffixes of a per-channel LED ring (lidar's mainline
// leds-is31fl32xx exposes ring1:red..ring12:blue under ClassRingDir).
var ringChannelColors = [3]string{"red", "green", "blue"}

// Channels is the number of PWM outputs: 12 ring segments x RGB.
const Channels = 36

// Segments is the number of addressable RGB positions on the ring.
const Segments = 12

// Layout, established by walking channels and then segments:
//
//   - The 36 channels are consecutive RGB triplets in R, G, B order, so segment n occupies
//     channels 3n, 3n+1, 3n+2.
//   - Segment 0 is at the bottom-right of the top face, between the microphone and
//     volume-down buttons.
//   - Increasing segment index runs clockwise, 30 degrees per segment.
//   - Each channel is a linear 0-255 brightness, 0 being dark.

// Color is one segment's color.
type Color struct{ R, G, B byte }

// SetSegments writes all 12 segments at once.
func (r *Ring) SetSegments(c []Color) error {
	if len(c) != Segments {
		return fmt.Errorf("led: need %d segments, got %d", Segments, len(c))
	}
	buf := make([]byte, Channels)
	for i, col := range c {
		buf[i*3], buf[i*3+1], buf[i*3+2] = col.R, col.G, col.B
	}
	return r.SetFrame(buf)
}

// SetSegment lights one segment and blanks the rest.
func (r *Ring) SetSegment(n int, c Color) error {
	if n < 0 || n >= Segments {
		return fmt.Errorf("led: segment %d out of range 0-%d", n, Segments-1)
	}
	all := make([]Color, Segments)
	all[n] = c
	return r.SetSegments(all)
}

// SetAll paints every segment the same color.
func (r *Ring) SetAll(c Color) error {
	all := make([]Color, Segments)
	for i := range all {
		all[i] = c
	}
	return r.SetSegments(all)
}

// Ring writes whole frames to the LED driver.
type Ring struct {
	Path string

	// last is what was written, so a frame identical to it can be skipped. An animation is a ticker
	// that redraws whether or not anything moved, and the ring holds what it was given with nothing
	// driving it — the same property that lets a frame outlive the process.
	//
	// Nil until the first write. Start takes the ring off the kernel driver mid boot animation, so
	// what is on it before that is not ours to assume.
	mu   sync.Mutex
	last []byte

	// absent is a device with no ring at all, such as the Echo Show 5. Frames are remembered and
	// nothing is written, so everything that draws keeps working and the hardware is simply not there.
	absent bool

	// single is a device with one RGB LED in place of the ring, the Echo Input: everything still draws
	// twelve segments, and the LED shows them mixed into one color (mixSegments). Path is then the LED
	// class directory (SinglePath), and singleMax each channel's max_brightness.
	single    bool
	singleMax [3]int

	// class is a ring of twelve RGB LED class devices, the Echo Dot 5th gen's: classDirs are their
	// directories in segment order, classAttr is the RGB attribute ("color" on the stock 5.4 kernel,
	// "multi_intensity" on mainline Linux led-class-multicolor), classOrder maps output position to
	// R/G/B (0/1/2) from multi_index (e.g. "green red blue" on mainline lp50xx), and classLit says
	// each one's brightness (the chip's per-module dimming, which the kernel zeroes whenever its
	// trigger is taken off) has been put at full.
	classDirs  []string
	classAttr  string
	classOrder [3]int
	classLit   bool

	// channelPaths is a ring of twelve RGB segments exposed as 36 individual single-color LED class
	// devices (lidar's mainline leds-is31fl32xx: ring1:{red,green,blue}..ring12:{red,green,blue}), in
	// R, G, B order per segment, holding each channel's brightness path and max_brightness.
	channelPaths []string
	channelMax   []int
	// iris is the Lenovo Smart Clock Essential's five RGB LEDs, on its display's driver (iris.go).
	iris bool
}

func New() *Ring {
	if r, ok := findIrisRing(); ok {
		return r
	}
	r := &Ring{Path: DefaultPath}
	// Check for the frame attribute itself rather than DefaultPath alone: on lidar the IS31FL3236A
	// also sits at 0-003f, but mainline leds-is31fl32xx exposes per-channel LED class devices under
	// ClassRingDir instead of a frame attribute.
	if _, err := os.Stat(r.attr("frame")); err == nil {
		return r
	}
	if c, ok := findClassRing(ClassRingDir); ok {
		return c
	}
	if c, ok := findChannelRing(ClassRingDir); ok {
		return c
	}
	if s, ok := newSingle(SinglePath); ok {
		return s
	}
	r.absent = true
	return r
}

// findChannelRing detects a 12-segment RGB ring exposed as 36 single-color LED class devices
// (ring1:red .. ring12:blue) in dir, as mainline leds-is31fl32xx creates on lidar.
//
// The lidar device tree has ring1 at volume down, ring4 at mute, ring7 at volume up and ring10 at action,
// clockwise. No offset is applied: the first microphone then faces segment 5, as on the Dot 2nd gen.
//
// TODO: Confirm on a lidar unit with `echod tools led walk`.
func findChannelRing(dir string) (*Ring, bool) {
	paths := make([]string, 0, Channels)
	maxes := make([]int, 0, Channels)
	for seg := range Segments {
		for _, col := range ringChannelColors {
			ledDir := filepath.Join(dir, fmt.Sprintf("ring%d:%s", seg+1, col))
			brightness := filepath.Join(ledDir, "brightness")
			if _, err := os.Stat(brightness); err != nil {
				return nil, false
			}
			m := 255
			if b, err := os.ReadFile(filepath.Join(ledDir, "max_brightness")); err == nil {
				if v, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && v > 0 {
					m = v
				}
			}
			paths = append(paths, brightness)
			maxes = append(maxes, m)
		}
	}
	return &Ring{Path: dir, channelPaths: paths, channelMax: maxes}, true
}

// setChannelRing writes only the channels that changed since the last frame.
func (r *Ring) setChannelRing(vals []byte) error {
	for i, path := range r.channelPaths {
		if r.last != nil && vals[i] == r.last[i] {
			continue
		}
		v := int(vals[i]) * r.channelMax[i] / 255
		if err := os.WriteFile(path, []byte(strconv.Itoa(v)), 0o644); err != nil {
			r.last = nil
			return err
		}
	}
	return nil
}

// findClassRing is the first complete ring of ledmod_ class devices in dir, whichever chip's name they
// carry, in name order.
func findClassRing(dir string) (*Ring, bool) {
	zeros, _ := filepath.Glob(filepath.Join(dir, "*ledmod_0"))
	for _, z := range zeros {
		if c, ok := newClassRing(strings.TrimSuffix(z, "0")); ok {
			return c, true
		}
	}
	return nil, false
}

// newClassRing is the Echo Dot 5th gen's ring, when all twelve of its modules are there.
// Supports both the stock 5.4 "color" attribute and mainline Linux multicolor "multi_intensity".
func newClassRing(prefix string) (*Ring, bool) {
	attr := ""
	for _, candidate := range []string{"color", "multi_intensity"} {
		if _, err := os.Stat(prefix + "0/" + candidate); err == nil {
			attr = candidate
			break
		}
	}
	if attr == "" {
		return nil, false
	}
	r := &Ring{Path: filepath.Dir(prefix), classAttr: attr, classOrder: [3]int{0, 1, 2}}
	if attr == "multi_intensity" {
		// All 12 ring modules on the same LED driver share one channel wire order.
		if b, err := os.ReadFile(prefix + "0/multi_index"); err == nil {
			if order, ok := parseMultiIndex(string(b)); ok {
				r.classOrder = order
			}
		}
	}
	// The ring is the twelve modules, none missing. Two other shapes are taken: the Echo Pop's bar, an
	// AW21018 with five modules or an LP5018 with five or six of them listed, of which the first five are
	// the bar's; and the Echo 4th gen's ring of twenty-four LP5036 modules. Any other count is taken as a
	// ring of twelve, as before there was a ring of twenty-four.
	count := Segments
	if strings.Contains(filepath.Base(prefix), barChip) && !present(prefix+"6/"+attr) && present(prefix+"4/"+attr) {
		count = barModules
	} else if filepath.Base(prefix) == "ledmod_" && attr == "multi_intensity" && !present(prefix+"5") {
		// The Pop's AW21018 lists ledmod_0 through ledmod_4 without a chip prefix.
		// Check the parent so an incomplete ring cannot pass as a bar.
		name, err := os.ReadFile(prefix + "0/device/name")
		if err != nil || strings.TrimSpace(string(name)) != "aw21018" {
			return nil, false
		}
		count = barModules
	}
	// The Echo 4th gen's ring is twenty-four modules on two LP5036s (ledmod_0 to _11 and _12 to _23).
	if strings.Contains(filepath.Base(prefix), laserChip) && present(prefix+"23/"+attr) && !present(prefix+"24/"+attr) {
		count = laserModules
	}
	for n := range count {
		dir := prefix + strconv.Itoa(n)
		if _, err := os.Stat(dir + "/" + attr); err != nil {
			return nil, false
		}
		r.classDirs = append(r.classDirs, dir)
	}
	return r, true
}

// The Echo Pop's light is a bar of barModules RGB LEDs on an LP5018 or AW21018.
// Everything still draws twelve segments, and classFrame
// turns them into the bar's LEDs. Index 0 is the leftmost seen from the front (techo5-dot#219).
const (
	barModules = 5
	barChip    = "lp5018"
)

// The Echo 4th gen's ring is laserModules RGB LEDs on two LP5036s (laserChip in the class devices' names,
// lp5036:ledmod_0..23). Walked on one unit (2026-12-20): the numbers run counterclockwise seen from above,
// the other way from the segments, continuing from the first chip (_0 to _11) onto the second (_12 to _23).
// The ring is flat across the back, over the power socket and the jack, where three LEDs sit in a row:
// ledmod_0 at one end and _23 and _22 after it. The frame treats all twenty-four as 15 degrees apart.
const (
	laserModules = 24
	laserChip    = "lp5036"
)

// laserFrame is the Echo 4th gen's frame for twelve segments. Its LED k is at p = (24-k) mod 24 steps of
// 15 degrees clockwise from ledmod_0, where the segments are 30 degrees apart: an LED at an even p is
// segment p/2's own, and one at an odd p, halfway between two segments, shows each channel's average of
// the two, so a segment lit alone still points where it is, with a half-bright LED either side of it.
func laserFrame(vals []byte) []byte {
	out := make([]byte, 3*laserModules)
	for k := range laserModules {
		p := (laserModules - k) % laserModules
		seg := p / 2
		for c := range 3 {
			v := vals[3*seg+c]
			if p%2 == 1 {
				next := (seg + 1) % Segments
				v = byte((int(v) + int(vals[3*next+c]) + 1) / 2)
			}
			out[3*k+c] = v
		}
	}
	return out
}

func present(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// share is the segments LED k of n covers: from, up to but not including to.
func share(k, n int) (from, to int) { return k * Segments / n, (k + 1) * Segments / n }

// Spread is a frame of twelve segments for colors given one per light (Lights): each light's color on
// every segment its LED covers. Where a light is a segment, that is the colors themselves.
func Spread(lights []Color) []Color {
	out := make([]Color, Segments)
	for k, c := range lights {
		from, to := share(k, len(lights))
		for seg := from; seg < to; seg++ {
			out[seg] = c
		}
	}
	return out
}

// classFrame is the frame the class devices show for twelve segments: the segments themselves on a
// ring of twelve, the Echo 4th gen's twenty-four as laserFrame places them, and on the bar each LED's
// share of them (LED k takes segments k*12/5 up to (k+1)*12/5), each
// channel at the brightest any of its segments has it, as mixSegments does for the Echo Input's one
// LED: what a ring shows at a segment stays as bright on the LED that covers it.
func (r *Ring) classFrame(vals []byte) []byte {
	n := len(r.classDirs)
	if n == Segments {
		return vals
	}
	if n == laserModules {
		return laserFrame(vals)
	}
	out := make([]byte, 3*n)
	for k := range n {
		from, to := share(k, n)
		for seg := from; seg < to; seg++ {
			for c := range 3 {
				out[3*k+c] = max(out[3*k+c], vals[3*seg+c])
			}
		}
	}
	return out
}

// parseMultiIndex parses a multicolor LED's multi_index (e.g. "red green blue" or "green red blue")
// into the [R, G, B] source indices (0, 1, 2) for each output slot.
func parseMultiIndex(s string) ([3]int, bool) {
	fields := strings.Fields(s)
	if len(fields) != 3 {
		return [3]int{}, false
	}
	var order [3]int
	var seen [3]bool
	for i, f := range fields {
		var idx int
		switch f {
		case "red":
			idx = 0
		case "green":
			idx = 1
		case "blue":
			idx = 2
		default:
			return [3]int{}, false
		}
		if seen[idx] {
			return [3]int{}, false
		}
		seen[idx] = true
		order[i] = idx
	}
	return order, true
}

// lightClass puts every module's brightness at its max_brightness, once: the colors are scaled by it in
// the chip, and with the kernel's boot animation taken off it is zero.
func (r *Ring) lightClass() error {
	if r.classLit {
		return nil
	}
	for _, dir := range r.classDirs {
		v := "255"
		if b, err := os.ReadFile(dir + "/max_brightness"); err == nil {
			v = strings.TrimSpace(string(b))
		}
		if err := os.WriteFile(dir+"/brightness", []byte(v), 0o644); err != nil {
			return err
		}
	}
	r.classLit = true
	return nil
}

// setClass writes the segments that differ from what the ring shows: each module is an I2C write and
// an update of its own, so an unchanged one is not sent again.
func (r *Ring) setClass(vals []byte) error {
	if err := r.lightClass(); err != nil {
		return err
	}
	var was []byte
	if r.last != nil {
		was = r.classFrame(r.last)
	}
	leds := r.classFrame(vals)
	for n, dir := range r.classDirs {
		at := 3 * n
		if was != nil && bytes.Equal(leds[at:at+3], was[at:at+3]) {
			continue
		}
		c := fmt.Sprintf("%d %d %d",
			leds[at+r.classOrder[0]], leds[at+r.classOrder[1]], leds[at+r.classOrder[2]])
		if err := os.WriteFile(dir+"/"+r.classAttr, []byte(c), 0o644); err != nil {
			// What was written of this frame is not what last says: let the next frame write it all.
			r.last = nil
			return err
		}
	}
	return nil
}

// Class reports whether the ring is LED class devices: the Echo Dot 5th gen's twelve, the Echo 4th gen's
// twenty-four, or the Echo Pop's five.
func (r *Ring) Class() bool { return r.classDirs != nil }

// newSingle is the Echo Input's one LED at dir, when its three channels are there.
func newSingle(dir string) (*Ring, bool) {
	r := &Ring{Path: dir, single: true}
	for i, ch := range singleChannels {
		if _, err := os.Stat(dir + "/" + ch + "/brightness"); err != nil {
			return nil, false
		}
		r.singleMax[i] = 255
		if b, err := os.ReadFile(dir + "/" + ch + "/max_brightness"); err == nil {
			if v, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && v > 0 {
				r.singleMax[i] = v
			}
		}
	}
	return r, true
}

// Single reports whether the ring is one LED (the Echo Input's) rather than twelve.
func (r *Ring) Single() bool { return r.single }

// mixSegments is the one color a single LED shows for a frame of twelve segments: each channel at the
// brightest any segment has it. An average would leave a spinner or a chaser, which light one or two
// segments of twelve, at a twelfth of their brightness; the brightest keeps every state's color as
// bright as it is on a ring, and what moves around a ring stands still on one LED.
func mixSegments(vals []byte) [3]byte {
	var c [3]byte
	for i, v := range vals {
		if v > c[i%3] {
			c[i%3] = v
		}
	}
	return c
}

// Present reports whether there is a ring to drive.
func (r *Ring) Present() bool { return !r.absent }

func (r *Ring) path() string {
	if r.Path == "" {
		return DefaultPath
	}
	return r.Path
}

func (r *Ring) attr(name string) string { return r.path() + "/" + name }

// SetFrame writes all 36 channel brightnesses: twelve segments, three channels each. A frame the
// ring is already showing is not written again — see last.
func (r *Ring) SetFrame(vals []byte) error {
	if len(vals) != Channels {
		return fmt.Errorf("led: need %d channels, got %d", Channels, len(vals))
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if bytes.Equal(vals, r.last) {
		return nil
	}
	if r.absent {
		r.last = append(r.last[:0], vals...)
		return nil
	}
	if r.iris {
		if err := irisSetFrame(vals); err != nil {
			return err
		}
		r.last = append(r.last[:0], vals...)
		return nil
	}
	if r.classDirs != nil {
		if err := r.setClass(vals); err != nil {
			return err
		}
		r.last = append(r.last[:0], vals...)
		return nil
	}
	if r.channelPaths != nil {
		if err := r.setChannelRing(vals); err != nil {
			return err
		}
		r.last = append(r.last[:0], vals...)
		return nil
	}
	if r.single {
		mixed := mixSegments(vals)
		for i, ch := range singleChannels {
			v := int(mixed[i]) * r.singleMax[i] / 255
			if err := os.WriteFile(r.attr(ch+"/brightness"), []byte(strconv.Itoa(v)), 0o644); err != nil {
				return err
			}
		}
		r.last = append(r.last[:0], vals...)
		return nil
	}
	if err := os.WriteFile(r.attr("frame"), []byte(hex.EncodeToString(vals)+"\n"), 0o644); err != nil {
		return err
	}

	r.last = append(r.last[:0], vals...)
	return nil
}

// Forget drops what SetFrame believes is showing, so the next write happens whatever it is. Taking
// the ring back off the kernel driver goes through here: it was animating until a moment ago and may
// have left anything in the registers.
func (r *Ring) Forget() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.last = nil
}

// Frame reads back the current frame.
func (r *Ring) Frame() ([]byte, error) {
	if r.absent || r.iris || r.single || r.classDirs != nil || r.channelPaths != nil {
		r.mu.Lock()
		defer r.mu.Unlock()
		return append(make([]byte, 0, Channels), r.last...), nil
	}
	b, err := os.ReadFile(r.attr("frame"))
	if err != nil {
		return nil, err
	}
	return hex.DecodeString(strings.TrimSpace(string(b)))
}

// Fill sets every channel to the same value.
func (r *Ring) Fill(v byte) error {
	buf := make([]byte, Channels)
	for i := range buf {
		buf[i] = v
	}
	return r.SetFrame(buf)
}

// Off blanks the ring.
func (r *Ring) Off() error { return r.Fill(0) }

// Current reads the global drive-current setting.
func (r *Ring) Current() (int, error) {
	if r.absent || !r.hasCurrent() {
		return 0, nil
	}
	b, err := os.ReadFile(r.attr("led_current"))
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(string(b)))
}

// SetCurrent sets the global drive current.
func (r *Ring) SetCurrent(v int) error {
	if r.absent || !r.hasCurrent() {
		return nil
	}
	return os.WriteFile(r.attr("led_current"), []byte(strconv.Itoa(v)), 0o644)
}

// hasCurrent is whether the driver has the one current setting for all the ring: Amazon's 3.18 driver
// does; the is31fl32xx driver of the Echo 2nd gen's Linux 6.1 kernel writes frame at full current
// already, so there is nothing to set.
func (r *Ring) hasCurrent() bool {
	if r.iris || r.single || r.classDirs != nil || r.channelPaths != nil {
		return false
	}
	_, err := os.Stat(r.attr("led_current"))
	return err == nil
}

// SetBootAnimation toggles the driver's built-in boot animation. On the Echo Input it is the LP5562's
// bootanimation, on the chip beside its LED class devices: the kernel's own thread, which repaints the
// LED blue every 88 ms until it is told to stop, so left on it pulses over everything drawn (#641). A
// kernel without it has nothing to stop.
func (r *Ring) SetBootAnimation(on bool) error {
	if r.absent || r.iris {
		return nil
	}
	v := "0"
	if on {
		v = "1"
	}
	if r.classDirs != nil {
		return r.classBootAnimation(on)
	}
	if r.channelPaths != nil {
		return r.channelBootAnimation(on)
	}
	if r.single {
		attr := filepath.Join(filepath.Dir(r.path()), "bootanimation")
		if _, err := os.Stat(attr); err != nil {
			return nil
		}
		return os.WriteFile(attr, []byte(v), 0o644)
	}
	return os.WriteFile(r.attr("boot_animation"), []byte(v), 0o644)
}

// classBootAnimation is SetBootAnimation on the Echo Dot 5th gen: each module's trigger, the kernel's
// "boot-anim" (as the device tree starts them) or none. Taking a trigger off zeroes the module's
// brightness, so it is put back at full (lightClass) and the frame is written again whole. The lock is
// held across the triggers too, so no frame is drawn between a trigger zeroing a module and its relight.
func (r *Ring) classBootAnimation(on bool) error {
	trigger := "none"
	if on {
		trigger = "boot-anim"
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, dir := range r.classDirs {
		if _, err := os.Stat(dir + "/trigger"); err != nil {
			continue
		}
		if err := os.WriteFile(dir+"/trigger", []byte(trigger), 0o644); err != nil {
			return err
		}
	}
	r.classLit = false
	r.last = nil
	if on {
		return nil
	}
	return r.lightClass()
}

// channelBootAnimation clears any kernel LED triggers on a per-channel ring when disabling boot
// animation; mainline leds-is31fl32xx has no built-in boot animation trigger to re-enable.
func (r *Ring) channelBootAnimation(on bool) error {
	if on {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, p := range r.channelPaths {
		trigger := filepath.Join(filepath.Dir(p), "trigger")
		if _, err := os.Stat(trigger); err != nil {
			continue
		}
		if err := os.WriteFile(trigger, []byte("none"), 0o644); err != nil {
			return err
		}
	}
	r.last = nil
	return nil
}
