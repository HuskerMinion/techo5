//go:build octave

package asp

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
)

// Echo Studio (octave) multiway speaker DSP.
//
// The Studio is a five-driver three-way system (a down-firing 5.25" woofer, a
// front 1" tweeter, and three 2" mids: left side, right side, top up-firing)
// behind a CS42526 six-channel DAC. Fire OS renders a stereo program into those
// feeds through a per-driver crossover, a per-driver voicing EQ (DEQ), a shared
// global EQ, and small inter-driver alignment delays.
//
// Those filters are the vendor's and are not ours to ship, so — as the Echo 4th
// gen's are (drivers.go) — they are read off the unit's own files at run time
// (LoadOctaveSplit), from the /store or /vendor audio-algorithms directory:
//
//	Crossover_Singleton_<driver>.cfg   "Biquad Definitions": {FilterType, Fc, Q, GaindB}
//	DEQ_<driver>.cfg                   "Coefficients": raw biquads, and the driver's delay
//	GlobalEQ.cfg                       one shelf, applied to every driver
//
// What this file carries is ours, not the vendor's: the stereo-to-five routing
// and the channel map (the playback order verified by ear on the device — ch0
// woofer, ch1 tweeter, ch2 mid-right, ch3 mid-top, ch4 mid-left, ch5 unused), and
// a conservative safety limiter. NewOctaveCrossover is the bare crossover for a
// unit whose files are missing — design parameters, no vendor voicing, like
// NewLaserCrossover.
//
// Safety: the voicing EQ lifts the woofer well past full scale at its sub-bass
// peak, so each driver carries a look-ahead peak limiter (the existing blockDyn)
// held to a conservative dBFS ceiling of our own — the woofer lowest — so the top
// of the volume range cannot drive a driver past its ceiling. These are our own
// numbers, not Amazon's v_maxsafe voltages or its multiband/excursion model.

// OctaveDrivers is the Studio's driver count.
const OctaveDrivers = 5

// Our own conservative per-driver safety ceilings, in dBFS. The woofer is held
// lowest because a sustained full-volume low tone is what can damage it.
const (
	octaveWooferCeilDB = -6.0
	octaveOtherCeilDB  = -3.0
)

// srcSel is which input a driver's routing row takes.
type srcSel int

const (
	srcMono  srcSel = iota // (L+R)/2
	srcLeft                // L
	srcRight               // R
)

// octaveDriver describes each driver without any coefficients: the file stem its
// crossover and DEQ are read from, the card channel it plays on, and the (clean-
// room) stereo routing. The order is the verified playback-channel order; the
// woofer (card channel 0) is held to the lower limiter ceiling.
var octaveDriver = []struct {
	name  string
	outCh int
	src   srcSel
}{
	{"Woofer", 0, srcMono},
	{"Tweeter", 1, srcMono},
	{"MidRight", 2, srcRight},
	{"MidTop", 3, srcMono},
	{"MidLeft", 4, srcLeft},
}

// octaveDriverSpec is one driver's routing plus its filter chain: the crossover ++
// DEQ ++ global-EQ sections in series, and the alignment delay. The sections and
// the delay come from the device; the routing and channel are ours.
type octaveDriverSpec struct {
	name  string
	outCh int
	delay int
	src   srcSel
	sect  []iirSection
}

