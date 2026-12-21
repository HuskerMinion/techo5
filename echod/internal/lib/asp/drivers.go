package asp

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// The Echo 4th gen (laser) plays through three drivers, two tweeters on opposite sides and a woofer,
// and its chain splits the source between them. Its AFE.cfg ("Hardware Definition": "Laser", 8349
// system.img, read 2026-12-20) runs, at 48 kHz in frames of 384,
//
//	"UserEQ"                : "UserEQ",                   the listener's control
//	"VolumeEQ"              : "Volume Dependent EQ",      VolEQ_10.cfg .. VolEQ_100.cfg, by volume
//	"ContentIIREQSingleton" : "ContentIIREQSingleton",    CEQ_Singleton_{Left,Right,...}.cfg per content channel
//	"MatrixMixerSingleton"  : "MatrixMixerSingleton",     five content channels to three drivers
//	"DriverIIREQ"           : "DriverIIREQ",              DEQ_{Left,Right,Woofer}.cfg, by speaker vendor
//	"MBLimiter_LR"/"_Woofer": "Multiband Limiter LR"/"Multiband Limiter Woofer"
//	"DriverFBL_LR"/"_Woofer": "Full Band Limiter LR"/"Full Band Limiter Woofer"
//	"PlaybackUpsampler", "ChannelMapper"                  to 96 kHz, drivers into slots L, R, woofer, none
//
// The matrix mixer takes each content channel (L, R, C, LFE, T) up by its input gain, puts it through
// the driver's crossover for that channel (Crossover_Singleton_{Left,Right,Woofer}.cfg, four biquads a
// channel) and sums them by its mixer gains: each tweeter its own side, the woofer everything. Then each
// driver has its output gain (the tweeters -4 dB), a delay (the tweeters 7 samples) and an inversion (the
// tweeters'). The crossovers are fourth-order Linkwitz-Riley at 1600 Hz for L and R, with a 20 Hz high
// pass on every driver. The 384-sample frame, the 96 kHz output and the four output slots are the
// Speaker pipeline's in asp.cfg.
//
// A stereo source fills L and R only. The speaker pipeline takes five channels; whether Fire OS fills C,
// LFE and T from a stereo source, by an upmix, has not been read. RoomEQ is left out:
// of its three files the free-space one is flat, and which one the unit uses is chosen by a room
// measurement that is not run here. The Crossover and NDVC stages are gain ramps of Fire OS's own volume
// and of a VoIP call, and the Woofer Audio Throttling table is not followed: nothing on this board reads
// its temperature for it yet.

// Drivers is the part of a Set that splits its source between several drivers (the Echo 4th gen's):
// which files and sections make each stage, in the order AFE.cfg lists the drivers.
type Drivers struct {
	// Content is the content EQ's file for each source channel, left and right.
	Content []string
	// Mixer is the AFE.cfg section of the matrix mixer, which names the crossover files.
	Mixer string
	// EQ is the driver EQ's file for each driver: a unit whose speaker vendor has a file of its own,
	// VENDOR_ in front of the name, gets that one.
	EQ []string
	// Role is what /proc/idme/spk_vendor_mix calls each driver, to find its vendor by.
	Role []string
	// Groups are the limiters: each pair of AFE.cfg sections runs over its drivers with one gain.
	Groups []LimiterGroup
}

// LimiterGroup is a multiband and a full-band limiter over some of the drivers.
type LimiterGroup struct {
	Drivers             []int
	Multiband, Fullband string
}

