package metrics

import (
	"encoding/hex"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// The Show 5s' JSA1214 on TECHO5's mainline kernel (checkers too: see onePoint). The mainline driver (jsa1212.c) runs the
// sensor on its widest range (0-2048, scale 0.5) and reports raw counts times that scale, which is
// not lux on this device: the cover glass and the unit's own factory calibration are missing. Amazon's
// 4.9 driver (drivers/misc/mediatek/alsps/jsa1214/jsa1214.c, stk_alscode2lux) runs it on range 4
// (0-128) on a black unit and range 3 (0-256) on a white one, and turns those counts into lux with the
// calibration idme holds in "alscal". This reproduces Amazon's arithmetic from the raw counts, rescaled
// from whatever range the kernel uses to Amazon's, so a 6.18 unit reports what the same unit reported on
// 4.9 (desk unit 2026-12-12: 4.9 raw 408 = 150 lux; 6.18 raw 24 at range 0, 12 lux uncalibrated).

// jsa1214Cal is one unit's calibration, from idme "alscal" (e.g. "E8032800,capColor=0,scaler=100", made up)
// and "productid2".
type jsa1214Cal struct {
	value    uint32 // the hex field as four little-endian bytes (Amazon's idme_get_alscal_value)
	black    bool   // capColor '0'
	scaler   uint32 // percent, 1..999, default 100
	oldCurve bool   // productid2 other than '0': Amazon's older (transmittance) formula
	// onePoint is the 1st gen Show 5 (checkers): its device tree does not set
	// is_supported_two_point_als_cali, so the whole of value is one calibration count.
	onePoint bool
}

// parseJSA1214Cal reads idme's alscal and productid2 as Amazon's idme.c does. ok is false when the
// field is missing or its hex part is not four bytes.
func parseJSA1214Cal(alscal, productID2 string) (jsa1214Cal, bool) {
	alscal = strings.TrimSpace(strings.TrimRight(alscal, "\x00"))
	head, _, _ := strings.Cut(alscal, ",")
	b, err := hex.DecodeString(head)
	if err != nil || len(b) != 4 {
		return jsa1214Cal{}, false
	}
	c := jsa1214Cal{
		value:  uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16 | uint32(b[3])<<24,
		black:  true,
		scaler: 100,
	}
	if i := strings.Index(alscal, ",capColor="); i >= 0 && len(alscal) > i+10 {
		c.black = alscal[i+10] == '0'
	}
	if i := strings.Index(alscal, ",scaler="); i >= 0 {
		digits := alscal[i+8:]
		if len(digits) > 3 {
			digits = digits[:3]
		}
		if n, err := strconv.ParseUint(digits, 10, 32); err == nil && n >= 1 && n <= 999 {
			c.scaler = uint32(n)
		}
	}
	p := strings.TrimSpace(strings.TrimRight(productID2, "\x00"))
	c.oldCurve = p != "" && p[0] != '0'
	return c, true
}

// amazonRange is the full-scale value of the range Amazon's driver runs the sensor on.
func (c jsa1214Cal) amazonRange() float64 {
	if c.black {
		return 128 // black_als_range 4
	}
	return 256 // white_als_range 3
}

// lux is Amazon's stk_alscode2lux for a raw reading taken at the kernel's scale (full-scale/4096):
// the counts are first rescaled to what the sensor would read on Amazon's range. cronos's DT sets
// is_supported_two_point_als_cali and no als_compensation (100); checkers's sets neither (onePoint).
func (c jsa1214Cal) lux(raw, scale float64) (float64, bool) {
	if raw < 0 || scale <= 0 || math.IsNaN(raw) || math.IsInf(raw, 0) || math.IsNaN(scale) || math.IsInf(scale, 0) {
		return 0, false
	}
	counts := uint64(raw*scale*4096/c.amazonRange() + 0.5)
	if c.oldCurve {
		t := uint64(c.value)
		if t == 0 || t > 65535 {
			t = 765
		}
		// alscode*137.5, then <<3: alscode*1100 (integer steps as Amazon's).
		code := counts + (counts << 7) + (counts << 3) + (counts >> 1)
		return float64((code << 3) / t), true
	}
	if c.onePoint {
		cal := uint64(c.value)
		if cal == 0 || cal > 65535 {
			cal = 2 // CALI_DEFAULT_DATA
		}
		return float64(counts * 400 / cal * uint64(c.scaler) / 100), true
	}
	high := uint64(c.value & 0xFFFF)
	low := uint64(c.value >> 16)
	var lux uint64
	if counts <= low*105/100 {
		if low == 0 {
			return 0, false
		}
		lux = counts * 20 / low
	} else {
		if high == 0 {
			return 0, false
		}
		lux = counts * 400 / high
	}
	return float64(lux * uint64(c.scaler) / 100), true
}

var (
	jsa1214Once sync.Once
	jsa1214Unit jsa1214Cal
	jsa1214OK   bool
)

// jsa1214Calibration is this unit's calibration, read from idme once; ok only on a 6.18 Show 5 with
// a readable alscal.
func jsa1214Calibration() (jsa1214Cal, bool) {
	jsa1214Once.Do(func() {
		// Not on crown: which of Amazon's calibrations (one point or two) each of its revisions uses is
		// not known yet, so its sensor is read on the kernel's own scale.
		if !layout.ShowMainline() || layout.CrownMainline() {
			return
		}
		jsa1214Unit, jsa1214OK = parseJSA1214Cal(layout.Idme("alscal"), layout.Idme("productid2"))
		jsa1214Unit.onePoint = layout.CheckersMainline()
	})
	return jsa1214Unit, jsa1214OK
}

// amazonScale is the in_illuminance_scale of Amazon's range (patch 0074 makes it writable).
func (c jsa1214Cal) amazonScale() string {
	if c.black {
		return "0.031250"
	}
	return "0.062500"
}

// PrepareLux puts a 6.18 Show 5's JSA1214 on the range its factory calibration was taken on, for the
// resolution Amazon's driver had in a dark room. It does nothing anywhere else. A kernel that cannot
// change the range keeps its own, and the readings stay right, only coarser: lux() takes the scale
// the kernel reports with every reading.
func (r Reader) PrepareLux(path string) error {
	cal, ok := jsa1214Calibration()
	if !ok || filepath.Base(path) != "in_illuminance_raw" {
		return nil
	}
	dir := filepath.Dir(path)
	if name, _ := text(filepath.Join(dir, "name")); name != "jsa1214" {
		return nil
	}
	return os.WriteFile(filepath.Join(dir, "in_illuminance_scale"), []byte(cal.amazonScale()), 0o644)
}
