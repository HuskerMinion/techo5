package addonapi

import (
	"context"
	"math"
)

// Add-on tone shaping ("sound1", #927): an add-on with the sound.tone capability sets up to
// MaxToneFilters peaking filters in the device's output path, right after the listener's Bass and
// Treble shelves, on every tuning. Filters live in RAM only (no eMMC writes), are cleared whenever
// the add-on disconnects, stops, is removed or loses sound.tone, and are flattened alongside Bass and
// Treble whenever words or alarms play flat (FlatAlerts). Only one add-on may hold sound.tone on a
// device at a time.

// LevelSound1 is the catalog requires level for add-on tone filters (sound.tone, #927).
const LevelSound1 = "sound1"

// CapSoundTone lets an add-on shape the tone of everything the device plays, with up to
// MaxToneFilters peaking filters within ±MaxToneGainDB.
const CapSoundTone = "sound.tone"

// Ops for sound.tone (sound1).
const (
	OpToneSet   = "tone.set"
	OpToneClear = "tone.clear"
)

// Limits on the peaking filters a tone.set request may ask for (#927).
const (
	// MaxToneFilters is the most peaking filters an add-on may apply at once.
	MaxToneFilters = 5
	// MinToneFreqHz and MaxToneFreqHz bound each filter's center frequency in Hz.
	MinToneFreqHz = 40.0
	MaxToneFreqHz = 16000.0
	// MaxToneGainDB bounds each filter's gain in dB (±6 dB), in ToneGainStepDB (0.5 dB) steps.
	MaxToneGainDB  = 6.0
	ToneGainStepDB = 0.5
	// MinToneQ and MaxToneQ bound each filter's Q factor.
	MinToneQ = 0.3
	MaxToneQ = 8.0
	// ToneSetsPerSecond and ToneSetBurst bound how fast an add-on may call tone.set so its
	// frequency-response sweep cannot be flooded.
	ToneSetsPerSecond = 4
	ToneSetBurst      = 10
)

// ToneFilter is one peaking EQ filter in a tone.set request (sound1, #927).
type ToneFilter struct {
	FreqHz float64 `json:"freq_hz"`
	GainDB float64 `json:"gain_db"`
	Q      float64 `json:"q"`
}

// ToneSet is tone.set's arguments: at most MaxToneFilters peaking filters applied in order after
// Bass and Treble. An empty list sets no filters (flat).
type ToneSet struct {
	Filters []ToneFilter `json:"filters"`
}

// ValidToneFilters checks every peaking filter in filters against the sound1 bounds and step size.
// Any bad value rejects the whole list so partial settings are never applied.
func ValidToneFilters(filters []ToneFilter) error {
	if len(filters) > MaxToneFilters {
		return tooLarge("tone.set takes at most %d filters, not %d", MaxToneFilters, len(filters))
	}
	for i, f := range filters {
		if math.IsNaN(f.FreqHz) || math.IsInf(f.FreqHz, 0) || f.FreqHz < MinToneFreqHz || f.FreqHz > MaxToneFreqHz {
			return bad("filter %d freq_hz is %g to %g Hz, not %v", i, MinToneFreqHz, MaxToneFreqHz, f.FreqHz)
		}
		if math.IsNaN(f.GainDB) || math.IsInf(f.GainDB, 0) || f.GainDB < -MaxToneGainDB || f.GainDB > MaxToneGainDB {
			return bad("filter %d gain_db is -%g to +%g dB, not %v", i, MaxToneGainDB, MaxToneGainDB, f.GainDB)
		}
		// 0.5 is an exact power of two in binary floating point, so every legal 0.5 dB step in
		// [-6, +6] divides cleanly with no rounding slop.
		if steps := f.GainDB / ToneGainStepDB; steps != math.Trunc(steps) {
			return bad("filter %d gain_db is in %g dB steps, not %v", i, ToneGainStepDB, f.GainDB)
		}
		if math.IsNaN(f.Q) || math.IsInf(f.Q, 0) || f.Q < MinToneQ || f.Q > MaxToneQ {
			return bad("filter %d q is %g to %g, not %v", i, MinToneQ, MaxToneQ, f.Q)
		}
	}
	// Each filter is within MaxToneGainDB, but filters that overlap add up: five +6 dB filters at one
	// frequency would be +30 dB there, on top of the listener's own Bass and Treble, which clips and can
	// push a small speaker past what it takes. So the filters together are held to MaxToneGainDB of boost
	// at any frequency (#927). Cuts may add up: they only make it quieter.
	if peak, at := ToneBoost(filters); peak > MaxToneGainDB+toneBoostSlack {
		return bad("the filters together boost %.1f dB at %.0f Hz; at most %g dB", peak, at, MaxToneGainDB)
	}
	return nil
}

