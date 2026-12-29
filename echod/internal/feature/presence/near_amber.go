//go:build !dot

package presence

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

func init() {
	if layout.Amber() {
		openNear = openIIONear
	}
}

// The Smart Display 8's VCNL4200 is the vcnl4000 driver's IIO device. Its defaults read nothing (the
// shortest pulse: 0 with a hand on the glass), so it is set to the longest pulse (9T) and the infrared
// LED at 50 mA (in_proximity_calibbias, in amperes), as Lenovo's software ran it. TECHO5's kernel for
// the Smart Display lights the LED only for each proximity reading. Readings: 10 with nothing near, 200
// to 900 for a hand (2026-12-20).
var iioRoot = "/sys/bus/iio/devices"

var iioNearSettings = [][2]string{
	{"in_proximity_integration_time", "0.000864"},
	{"in_proximity_calibbias", "0.050000"},
}

type iioNear struct{ raw string }

func openIIONear() (nearSensor, error) {
	dirs, _ := filepath.Glob(filepath.Join(iioRoot, "iio:device*"))
	for _, d := range dirs {
		name, _ := os.ReadFile(filepath.Join(d, "name"))
		// The driver names the device after itself, vcnl4000, whichever of its parts it drives.
		if !strings.HasPrefix(strings.TrimSpace(string(name)), "vcnl4") {
			continue
		}
		raw := filepath.Join(d, "in_proximity_raw")
		if _, err := os.Stat(raw); err != nil {
			continue
		}
		for _, kv := range iioNearSettings {
			if err := os.WriteFile(filepath.Join(d, kv[0]), []byte(kv[1]), 0); err != nil {
				return nil, fmt.Errorf("vcnl4200: %s: %w", kv[0], err)
			}
		}
		return iioNear{raw: raw}, nil
	}
	return nil, fmt.Errorf("vcnl4200: no IIO proximity device under %s", iioRoot)
}

// read is the reading; the driver gives it as a decimal, "10.000000000" or "10".
func (n iioNear) read() (int, error) {
	b, err := os.ReadFile(n.raw)
	if err != nil {
		return 0, err
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(string(b)), 64)
	if err != nil {
		return 0, fmt.Errorf("vcnl4200: %s: %w", n.raw, err)
	}
	return int(v), nil
}

func (iioNear) close() error { return nil }