// Laser is the Echo 4th gen. Its user EQ and volume EQs are the Echo Dot 5th gen's kind (iir.go); its
// directory looks like no other set's, so the board asks for it by name (LoadSet).
var Laser = Set{
	Name: "laser",
	VolEQ: []Bucket{
		{0.1, "VolEQ_10.cfg"}, {0.2, "VolEQ_20.cfg"}, {0.3, "VolEQ_30.cfg"}, {0.4, "VolEQ_40.cfg"},
		{0.5, "VolEQ_50.cfg"}, {0.6, "VolEQ_60.cfg"}, {0.7, "VolEQ_70.cfg"}, {0.8, "VolEQ_80.cfg"},
		{0.9, "VolEQ_90.cfg"}, {1.0, "VolEQ_100.cfg"},
	},
	Limits:         "AFE.cfg",
	UserEQ:         "UserEQ.cfg",
	VendorDynamics: true,
	// As the Echo Dot 5th gen's, whose library this is a later build of; not read out of this unit's.
	FlatAlerts: true,
	Drivers: &Drivers{
		Content: []string{"CEQ_Singleton_Left.cfg", "CEQ_Singleton_Right.cfg"},
		Mixer:   "MatrixMixerSingleton",
		EQ:      []string{"DEQ_Left.cfg", "DEQ_Right.cfg", "DEQ_Woofer.cfg"},
		Role:    []string{"TWEETER", "TWEETER", "WOOFER"},
		Groups: []LimiterGroup{
			{Drivers: []int{0, 1}, Multiband: "Multiband Limiter LR", Fullband: "Full Band Limiter LR"},
			{Drivers: []int{2}, Multiband: "Multiband Limiter Woofer", Fullband: "Full Band Limiter Woofer"},
		},
	},
}

// laserMixer is the Echo 4th gen's matrix mixer for a stereo source with the crossovers its files
// design, for a unit whose tuning is missing or switched off: the tweeters must not get the whole
// band. Fc and Q are the design's parameters, not the vendor's coefficients. Nothing limits it, so it
// stays within full scale where the tuning's mixer relies on its limiters: no input gain (the tuning has
// some), the woofer half of each side rather than both whole, and 1 dB under for its low pass, which
// overshoots by up to 12% when a full-scale tone starts.
var laserMixer = mixerSpec{
	Inputs: 2, Outputs: 3,
	InputDB: []float64{0, 0},
	Gains:   [][]float64{{1, 0}, {0, 1}, {0.5, 0.5}},
	// Each driver's crossover for each source channel.
	sections: [][][]passDef{
		{{{high: true, fc: 1600, q: 0.707}, {high: true, fc: 1600, q: 0.707}, {high: true, fc: 20, q: 0.707}}, nil},
		{nil, {{high: true, fc: 1600, q: 0.707}, {high: true, fc: 1600, q: 0.707}, {high: true, fc: 20, q: 0.707}}},
		{
			{{fc: 1600, q: 0.707}, {fc: 1600, q: 0.707}, {high: true, fc: 20, q: 0.707}},
			{{fc: 1600, q: 0.707}, {fc: 1600, q: 0.707}, {high: true, fc: 20, q: 0.707}},
		},
	},
	OutputDB: []float64{-4, -4, -1},
	Delays:   []int{7, 7, 0},
	Invert:   []bool{true, true, false},
}

// mixerSpec is a matrix mixer section of AFE.cfg, and the crossovers its files design (sections, by
// driver and content channel).
type mixerSpec struct {
	Inputs     int         `json:"num_input_channels"`
	Outputs    int         `json:"num_output_channels"`
	InputDB    []float64   `json:"InputGains"`
	Crossovers []string    `json:"Crossovers"`
	Gains      [][]float64 `json:"MixerGains"`
	OutputDB   []float64   `json:"OutputGains"`
	Delays     []int       `json:"OutputDelays"`
	Invert     []bool      `json:"OutputInvert"`

	sections [][][]passDef
}

// passDef is one crossover section: a second-order high or low pass.
type passDef struct {
	high  bool
	fc, q float64
}

// maxDriverDelay is the most a driver may be delayed by, in samples: 10 ms. The file's are 7.
const maxDriverDelay = Rate / 100

