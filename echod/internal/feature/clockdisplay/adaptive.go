package clockdisplay

import (
	"math"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/metrics"
)

// Adaptive brightness: the brightness set is the ceiling, and the room's light scales the readout down
// from it on a log scale, from nothing in the dark up to all of it at adaptiveFullLux:
//
//	fraction = clamp(log10(1+lux) / log10(1+adaptiveFullLux), 0, 1)
//
// The fraction is of how bright the readout looks, not of the value written: an LED driven at half looks
// only a little dimmer, so the value is the ceiling times fraction^adaptiveGamma, and never less than
// adaptiveMinLevel.
const (
	// adaptiveFullLux is the room light at which, and above which, the readout is at the brightness set.
	adaptiveFullLux = 200.0

	// adaptiveGamma turns the fraction of how bright the readout looks into the fraction of the value
	// written: scaled as the fraction is (a gamma of 1), a readout at half the value looks hardly dimmer.
	adaptiveGamma = 2.2

	// adaptiveMinLevel is the least frame value adaptive brightness dims a lit LED to, and what a dark
	// room gets: about the lowest that is sure to be seen once the driver has scaled it. A brightness set
	// below it is kept.
	adaptiveMinLevel = 0x10

	// adaptiveStep is the hysteresis: the fraction in use moves only when the smoothed light asks for one
	// at least this far from it, or for dark or full, so a reading that wavers does not make the readout
	// flicker between two levels.
	adaptiveStep = 0.02

	// luxEvery is how often the sensor is read while adaptive brightness is in use.
	luxEvery = time.Second

	// luxSmoothing is the time constant of the moving average the readings go through: a lamp switched on
	// has most of its effect in about this long, and a shadow passing has little.
	luxSmoothing = 3 * time.Second
)

// fractionOf is the share of the brightness set that a smoothed light of x = log10(1+lux) asks for.
func fractionOf(x float64) float64 {
	return min(max(x/math.Log10(1+adaptiveFullLux), 0), 1)
}

// adaptiveLevel is the frame value for a lit LED that looks fraction as bright as one at ceiling, never
// below adaptiveMinLevel unless the ceiling itself is.
func adaptiveLevel(ceiling int, fraction float64) int {
	v := int(math.Round(float64(ceiling) * math.Pow(fraction, adaptiveGamma)))
	return min(max(v, adaptiveMinLevel), ceiling)
}

// roomLight follows the room's light for adaptive brightness: readings averaged with a time constant of
// luxSmoothing, in log10(1+lux) as the curve takes them, and the fraction in use, which moves in steps of
// adaptiveStep or more.
type roomLight struct {
	ok       bool      // there has been a reading
	smoothed float64   // log10(1+lux), averaged
	at       time.Time // when the last reading came
	frac     float64   // the fraction in use
}

// add takes a reading made at now, and reports whether the fraction in use changed.
func (r *roomLight) add(lux float64, now time.Time) bool {
	x := math.Log10(1 + max(lux, 0))
	if !r.ok {
		r.ok, r.smoothed, r.at = true, x, now
		r.frac = fractionOf(x)
		return true
	}
	dt := now.Sub(r.at)
	if dt <= 0 {
		dt = luxEvery // the wall clock stepped back: count the reading as the next one
	}
	r.at = now
	r.smoothed += (1 - math.Exp(-dt.Seconds()/luxSmoothing.Seconds())) * (x - r.smoothed)
	want := fractionOf(r.smoothed)
	if want == r.frac {
		return false
	}
	if math.Abs(want-r.frac) < adaptiveStep && want != 0 && want != 1 {
		return false
	}
	r.frac = want
	return true
}

// fraction is the fraction in use, and whether there is one yet.
func (r *roomLight) fraction() (float64, bool) { return r.frac, r.ok }

// findLux is the room's light sensor as a read, nil on a device with none: the file the metrics reader
// finds (the Echo Dot 4th gen's TSL2572 gives lux in in_illuminance0_input).
func findLux() func() (float64, bool) {
	path := metrics.Reader{}.LuxPath()
	if path == "" {
		return nil
	}
	return func() (float64, bool) {
		r := metrics.Reader{}.Lux(path)
		return r.Value, r.Known
	}
}