// octaveBiquad is the RBJ cookbook biquad for one crossover or global-EQ
// definition, at Rate — the standard Audio EQ Cookbook translation, public, fed
// the device's Fc/Q/gain. ALL_PASS keeps a flat magnitude but applies the phase
// shift the crossover relies on where two drivers meet; BYPASS is an identity
// section the cascade passes through untouched.
func octaveBiquad(ftype string, fc, q, gainDB float64) (iirSection, error) {
	t := strings.TrimSuffix(strings.ToUpper(ftype), "_CB")
	if t == "BYPASS" {
		return iirSection{b0: 1}, nil
	}
	if fc <= 0 || fc >= Rate/2 {
		return iirSection{}, fmt.Errorf("%s at %g Hz", ftype, fc)
	}
	if q <= 0 {
		return iirSection{}, fmt.Errorf("%s has Q %g", ftype, q)
	}
	w := 2 * math.Pi * fc / Rate
	cw, sw := math.Cos(w), math.Sin(w)
	al := sw / (2 * q)
	a := math.Pow(10, gainDB/40)
	var b0, b1, b2, a0, a1, a2 float64
	switch t {
	case "LOW_PASS":
		b0, b1, b2 = (1-cw)/2, 1-cw, (1-cw)/2
		a0, a1, a2 = 1+al, -2*cw, 1-al
	case "HIGH_PASS":
		b0, b1, b2 = (1+cw)/2, -(1 + cw), (1+cw)/2
		a0, a1, a2 = 1+al, -2*cw, 1-al
	case "BAND_PASS":
		b0, b1, b2 = al, 0, -al
		a0, a1, a2 = 1+al, -2*cw, 1-al
	case "NOTCH":
		b0, b1, b2 = 1, -2*cw, 1
		a0, a1, a2 = 1+al, -2*cw, 1-al
	case "ALL_PASS":
		b0, b1, b2 = 1-al, -2*cw, 1+al
		a0, a1, a2 = 1+al, -2*cw, 1-al
	case "PEAK", "PEAKING":
		b0, b1, b2 = 1+al*a, -2*cw, 1-al*a
		a0, a1, a2 = 1+al/a, -2*cw, 1-al/a
	case "LOW_SHELF":
		ta := 2 * math.Sqrt(a) * al
		b0 = a * ((a + 1) - (a-1)*cw + ta)
		b1 = 2 * a * ((a - 1) - (a+1)*cw)
		b2 = a * ((a + 1) - (a-1)*cw - ta)
		a0 = (a + 1) + (a-1)*cw + ta
		a1 = -2 * ((a - 1) + (a+1)*cw)
		a2 = (a + 1) + (a-1)*cw - ta
	case "HIGH_SHELF":
		ta := 2 * math.Sqrt(a) * al
		b0 = a * ((a + 1) + (a-1)*cw + ta)
		b1 = -2 * a * ((a - 1) + (a+1)*cw)
		b2 = a * ((a + 1) + (a-1)*cw - ta)
		a0 = (a + 1) - (a-1)*cw + ta
		a1 = 2 * ((a - 1) - (a+1)*cw)
		a2 = (a + 1) - (a-1)*cw - ta
	default:
		return iirSection{}, fmt.Errorf("unknown filter type %q", ftype)
	}
	return iirSection{a1: a1 / a0, a2: a2 / a0, b0: b0 / a0, b1: b1 / a0, b2: b2 / a0}, nil
}

// readOctaveDefs reads a "Biquad Definitions" file — a Crossover_Singleton_* or
// GlobalEQ.cfg — and returns its cascade. A file that asks to be bypassed, or
// names a filter type this chain does not know, is refused rather than played
// with a hole in it.
func readOctaveDefs(path string) ([]iirSection, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var f struct {
		Bypass bool `json:"Bypass"`
		Defs   []struct {
			Type string  `json:"FilterType"`
			Fc   float64 `json:"Fc"`
			Q    float64 `json:"Q"`
			Gain float64 `json:"GaindB"`
		} `json:"Biquad Definitions"`
	}
	clean := trailingComma.ReplaceAllString(string(stripComments(raw)), "$1")
	if err := json.Unmarshal([]byte(clean), &f); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if f.Bypass {
		return nil, fmt.Errorf("%s: asks to be bypassed", path)
	}
	if len(f.Defs) == 0 {
		return nil, fmt.Errorf("%s: no biquad definitions", path)
	}
	out := make([]iirSection, 0, len(f.Defs))
	for i, d := range f.Defs {
		s, err := octaveBiquad(d.Type, d.Fc, d.Q, d.Gain)
		if err != nil {
			return nil, fmt.Errorf("%s: biquad %d: %w", path, i+1, err)
		}
		out = append(out, s)
	}
	return out, nil
}