// toneBoostSlack is what the summed boost may exceed MaxToneGainDB by: the response is measured at
// toneBoostPoints frequencies, and a lone +6 dB filter measured near its center must pass.
const toneBoostSlack = 0.05

// toneBoostPoints is how many frequencies, evenly spaced on a log scale over 20 Hz to 20 kHz, the summed
// response is measured at: about 1/66 octave apart, fine enough for the narrowest filter (Q 8, about
// 1/5.5 octave wide).
const toneBoostPoints = 660

// toneRate is the sample rate the filters run at (the speaker's 48 kHz).
const toneRate = 48000.0

// ToneBoost is the most the filters together raise any frequency, in dB, and that frequency: the sum
// of each filter's response (RBJ peaking EQ, as the device runs them) measured over 20 Hz to 20 kHz.
func ToneBoost(filters []ToneFilter) (db, at float64) {
	for k := 0; k < toneBoostPoints; k++ {
		f := 20 * math.Pow(1000, float64(k)/float64(toneBoostPoints-1))
		sum := 0.0
		for _, flt := range filters {
			sum += peakingDB(flt, f)
		}
		if k == 0 || sum > db {
			db, at = sum, f
		}
	}
	return db, at
}

// peakingDB is an RBJ peaking filter's gain at frequency f, in dB.
func peakingDB(flt ToneFilter, f float64) float64 {
	if flt.GainDB == 0 {
		return 0
	}
	a := math.Pow(10, flt.GainDB/40)
	w0 := 2 * math.Pi * flt.FreqHz / toneRate
	alpha := math.Sin(w0) / (2 * flt.Q)
	b0, b1, b2 := 1+alpha*a, -2*math.Cos(w0), 1-alpha*a
	a0, a1, a2 := 1+alpha/a, -2*math.Cos(w0), 1-alpha/a
	w := 2 * math.Pi * f / toneRate
	num := complexAbs(b0, b1, b2, w)
	den := complexAbs(a0, a1, a2, w)
	return 20 * math.Log10(num/den)
}

// complexAbs is |c0 + c1 e^-jw + c2 e^-2jw|.
func complexAbs(c0, c1, c2, w float64) float64 {
	re := c0 + c1*math.Cos(w) + c2*math.Cos(2*w)
	im := -c1*math.Sin(w) - c2*math.Sin(2*w)
	return math.Hypot(re, im)
}

// SetTone sets up to MaxToneFilters peaking filters in the device's output path (sound.tone,
// sound1). Every filter is checked before sending; passing an empty or nil slice sets flat filters
// while keeping the add-on's hold until ClearTone.
func (c *Client) SetTone(ctx context.Context, filters []ToneFilter) error {
	if err := ValidToneFilters(filters); err != nil {
		return err
	}
	if filters == nil {
		filters = []ToneFilter{}
	}
	return c.Call(ctx, OpToneSet, ToneSet{Filters: filters}, nil)
}

// ClearTone clears the add-on's peaking filters and releases sound.tone (sound1).
func (c *Client) ClearTone(ctx context.Context) error {
	return c.Call(ctx, OpToneClear, None{}, nil)
}
