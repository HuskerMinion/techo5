//go:build iris

package led

import "os"

const irisLEDDevPath = "/dev/LED_Display_cdev"

// The Iris has 5 RGB LEDs driven by IS31FL3279 columns 0xd (Red), 0xe (Green), 0xf (Blue),
// rows 0–4 (LED 1–5, right to left). LED5 Blue (register 0x4f) overlaps with a display init
// register, so it is handled carefully.
//
// techo5's ring has 12 segments. We map them to 5 physical LEDs by grouping adjacent segments:
//   LED 1 (right):  segments 0,1  (avg)
//   LED 2:          segments 2,3,4  (avg)
//   LED 3 (center): segments 5,6  (avg)
//   LED 4:          segments 7,8,9  (avg)
//   LED 5 (left):   segments 10,11  (avg)

const irisLEDs = 5

// irisSegMap maps each of the 5 physical LEDs to the techo5 segment indices it represents.
var irisSegMap = [irisLEDs][]int{
	{0, 1},
	{2, 3, 4},
	{5, 6},
	{7, 8, 9},
	{10, 11},
}

// irisLEDWrite is a variable for the tests.
var irisLEDWrite = func(reg, val byte) error {
	return os.WriteFile(irisLEDDevPath, []byte{reg, val}, 0o644)
}

// irisSetFrame maps a 36-channel (12 segment × RGB) frame to the 5 physical LEDs.
func irisSetFrame(vals []byte) error {
	for led := range irisLEDs {
		segs := irisSegMap[led]
		var r, g, b int
		for _, s := range segs {
			r += int(vals[s*3])
			g += int(vals[s*3+1])
			b += int(vals[s*3+2])
		}
		n := len(segs)
		rb, gb, bb := byte(r/n), byte(g/n), byte(b/n)

		row := byte(led)
		irisLEDWrite(row<<4|0x0d, rb)
		irisLEDWrite(row<<4|0x0e, gb)
		irisLEDWrite(row<<4|0x0f, bb)
	}
	return nil
}

// findIrisRing returns a Ring backed by the IS31FL3279 cdev, or false if absent.
func findIrisRing() (*Ring, bool) {
	if _, err := os.Stat(irisLEDDevPath); err != nil {
		return nil, false
	}
	return &Ring{iris: true}, true
}