// readOctaveDEQ reads a driver's DEQ_<driver>.cfg: its raw biquad coefficients
// (via readIIR, the shared reader the Echo 4th gen uses for its own DEQ) and its
// integer alignment delay ("Phase Compensation Integer Delay").
func readOctaveDEQ(path string) ([]iirSection, int, error) {
	sect, err := readIIR(path)
	if err != nil {
		return nil, 0, err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, 0, err
	}
	var f struct {
		Delay int `json:"Phase Compensation Integer Delay"`
	}
	clean := trailingComma.ReplaceAllString(string(stripComments(raw)), "$1")
	if err := json.Unmarshal([]byte(clean), &f); err != nil {
		return nil, 0, fmt.Errorf("%s: %w", path, err)
	}
	if f.Delay < 0 || f.Delay > maxDriverDelay {
		return nil, 0, fmt.Errorf("%s: delay %d samples out of range", path, f.Delay)
	}
	return sect, f.Delay, nil
}

// loadOctaveSpecs reads every driver's crossover and DEQ, and the shared global
// EQ, from dir, and builds the five driver chains. No coefficient is baked in;
// all are read from dir. The chain order (crossover ++ DEQ ++ global) and the
// channel map match the reconstruction verified on the device.
func loadOctaveSpecs(dir string) ([]octaveDriverSpec, error) {
	geq, err := readOctaveDefs(filepath.Join(dir, "GlobalEQ.cfg"))
	if err != nil {
		return nil, err
	}
	specs := make([]octaveDriverSpec, 0, len(octaveDriver))
	for _, d := range octaveDriver {
		xo, err := readOctaveDefs(filepath.Join(dir, "Crossover_Singleton_"+d.name+".cfg"))
		if err != nil {
			return nil, err
		}
		deq, delay, err := readOctaveDEQ(filepath.Join(dir, "DEQ_"+d.name+".cfg"))
		if err != nil {
			return nil, err
		}
		sect := make([]iirSection, 0, len(xo)+len(deq)+len(geq))
		sect = append(sect, xo...)
		sect = append(sect, deq...)
		sect = append(sect, geq...)
		specs = append(specs, octaveDriverSpec{name: d.name, outCh: d.outCh, delay: delay, src: d.src, sect: sect})
	}
	return specs, nil
}

// octaveMixerSpec is our own stereo-to-five routing and per-driver alignment
// delay — the crossover lives in each driver's EQ, so the mixer carries no
// crossover sections. The side mids take L and R; the woofer, tweeter and top mid
// take the mono sum.
func octaveMixerSpec(specs []octaveDriverSpec) mixerSpec {
	m := mixerSpec{Inputs: 2, Outputs: len(specs), InputDB: []float64{0, 0}}
	for _, s := range specs {
		g := []float64{0.5, 0.5}
		switch s.src {
		case srcLeft:
			g = []float64{1, 0}
		case srcRight:
			g = []float64{0, 1}
		}
		m.Gains = append(m.Gains, g)
		m.OutputDB = append(m.OutputDB, 0)
		m.Delays = append(m.Delays, s.delay)
		m.Invert = append(m.Invert, false)
		m.sections = append(m.sections, [][]passDef{nil, nil}) // routing only; no crossover in the mix
	}
	return m
}

