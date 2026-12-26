package metrics

import (
	"math"
	"path/filepath"
	"strconv"
	"strings"
)

// LuxPath is the file the light sensor's reading comes from, empty when the board has none. Two parts
// turn up across units: a tsl2584tsv on an IIO driver, or a tsl2540 on a vendor one with no IIO device
// at all. Looked for once, at start-up.
//
// On mainline kernels: the Echo Show 5's JSA1214, the Echo Spot's OPT3001, and the Surface RT's ambient light sensor behind its
// HID sensor hub, which hid-sensor-als names "als" (lux in in_illuminance_raw, scale 1, offset 0 on the
// unit, 2026-10-30).
//
// Reading the calibrated value either driver offers beside these crashes the device.
func (r Reader) LuxPath() string {
	for i := range 8 {
		at := r.path("sys/bus/iio/devices/iio:device"+strconv.Itoa(i)) + "/illuminance0_input"

		if _, err := number(at); err == nil {
			return at
		}
	}
	iio, _ := filepath.Glob(r.path("sys/bus/iio/devices/iio:device*"))
	for _, dir := range iio {
		name, _ := text(filepath.Join(dir, "name"))
		if name != "jsa1214" && name != "als" {
			continue
		}
		at := filepath.Join(dir, "in_illuminance_raw")
		if r.Lux(at).Known {
			return at
		}
	}

	// A tsl2x7x on IIO, as the Echo Dot 4th gen's TSL2572: lux, calibrated by the driver, in
	// in_illuminance0_input (read 291.371000 on one unit, 2026-12-04). Only that driver's parts, by
	// name: reading another driver's calibrated attributes is what crashes some (above).
	for _, dir := range iio {
		name, _ := text(filepath.Join(dir, "name"))
		if !tsl2x7xName(name) {
			continue
		}
		at := filepath.Join(dir, "in_illuminance0_input")
		if _, err := number(at); err == nil {
			return at
		}
	}

	// The Echo Spot's OPT3001 on 6.18: lux, from the opt3001 driver, in in_illuminance_input (read
	// 14.120000 on the desk Spot, trial 13). By name only, as above.
	for _, dir := range iio {
		name, _ := text(filepath.Join(dir, "name"))
		if strings.TrimSpace(name) != "opt3001" {
			continue
		}
		at := filepath.Join(dir, "in_illuminance_input")
		if _, err := number(at); err == nil {
			return at
		}
	}

	// The Echo Dot 5th gen's TSL2540, raw counts the daemon turns into lux itself (lux_tsl2540.go).
	if at := r.tsl2540Path(); at != "" {
		return at
	}

	vendor, _ := filepath.Glob(r.path("sys/bus/i2c/devices/*/als_lux"))
	for _, at := range vendor {
		if _, err := number(at); err == nil {
			return at
		}
	}
	return ""
}

// FindLux is the light sensor as a read, nil on a device without one.
func (r Reader) FindLux() func() (float64, bool) {
	path := r.LuxPath()
	if path == "" {
		return nil
	}
	return func() (float64, bool) {
		reading := r.Lux(path)
		return reading.Value, reading.Known
	}
}

// Lux is how bright the room is, read from the file LuxPath found.
//
// The driver holds a converted value and hands back the last one, so a read costs about ten
// milliseconds rather than the integration time. There is no buffer, trigger or event to wait on, so
// asking is the only way to have the number.
func (r Reader) Lux(path string) Reading {
	if path == "" {
		return Reading{}
	}

	if filepath.Base(path) == "in_intensity0_raw" {
		return r.tsl2540Lux(path)
	}

	lux, err := number(path)
	if err != nil {
		return Reading{}
	}
	if filepath.Base(path) == "in_illuminance_raw" {
		scale, err := number(filepath.Join(filepath.Dir(path), "in_illuminance_scale"))
		if err != nil || scale <= 0 {
			return Reading{}
		}
		offset, err := number(filepath.Join(filepath.Dir(path), "in_illuminance_offset"))
		if err != nil {
			offset = 0
		}
		// The 2nd gen Show 5's JSA1214 reads in Amazon's calibrated lux (lux_jsa1214.go).
		if cal, ok := jsa1214Calibration(); ok {
			if name, _ := text(filepath.Join(filepath.Dir(path), "name")); name == "jsa1214" {
				v, ok := cal.lux(lux+offset, scale)
				if !ok {
					return Reading{}
				}
				return known(v)
			}
		}
		lux = (lux + offset) * scale
	}
	if lux < 0 || math.IsNaN(lux) || math.IsInf(lux, 0) {
		return Reading{}
	}
	return known(lux)
}

// tsl2x7xName is whether an IIO device's name is one of the tsl2x7x driver's parts (tsl2571, tsl2671,
// tmd2671, tsl2771, tmd2771, tsl2572, tsl2672, tmd2672, tsl2772, tmd2772), which report lux in
// in_illuminance0_input.
func tsl2x7xName(name string) bool {
	switch strings.TrimSpace(name) {
	case "tsl2571", "tsl2671", "tmd2671", "tsl2771", "tmd2771",
		"tsl2572", "tsl2672", "tmd2672", "tsl2772", "tmd2772":
		return true
	}
	return false
}
