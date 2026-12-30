package metrics

import (
	"math"
	"path/filepath"
	"strings"
)

// TSL2540Raw reads raw visible+IR (in_illuminance_raw) and raw IR (in_intensity_ir_raw) ADC counts
// from a mainline IIO TSL2540 device (name "tsl2540"). No lux conversion is applied.
func (r Reader) TSL2540Raw() (visible, ir Reading) {
	iio, _ := filepath.Glob(r.path("sys/bus/iio/devices/iio:device*"))
	for _, dir := range iio {
		name, err := text(filepath.Join(dir, "name"))
		if err != nil || name != "tsl2540" {
			continue
		}
		if v, err := number(filepath.Join(dir, "in_illuminance_raw")); err == nil && !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 {
			visible = known(v)
		}
		if v, err := number(filepath.Join(dir, "in_intensity_ir_raw")); err == nil && !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 {
			ir = known(v)
		}
		if visible.Known || ir.Known {
			return visible, ir
		}
	}
	return Reading{}, Reading{}
}

// I2CHwmonTemp reads temp1_input (in degrees Celsius) for the hwmon device bound to an I2C client
// address such as "0-0048" or "2-004a". If driver is non-empty, the hwmon device's name must match.
func (r Reader) I2CHwmonTemp(addr, driver string) Reading {
	if addr == "" {
		return Reading{}
	}
	// Prefer the direct I2C device hwmon directory (sys/bus/i2c/devices/<addr>/hwmon/hwmon*).
	direct, _ := filepath.Glob(r.path(filepath.Join("sys/bus/i2c/devices", addr, "hwmon/hwmon*")))
	for _, dev := range direct {
		if temp, ok := readHwmonTemp(dev, driver); ok {
			return known(temp)
		}
	}
	// Fall back to sys/class/hwmon/hwmon* matched by the resolved device symlink basename.
	devices, _ := filepath.Glob(r.path("sys/class/hwmon/hwmon*"))
	for _, dev := range devices {
		target, err := filepath.EvalSymlinks(filepath.Join(dev, "device"))
		if err != nil || filepath.Base(target) != addr {
			continue
		}
		if temp, ok := readHwmonTemp(dev, driver); ok {
			return known(temp)
		}
	}
	return Reading{}
}

func readHwmonTemp(dir, driver string) (float64, bool) {
	if driver != "" {
		name, err := text(filepath.Join(dir, "name"))
		if err != nil || strings.TrimSpace(name) != driver {
			return 0, false
		}
	}
	milli, err := number(filepath.Join(dir, "temp1_input"))
	if err != nil || math.IsNaN(milli) || math.IsInf(milli, 0) {
		return 0, false
	}
	return milli / 1000, true
}