// octaveLimits is our own conservative per-driver safety limiter: a single-band
// look-ahead peak limiter at the driver's ceiling, with a full-band catch just
// under clip. Deliberately simpler than Amazon's multiband/excursion model.
func octaveLimits(ceilDB float64) limits {
	var l limits
	l.Multiband.NumBands = 1
	l.Multiband.ThresholdDB = []float64{ceilDB}
	l.Multiband.ReleaseMs = []float64{150}
	l.Multiband.LookAheadMs = 4
	l.Fullband.ThresholdDB = -0.5
	l.Fullband.ReleaseMs = 50
	l.Fullband.LookAheadMs = 2
	return l
}

// newOctaveSplit assembles the five-driver split from driver specs: our routing/
// delay mixer, each driver's filter cascade, and a safety limiter per driver (the
// woofer, card channel 0, held lowest).
func newOctaveSplit(specs []octaveDriverSpec, block int) *Split {
	s := &Split{block: block, mix: newDriverMix(octaveMixerSpec(specs), nil, block)}
	for _, spec := range specs {
		s.eq = append(s.eq, newCascade(spec.sect))
	}
	for d := range specs {
		ceil := octaveOtherCeilDB
		if specs[d].outCh == 0 { // the woofer
			ceil = octaveWooferCeilDB
		}
		dyn := newBlockDyn(octaveLimits(ceil), Rate, 1, block)
		s.groups = append(s.groups, splitGroup{drivers: []int{d}, dyn: dyn, view: make([][]float32, 1)})
		s.late = max(s.late, dyn.delay(block))
	}
	return s
}

// LoadOctaveSplit reads the Studio's speaker tuning from the first of dirs that
// holds it and builds the voiced five-driver split, returning the directory it
// loaded from. It is how the board adopts the vendor voicing at run time without
// shipping it.
func LoadOctaveSplit(dirs []string, block int) (*Split, string, error) {
	var errs []error
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		specs, err := loadOctaveSpecs(dir)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		return newOctaveSplit(specs, block), dir, nil
	}
	if len(errs) == 0 {
		return nil, "", errors.New("asp: no octave tuning directories given")
	}
	return nil, "", errors.Join(errs...)
}

// octaveDesignSpecs is the bare crossover, no vendor voicing: a fourth-order
// Linkwitz-Riley split at the measured crossover points (the woofer below ~400 Hz,
// the mids ~400-2400 Hz, the tweeter above ~2400 Hz) with a 20 Hz subsonic high
// pass, from design parameters (Fc, Q), not the vendor's coefficients — so a unit
// whose files are missing still keeps the tweeter and mids off the bass.
func octaveDesignSpecs() []octaveDriverSpec {
	lp := func(fc float64) iirSection { s, _ := octaveBiquad("LOW_PASS", fc, math.Sqrt2/2, 0); return s }
	hp := func(fc float64) iirSection { s, _ := octaveBiquad("HIGH_PASS", fc, math.Sqrt2/2, 0); return s }
	lr := func(s iirSection) []iirSection { return []iirSection{s, s} } // two 2nd-order = 4th-order LR
	const (
		wooferMid = 400.0
		midTweet  = 2400.0
		subsonic  = 20.0
	)
	sub := hp(subsonic)
	specs := make([]octaveDriverSpec, len(octaveDriver))
	for i, d := range octaveDriver {
		var sect []iirSection
		switch d.name {
		case "Woofer":
			sect = append(lr(lp(wooferMid)), sub)
		case "Tweeter":
			sect = lr(hp(midTweet))
		default: // the mids
			sect = append(lr(hp(wooferMid)), lr(lp(midTweet))...)
			sect = append(sect, sub)
		}
		specs[i] = octaveDriverSpec{name: d.name, outCh: d.outCh, src: d.src, sect: sect}
	}
	return specs
}

// NewOctaveCrossover is the Studio's bare crossover for playing without the vendor
// voicing (its files missing or refused): the routing and a design Linkwitz-Riley
// split, no DEQ and no global EQ, with the safety limiter still in front of each
// driver. Like NewLaserCrossover.
func NewOctaveCrossover(block int) *Split {
	return newOctaveSplit(octaveDesignSpecs(), block)
}