// readMixer reads the matrix mixer section called name out of afe, and the crossover files it names
// out of dir.
func readMixer(dir, afe, name string, drivers int) (mixerSpec, error) {
	raw, err := os.ReadFile(afe)
	if err != nil {
		return mixerSpec{}, err
	}
	sec, err := section(stripComments(raw), name)
	if err != nil {
		return mixerSpec{}, fmt.Errorf("%s: %w", afe, err)
	}
	var m mixerSpec
	if err := json.Unmarshal(sec, &m); err != nil {
		return mixerSpec{}, fmt.Errorf("%s: %q: %w", afe, name, err)
	}
	// Two content channels are all a stereo source fills: the file has to have them, and a driver for
	// each of the board's.
	if m.Inputs < 2 || m.Outputs != drivers || len(m.InputDB) != m.Inputs || len(m.Crossovers) != drivers ||
		len(m.Gains) != drivers || len(m.OutputDB) != drivers || len(m.Delays) != drivers || len(m.Invert) != drivers {
		return mixerSpec{}, fmt.Errorf("%s: %q is not %d drivers of at least two channels", afe, name, drivers)
	}
	for c, g := range m.InputDB {
		if g > 12 {
			return mixerSpec{}, fmt.Errorf("%s: %q: input %d at %g dB", afe, name, c+1, g)
		}
	}
	for d := range drivers {
		if len(m.Gains[d]) != m.Inputs || m.Delays[d] < 0 || m.Delays[d] > maxDriverDelay || m.OutputDB[d] > 12 ||
			slices.ContainsFunc(m.Gains[d], func(g float64) bool { return math.Abs(g) > 4 }) {
			return mixerSpec{}, fmt.Errorf("%s: %q: driver %d has gains %v, delay %d, output %g dB", afe, name,
				d+1, m.Gains[d], m.Delays[d], m.OutputDB[d])
		}
		if strings.ContainsAny(m.Crossovers[d], `/\`) {
			return mixerSpec{}, fmt.Errorf("%s: %q names %q", afe, name, m.Crossovers[d])
		}
		x, err := readCrossoverFile(filepath.Join(dir, m.Crossovers[d]), m.Inputs)
		if err != nil {
			return mixerSpec{}, err
		}
		m.sections = append(m.sections, x)
	}
	return m, nil
}

// readCrossoverFile parses a crossover file: four biquad definitions for each content channel, of
// which this chain uses the high and low passes and skips BYPASS. Any other type in a crossover is a
// design this does not know, and the tuning is refused rather than played with a hole in it.
func readCrossoverFile(path string, inputs int) ([][]passDef, error) {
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
		} `json:"Biquad Definitions"`
	}
	if err := json.Unmarshal([]byte(trailingComma.ReplaceAllString(string(stripComments(raw)), "$1")), &f); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if f.Bypass {
		// A bypassed crossover puts the whole band on a tweeter.
		return nil, fmt.Errorf("%s: the crossover asks to be bypassed", path)
	}
	if len(f.Defs) != 4*inputs {
		return nil, fmt.Errorf("%s: %d biquads, not four for each of %d channels", path, len(f.Defs), inputs)
	}
	out := make([][]passDef, inputs)
	for i, d := range f.Defs {
		var p passDef
		switch d.Type {
		case "BYPASS":
			continue
		case "HIGH_PASS":
			p.high = true
		case "LOW_PASS":
		default:
			return nil, fmt.Errorf("%s: biquad %d is a %s", path, i+1, d.Type)
		}
		if d.Fc <= 0 || d.Fc >= Rate/2 || d.Q <= 0 {
			return nil, fmt.Errorf("%s: biquad %d at %g Hz, Q %g", path, i+1, d.Fc, d.Q)
		}
		p.fc, p.q = d.Fc, d.Q
		out[i/4] = append(out[i/4], p)
	}
	return out, nil
}

// newPass is the RBJ cookbook's second-order low or high pass. The vendor's design has not been read; at
// the files' Q of 0.707 it is the Butterworth section, which the cookbook and every other design agree on.
func newPass(p passDef, rate int) *biquad {
	w := 2 * math.Pi * p.fc / float64(rate)
	cw, sw := math.Cos(w), math.Sin(w)
	al := sw / (2 * p.q)
	a0 := 1 + al
	f := &biquad{a1: -2 * cw / a0, a2: (1 - al) / a0}
	if p.high {
		f.b0 = (1 + cw) / 2 / a0
		f.b1 = -(1 + cw) / a0
	} else {
		f.b0 = (1 - cw) / 2 / a0
		f.b1 = (1 - cw) / a0
	}
	f.b2 = f.b0
	return f
}

// readVendorMix is /proc/idme/spk_vendor_mix as each driver's vendor by its role: "Tweeter:GGEC;
// Woofer:GGEC" on the Echo 4th gen.
func readVendorMix() map[string]string {
	b, err := os.ReadFile(SpeakerVendorMix)
	if err != nil {
		return nil
	}
	out := map[string]string{}
	s := strings.ToUpper(strings.TrimSpace(strings.TrimRight(string(b), "\x00")))
	for part := range strings.SplitSeq(s, ";") {
		if role, v, ok := strings.Cut(strings.TrimSpace(part), ":"); ok {
			out[strings.TrimSpace(role)] = strings.TrimSpace(v)
		}
	}
	return out
}

// loadDrivers reads a set with Drivers: the volume EQs, the content EQs, the mixer and its crossovers,
// each driver's EQ by its vendor, and each group's limiters.
func (t *Tuning) loadDrivers(dir string) error {
	d := t.set.Drivers
	if len(d.Content) != 2 || len(d.EQ) == 0 || len(d.Role) != len(d.EQ) || len(d.Groups) == 0 {
		return fmt.Errorf("asp: the %s set's drivers are not described", t.set.Name)
	}
	for _, e := range t.set.VolEQ {
		v, err := readIIR(filepath.Join(dir, e.Name))
		if err != nil {
			return err
		}
		if len(t.volEQ) > 0 && len(v) != len(t.volEQ[0]) {
			return fmt.Errorf("asp: %s has %d biquads, %s %d", e.Name, len(v), t.set.VolEQ[0].Name, len(t.volEQ[0]))
		}
		t.volEQ = append(t.volEQ, v)
	}
	if len(t.volEQ) == 0 {
		return fmt.Errorf("asp: the %s set has no volume EQ", t.set.Name)
	}
	for _, name := range d.Content {
		c, err := readIIR(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		t.content = append(t.content, c)
	}

	afe := filepath.Join(dir, t.set.Limits)
	m, err := readMixer(dir, afe, d.Mixer, len(d.EQ))
	if err != nil {
		return err
	}
	t.mixer = m

	mix := readVendorMix()
	whole, _ := readSpeakerVendor()
	for i, name := range d.EQ {
		v := mix[d.Role[i]]
		if v == "" {
			v = whole
		}
		if v != "" && !strings.ContainsAny(v, `/\.`) {
			if _, err := os.Stat(filepath.Join(dir, v+"_"+name)); err == nil {
				name = v + "_" + name
			}
		}
		s, err := readIIR(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		t.driverEQ = append(t.driverEQ, s)
		t.driverFiles = append(t.driverFiles, name)
	}

	seen := make([]bool, len(d.EQ))
	for _, g := range d.Groups {
		for _, i := range g.Drivers {
			if i < 0 || i >= len(seen) || seen[i] {
				return fmt.Errorf("asp: the %s set's limiters cover driver %d twice or not at all", t.set.Name, i+1)
			}
			seen[i] = true
		}
		l, err := readLimitsNamed(afe, g.Multiband, g.Fullband, true)
		if err != nil {
			return err
		}
		if l.Fullband.Excursion {
			return fmt.Errorf("asp: %s: %q asks for an excursion limiter, which this chain does not run", afe, g.Fullband)
		}
		t.groupLimits = append(t.groupLimits, l)
	}
	for i, s := range seen {
		if !s {
			// A driver no limiter holds would take the EQ's lift at full scale.
			return fmt.Errorf("asp: the %s set has no limiter for driver %d", t.set.Name, i+1)
		}
	}
	return nil
}

// DriverCount is how many drivers the tuning splits its source between, 0 for a set that does not.
func (t *Tuning) DriverCount() int {
	if t.set.Drivers == nil {
		return 0
	}
	return len(t.set.Drivers.EQ)
}

// Split is a tuning that splits a stereo source between drivers (Drivers): the content stage on each
// source channel, the matrix mixer, each driver's EQ and its group's limiters. It belongs to whoever is
// playing and is not safe for concurrent use.
type Split struct {
	lanes  []*Chain // the content stage: the listener's control, the volume EQ and the content EQ
	mix    *driverMix
	eq     []cascade
	groups []splitGroup
	block  int
	late   int
}

type splitGroup struct {
	drivers []int
	dyn     *blockDyn
	view    [][]float32
}

// Split builds the processing state for a stream of the given block size.
func (t *Tuning) Split(block int) (*Split, error) {
	if t.set.Drivers == nil {
		return nil, fmt.Errorf("asp: the %s tuning has one driver", t.set.Name)
	}
	if block <= 0 {
		return nil, fmt.Errorf("asp: a block is %d samples", block)
	}
	top := len(t.volEQ) - 1
	s := &Split{block: block}
	for _, c := range t.content {
		s.lanes = append(s.lanes, &Chain{
			tuning: t,
			tone:   t.newTone(),
			volEQ:  newCascade(t.volEQ[top]),
			bucket: top,
			driver: newCascade(c),
			trim:   1,
			block:  block,
		})
	}
	for _, e := range t.driverEQ {
		s.eq = append(s.eq, newCascade(e))
	}
	// The groups' limiters may look ahead by different amounts: the drivers of the quicker ones are
	// held back by the difference, so every driver comes out at the same time.
	extra := make([]int, len(t.driverEQ))
	for i, g := range t.set.Drivers.Groups {
		dyn := newBlockDyn(t.groupLimits[i], Rate, len(g.Drivers), block)
		s.groups = append(s.groups, splitGroup{drivers: g.Drivers, dyn: dyn, view: make([][]float32, len(g.Drivers))})
		s.late = max(s.late, dyn.delay(block))
	}
	for _, g := range s.groups {
		for _, d := range g.drivers {
			extra[d] = s.late - g.dyn.delay(block)
		}
	}
	s.mix = newDriverMix(t.mixer, extra, block)
	return s, nil
}

// NewLaserCrossover is the Echo 4th gen's split without its tuning: the matrix mixer's crossovers,
// gains, delays and inversions alone, for a unit whose tuning files are missing or switched off, so
// the tweeters still get only what is theirs.
func NewLaserCrossover(block int) *Split {
	return &Split{block: block, mix: newDriverMix(laserMixer, nil, block)}
}

// Drivers is how many drivers Process fills.
func (s *Split) Drivers() int { return len(s.mix.out) }

// Delay is how many samples late the drivers come out: the limiters' look-ahead and re-framing. The
// mixer's own delays are part of the tuning's sound and are not counted.
func (s *Split) Delay() int { return s.late }

// Process runs one block: src is the left and right source channels, each the block long, which the
// content stage changes in place; dst gets each driver.
func (s *Split) Process(src, dst [][]float32) error {
	if len(src) != 2 || len(dst) != len(s.mix.out) {
		return errors.New("asp: a split takes two channels and fills one per driver")
	}
	for i, c := range s.lanes {
		c.front(src[i])
	}
	s.mix.process(src, dst)
	for d, e := range s.eq {
		e.process(dst[d])
	}
	for _, g := range s.groups {
		for k, d := range g.drivers {
			g.view[k] = dst[d]
		}
		g.dyn.processN(g.view)
	}
	return nil
}

// Volume tells the content stage what fraction of full volume is playing (Chain.Volume).
func (s *Split) Volume(of float64) {
	for _, c := range s.lanes {
		c.Volume(of)
	}
	for _, g := range s.groups {
		if len(s.lanes) > 0 {
			g.dyn.volume(s.lanes[0].bucket)
		}
	}
}

// Throttle tells the limiters how hot the unit is (Chain.Throttle); this set's own table is not followed
// (Laser), so nothing changes.
func (s *Split) Throttle(state int) {
	for _, g := range s.groups {
		g.dyn.throttle(state)
	}
}

// SetTone sets the listener's control on both source channels (Chain.SetTone).
func (s *Split) SetTone(t Tone) {
	for _, c := range s.lanes {
		c.SetTone(t)
	}
}

// Reset starts every filter, delay and limiter again.
func (s *Split) Reset() {
	// A lane runs only the content stage (front): it has no compressor of its own to reset.
	for _, c := range s.lanes {
		c.resetFront()
	}
	s.mix.reset()
	for _, e := range s.eq {
		e.reset()
	}
	for _, g := range s.groups {
		g.dyn.reset()
	}
}

// driverMix is a matrix mixer at work: each driver's crossover for each source channel, and the gains,
// delays and inversions.
type driverMix struct {
	in    []float32   // each source channel's input gain
	xo    [][]cascade // by driver and source channel; nil where the mixer gain is zero
	gain  [][]float32 // by driver and source channel
	out   []float32   // each driver's output gain, negative where it is inverted
	delay []*sampleDelay
	work  []float32
}

func newDriverMix(m mixerSpec, extra []int, block int) *driverMix {
	x := &driverMix{work: make([]float32, block)}
	for c := range 2 {
		x.in = append(x.in, float32(dbToLinear(m.InputDB[c])))
	}
	for d := range m.Outputs {
		var xo []cascade
		var gain []float32
		for c := range 2 {
			g := m.Gains[d][c]
			gain = append(gain, float32(g))
			if g == 0 {
				xo = append(xo, nil)
				continue
			}
			f := cascade{} // not nil: a channel whose sections are all BYPASS passes through
			for _, p := range m.sections[d][c] {
				f = append(f, newPass(p, Rate))
			}
			xo = append(xo, f)
		}
		x.xo, x.gain = append(x.xo, xo), append(x.gain, gain)
		k := float32(dbToLinear(m.OutputDB[d]))
		if m.Invert[d] {
			k = -k
		}
		x.out = append(x.out, k)
		n := m.Delays[d]
		if d < len(extra) {
			n += extra[d]
		}
		x.delay = append(x.delay, newSampleDelay(n))
	}
	return x
}

func (x *driverMix) process(src, dst [][]float32) {
	for d, out := range dst {
		clear(out)
		for c, f := range x.xo[d] {
			if f == nil {
				continue
			}
			w := x.work[:len(src[c])]
			k := x.in[c]
			for i, v := range src[c] {
				w[i] = v * k
			}
			f.process(w)
			g := x.gain[d][c]
			for i, v := range w {
				out[i] += g * v
			}
		}
		k := x.out[d]
		for i := range out {
			out[i] *= k
		}
		x.delay[d].process(out)
	}
}

func (x *driverMix) reset() {
	for _, fs := range x.xo {
		for _, f := range fs {
			f.reset()
		}
	}
	for _, d := range x.delay {
		d.reset()
	}
}

// sampleDelay holds a stream back by a fixed number of samples.
type sampleDelay struct {
	hist []float32
	tmp  []float32
}

func newSampleDelay(n int) *sampleDelay { return &sampleDelay{hist: make([]float32, n)} }

func (d *sampleDelay) process(x []float32) {
	n := len(d.hist)
	if n == 0 {
		return
	}
	d.tmp = append(append(d.tmp[:0], d.hist...), x...)
	copy(x, d.tmp[:len(x)])
	copy(d.hist, d.tmp[len(x):])
}

func (d *sampleDelay) reset() { clear(d.hist) }
