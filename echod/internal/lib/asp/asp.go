// Package asp applies the speaker tuning the vendor's audio signal processing applies.
//
// A 1024-tap FIR carries the tuning: relative to 500 Hz it lifts 125-400 Hz by up to 27 dB and cuts
// 2-3 kHz by about 11 dB. A four-band compressor and limiter follows, and it is not optional — a
// 27 dB shelf at 160 Hz is only survivable because the band below 115 Hz is crushed 20:1 before it
// reaches the driver.
//
// The coefficients are the vendor's and are not ours to ship, so they are read off the device.
package asp

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
)

// StoreVendorDir is where TECHO5 keeps the unit's copy of the tuning in the store, so nothing
// reads the vendor partition at run time.
const StoreVendorDir = "/store/vendor/etc/audio-algorithms"

// VendorDir is where the tuning lives on the vendor partition, kept as a fallback when the store
// does not hold a copy yet.
const VendorDir = "/vendor/etc/audio-algorithms"

// Rate is the rate the tuning was designed at, which is also the only rate the playback codec takes.
const Rate = 48000

// The filter lengths the tunings use. A file of any other length is a tuning we do not know.
const (
	tapsRadar = 2048 // Echo 2nd gen and Echo Dot 3rd gen
	tapsLong  = 1024 // Dot and Show
	tapsShort = 512  // Spot
)

// A Set is one firmware's tuning: the volume-dependent EQ files with the volume each reaches up to,
// and the compressor that sits under them. Each device's AFE.cfg names its own, and they are not the
// same design — the Dot's six files are one filter at six gains, while the Show's four are four
// different shapes, because there the quieter buckets carry more bass and treble rather than less of
// everything. One filter per bucket covers both, so that is what is loaded.
type Set struct {
	Name string
	EQ   []Bucket
	MBCL string

	// Taps is how long each filter is, which is not the same on every device.
	Taps int

	// PEQ is the parametric EQ's file, where the chain has one between the FIR and the compressor,
	// and TrimDB the fixed gain after the compressor's limiter ("OutputTrim"). Only the Echo 2nd gen
	// has either.
	PEQ    string
	TrimDB float64

	// IIR is the driver EQ's file where the chain is IIR rather than FIR (the Echo Dot 5th gen, iir.go):
	// then VolEQ are its volume-dependent EQs, Limits the AFE.cfg its limiters are read from, and EQ,
	// MBCL and Taps are unused.
	IIR    string
	VolEQ  []Bucket
	Limits string

	// FadeFrames and FadeFrame are the cross-fade the vendor's chain plays on a change of filter:
	// FadeFrames steps of FadeFrame samples each (fir.go). Zero switches at once. Read out of the
	// vendor's library for the Echo 2nd gen; the other sets keep switching at once until theirs is.
	FadeFrames, FadeFrame int

	// VendorDynamics runs the compressor and limiters as the vendor's library does (vendordyn.go),
	// rather than mbcl.go's: established for the Echo 2nd gen and the Echo Spot.
	VendorDynamics bool

	// UserEQ is the file of the listener's own EQ as the vendor's chain runs it (usereq.go), where it
	// is established; the other sets keep TECHO5's own shelves (tone.go).
	UserEQ string

	// FlatAlerts is a set whose vendor chain sets the listener's control flat while speech or an alarm
	// plays (the Echo Dot 5th gen's).
	FlatAlerts bool

	// MixAfter is a set whose vendor chain runs the stereo source through the tuning as two linked
	// channels and only then mixes them for a single driver (the Echo Dot 5th gen's ChannelMapper:
	// 0.5 L + 0.5 R after the limiters), so wide stereo is held down by its louder side. Elsewhere a
	// mono driver's tuning gets the mix.
	MixAfter bool

	// Drivers is a set whose chain splits the source between several drivers (drivers.go, the Echo 4th
	// gen's); nil for every other set, which plays one driver per channel.
	Drivers *Drivers
}

// Bucket is one EQ file and the fraction of full volume it reaches up to.
type Bucket struct {
	UpTo float64
	Name string
}

// The sets, from each firmware's own AFE.cfg. Dot: "Hardware Definition" → biscuit. Show: "Cronos"
// on the 2nd gen and "Checkers" on the 1st, which declare the same four files and the same
// compressor — read off both.
var (
	Dot = Set{
		Name: "dot",
		EQ: []Bucket{
			{0.5, "EQ_50.cfg"}, {0.6, "EQ_60.cfg"}, {0.7, "EQ_70.cfg"},
			{0.8, "EQ_80.cfg"}, {0.9, "EQ_90.cfg"}, {1.0, "EQ_100.cfg"},
		},
		MBCL: "MBCL.cfg",
		Taps: tapsLong,
	}

	// Show is both generations of Echo Show 5. Its MBCL is chosen by speaker power mode rather than
	// volume, and a mains-powered unit is in the top pair, which is MBCL_default.cfg. The bare
	// MBCL.cfg beside it is not referenced by AFE.cfg and has every ratio at zero — loading that one
	// because the name matches the Dot's would put the bass lift on the driver with nothing holding
	// it down.
	Show = Set{
		Name: "show",
		EQ: []Bucket{
			{0.4, "EQ_40.cfg"}, {0.6, "EQ_60.cfg"}, {0.8, "EQ_80.cfg"}, {1.0, "EQ_100.cfg"},
		},
		MBCL: "MBCL_default.cfg",
		Taps: tapsLong,
	}

	// Crown is the Echo Show 8, whose AFE.cfg calls itself "Crown". Four buckets and the same
	// compressor arrangement as the Show 5 — mains-powered lands on MBCL_default.cfg — but its own
	// files and its own boundaries, which the firmware states outright rather than leaving them to be
	// read off the file names:
	//
	//	"External Coefficients" : [ "EQ_30.cfg","EQ_50.cfg","EQ_70.cfg","EQ_100.cfg" ],
	//	"Volume Boundary"       : [ 30, 50, 70,100 ]
	//
	// Read off a unit 2026-09-22. Until this existed a Show 8 fell through to the Dot's set, because
	// it has an EQ_50.cfg and no EQ_40.cfg, and then asked for an EQ_60.cfg it does not ship: the
	// daemon reported the tuning as unavailable and played untuned.
	Crown = Set{
		Name: "crown",
		EQ: []Bucket{
			{0.3, "EQ_30.cfg"}, {0.5, "EQ_50.cfg"}, {0.7, "EQ_70.cfg"}, {1.0, "EQ_100.cfg"},
		},
		MBCL: "MBCL_default.cfg",
		Taps: tapsLong,
	}

	// Spot ("Rook") is a third design again: one filter for every volume ("Volume Boundary": [100]),
	// half the length of the others, UserEQ in front of it, and the vendor's compressor and limiters
	// chosen by speaker power mode and by whether what is playing is audio or video. A mains-powered
	// unit playing audio is MBCL_2W_Audio.cfg, which bypasses the pre-filter and puts +10 dB and +6 dB
	// of input gain on the two low bands where the Spot's FIR lifts only ~3 dB.
	Spot = Set{
		Name:           "spot",
		EQ:             []Bucket{{1.0, "EQ.cfg"}},
		MBCL:           "MBCL_2W_Audio.cfg",
		UserEQ:         "UserEQ.cfg",
		Taps:           tapsShort,
		VendorDynamics: true,
	}

	// Radar is the Echo 2nd gen, whose chain has two stages none of the others do. Its AFE.cfg's
	// Playback path, read off a unit 2026-10-16, is the volume, UserEQ, the FIR, a parametric EQ,
	// MBCL and a fixed trim:
	//
	//	"External Coefficients" : [ "EQ_50.cfg","EQ_60.cfg","EQ_70.cfg", "EQ_80.cfg","EQ_100.cfg"],
	//	"Volume Boundary"       : [50,60,70,80,100 ]
	//	"Parametric EQ":  { "External Config" : "ParametricEQ.cfg" },
	//	"MBCL":           { "External Config" : [ "MBCL.cfg" ] },
	//	"OutputTrim":     { "GaindB" : 3.0 }
	//
	// The five are loudness compensation: at 50 Hz the quietest lifts 15 dB over 1 kHz and the loudest
	// 5 dB. The directory also holds an EQ_30.cfg and an EQ_40.cfg that nothing references, and the
	// EQ_40 makes SetFor take it for a Show 5, so this set is never found by its files: the board
	// asks for it by name (LoadSet).
	Radar = Set{
		Name: "radar",
		EQ: []Bucket{
			{0.5, "EQ_50.cfg"}, {0.6, "EQ_60.cfg"}, {0.7, "EQ_70.cfg"},
			{0.8, "EQ_80.cfg"}, {1.0, "EQ_100.cfg"},
		},
		MBCL:   "MBCL.cfg",
		UserEQ: "UserEQ.cfg",
		Taps:   tapsRadar,
		PEQ:    "ParametricEQ.cfg",
		TrimDB: 3,

		// The vendor's 50 steps of its 384-sample frame: 400 ms to move between filters.
		FadeFrames:     50,
		FadeFrame:      384,
		VendorDynamics: true,
	}

	// Donut is the Echo Dot 3rd gen, the Echo 2nd gen's chain on the Dot's six buckets. Its AFE.cfg's
	// Playback path, read off unit 1's system partition 2026-10-23, is the volume, UserEQ, the FIR and
	// MBCL, with no parametric EQ and no trim:
	//
	//	"External Coefficients" : [ "EQ_50.cfg", "EQ_60.cfg", "EQ_70.cfg", "EQ_80.cfg", "EQ_90.cfg", "EQ_100.cfg"],
	//	"Volume Boundary"       : [ 50, 60, 70, 80, 90, 100 ]
	//	"MBCL": { "External Config" : ["MBCL_throttling_400mW.cfg", "MBCL_throttling_200mW.cfg",
	//	          "MBCL_throttling_100mW.cfg", "MBCL.cfg"], "Speaker Power Modes" : [-1, 1, 3, 5] }
	//
	// Its filters are the Echo 2nd gen's length, not the Dot's, and its UserEQ.cfg is the Echo 2nd gen's
	// file. Mode 5 is no thermal throttling (iir.go), so MBCL.cfg is the one that plays; the three
	// throttling files differ from it only in the full-band limiter's input, 1 to 3 dB lower. The MBC,
	// MBL and FBL LowLatency stages in the same path are the low-latency mode's and do not run with the
	// FIR. The directory looks like the Dot's to SetFor (EQ_50.cfg), so the board asks for it by name
	// (LoadSet). The compressor and limiters are the vendor library's (VendorDynamics), as on the Echo
	// 2nd gen, whose MBCL.cfg is the same format; the cross-fade between filters is not read out of the
	// Dot 3's library, so it switches at once.
	Donut = Set{
		Name: "donut",
		EQ: []Bucket{
			{0.5, "EQ_50.cfg"}, {0.6, "EQ_60.cfg"}, {0.7, "EQ_70.cfg"},
			{0.8, "EQ_80.cfg"}, {0.9, "EQ_90.cfg"}, {1.0, "EQ_100.cfg"},
		},
		MBCL:           "MBCL.cfg",
		UserEQ:         "UserEQ.cfg",
		Taps:           tapsRadar,
		VendorDynamics: true,
	}

	// Lidar is the Echo Plus 2nd gen: the Echo 2nd gen's chain on three buckets. Its AFE.cfg's Playback
	// path ("Hardware Definition": "Lidar"), read off a unit's Fire OS NS6571 system partition 2026-12-31,
	// is UserEQ, the FIR, a parametric EQ, MBCL and a trim of nothing:
	//
	//	"External Coefficients" : [ "EQ_50.cfg", "EQ_90.cfg", "EQ_100.cfg" ],
	//	"Volume Boundary"       : [ 50, 90, 100 ]
	//	"Parametric EQ":  { "External Config" : "ParametricEQ.cfg" },
	//	"MBCL": { "External Config" : [ "MBCL_CriticalPower.cfg", "MBCL_LowPower.cfg",
	//	          "MBCL_MediumPower.cfg", "MBCL.cfg" ], "Speaker Power Modes" : [ -1, 1, 3, 5 ] }
	//	"OutputTrim":     { "GaindB" : 0.0 }
	//
	// Mode 5 is no throttling, as on the Echo Dot 3rd gen, so MBCL.cfg is the one that plays. The woofer
	// and tweeter are split after all this, in the codec, so the chain is one lane. The directory looks
	// like the Dot's to SetFor (EQ_50.cfg), so the board asks for it by name (LoadSet). Automatic Volume
	// Leveling, which is in the same path, is not run. The dynamics are taken to be the Echo 2nd gen's
	// library's; the cross-fade is not read out of this unit's, so it switches at once.
	Lidar = Set{
		Name: "lidar",
		EQ: []Bucket{
			{0.5, "EQ_50.cfg"}, {0.9, "EQ_90.cfg"}, {1.0, "EQ_100.cfg"},
		},
		MBCL:           "MBCL.cfg",
		UserEQ:         "UserEQ.cfg",
		Taps:           tapsRadar,
		PEQ:            "ParametricEQ.cfg",
		VendorDynamics: true,
	}

	// Cannoli is the Echo Dot 5th gen: sixteen biquads for the driver, a volume EQ of four in front of
	// them in ten steps ("Volume Levels": [10, 20, ..., 100]), and two limiters (iir.go). Its directory
	// holds an EQ_100.cfg its AFE.cfg never names, so it is asked for by name too (LoadSet).
	Cannoli = Set{
		Name: "cannoli",
		IIR:  "Singleton_DEQ.cfg",
		VolEQ: []Bucket{
			{0.1, "VolEQ_10.cfg"}, {0.2, "VolEQ_20.cfg"}, {0.3, "VolEQ_30.cfg"}, {0.4, "VolEQ_40.cfg"},
			{0.5, "VolEQ_50.cfg"}, {0.6, "VolEQ_60.cfg"}, {0.7, "VolEQ_70.cfg"}, {0.8, "VolEQ_80.cfg"},
			{0.9, "VolEQ_90.cfg"}, {1.0, "VolEQ_100.cfg"},
		},
		Limits:         "AFE.cfg",
		UserEQ:         "UserEQ.cfg",
		VendorDynamics: true,
		MixAfter:       true,
		FlatAlerts:     true,
	}
)

// SetFor is the tuning a directory holds, told apart by a file only one of them has, and where no
// single file will do, by one that has to be there together with one that must not. The Spot is last
// because its EQ.cfg sits beside the others' files on some units.
//
// These directories hold more than the tuning in use: a Show 5 1st gen ships EQ_30.cfg, EQ_70.cfg
// and EQ_90.cfg that its own AFE.cfg never references. So a marker is only evidence when nothing
// else on the device could have put that file there, and picking the wrong set is not a small
// mistake — it loads the wrong compressor, or none, and puts a bass lift on the driver with nothing
// holding it down.
func SetFor(dir string) (Set, bool) {
	has := func(name string) bool {
		_, err := os.Stat(filepath.Join(dir, name))
		return err == nil
	}
	for _, c := range []struct {
		marker string
		absent string // when set, the marker only counts if this file is not there
		set    Set
	}{
		{marker: "EQ_40.cfg", set: Show},
		// Before the Dot's, because the Show 8 has an EQ_50.cfg too and would otherwise be taken for
		// one. EQ_30.cfg alone is not enough to say Show 8: the Show 5 1st gen ships one as well, and
		// a Dot that shipped one would be tuned as a Show 8 and then asked for an EQ_60.cfg. What no
		// Show 8 has is EQ_60.cfg - its firmware names EQ_30, EQ_50, EQ_70 and EQ_100 - and the Dot
		// and both Show 5 generations all have one.
		{marker: "EQ_30.cfg", absent: "EQ_60.cfg", set: Crown},
		{marker: "EQ_50.cfg", set: Dot},
		{marker: "EQ.cfg", set: Spot},
	} {
		if has(c.marker) && (c.absent == "" || !has(c.absent)) {
			return c.set, true
		}
	}
	return Set{}, false
}

// Tuning is a loaded tuning, shared and read-only. Chain turns it into something that can process.
type Tuning struct {
	set     Set
	filters [][]float32 // one filter per bucket, in Set.EQ order
	peq     []peqFilter
	mbcl    mbcl
	user    *userEQ // the vendor's user EQ, where the set has one that loaded (usereq.go)
	userErr error   // why a set's user EQ did not load, which leaves it on TECHO5's own shelves
	dir     string  // where its files are: AFE.cfg's volume table (VolumeTable) is read from there

	// An IIR set's (iir.go): the driver EQ and the file it came from, a volume EQ per bucket, and the
	// limiters.
	driver     []iirSection
	driverFile string
	volEQ      [][]iirSection
	limits     limits

	// A set with Drivers' (drivers.go): the content EQ per source channel, the matrix mixer, each
	// driver's EQ and the file it came from, and each limiter group's settings.
	content     [][]iirSection
	mixer       mixerSpec
	driverEQ    [][]iirSection
	driverFiles []string
	groupLimits []limits
}

// Load reads the tuning a directory holds, normally StoreVendorDir or VendorDir: whichever set it
// is, with a filter for each of its volume buckets.
func Load(dir string) (*Tuning, error) {
	set, ok := SetFor(dir)
	if !ok {
		return nil, fmt.Errorf("asp: %s holds no tuning we know", dir)
	}
	return LoadSet(dir, set)
}

// LoadFirst tries each directory in dirs in order and returns the first tuning that loads cleanly:
// the store copy first, falling back to the vendor partition only when the store copy is missing.
// When set is non-nil it loads that named set; otherwise SetFor identifies the set in each dir.
func LoadFirst(dirs []string, set *Set) (*Tuning, error) {
	var errs []error
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		var (
			t   *Tuning
			err error
		)
		if set != nil {
			t, err = LoadSet(dir, *set)
		} else {
			t, err = Load(dir)
		}
		if err == nil {
			return t, nil
		}
		errs = append(errs, err)
	}
	if len(errs) == 0 {
		return nil, errors.New("asp: no tuning directories configured")
	}
	return nil, errors.Join(errs...)
}

// VendorSet is Load, or the set called name where one is given: what the vendor tests and the tools
// that work from a copy of a unit's files use, since an Echo 2nd gen's do not say which they are.
func VendorSet(dir, name string) (*Tuning, error) {
	if name == "" {
		return Load(dir)
	}
	for _, s := range []Set{Dot, Show, Crown, Spot, Radar, Donut, Lidar, Cannoli, Laser} {
		if s.Name == name {
			return LoadSet(dir, s)
		}
	}
	return nil, fmt.Errorf("asp: no tuning called %q", name)
}

// LoadSet reads one named set, for a test that has files of its own, or for a board whose files do
// not say which they are.
func LoadSet(dir string, set Set) (*Tuning, error) {
	t := &Tuning{set: set, dir: dir}
	if set.UserEQ != "" {
		// Not loading is not fatal: the tuning plays, and the listener's control is TECHO5's own.
		t.user, t.userErr = readUserEQ(filepath.Join(dir, set.UserEQ))
	}
	if set.Drivers != nil {
		if err := t.loadDrivers(dir); err != nil {
			return nil, err
		}
		return t, nil
	}
	if set.IIR != "" {
		if err := t.loadCannoli(dir); err != nil {
			return nil, err
		}
		return t, nil
	}
	for _, e := range set.EQ {
		h, err := readFloats(filepath.Join(dir, e.Name), set.Taps)
		if err != nil {
			return nil, err
		}
		t.filters = append(t.filters, h)
	}

	if set.PEQ != "" {
		p, err := readPEQ(filepath.Join(dir, set.PEQ))
		if err != nil {
			return nil, err
		}
		t.peq = p
	}

	m, err := readMBCL(filepath.Join(dir, set.MBCL))
	if err != nil {
		return nil, err
	}
	t.mbcl = m
	return t, nil
}

// UserEQ reports whether the listener's control is the vendor's own user EQ (usereq.go), and, where
// the set has one that did not load, why not.
func (t *Tuning) UserEQ() (bool, error) { return t.user != nil, t.userErr }

// FlatAlerts reports whether the listener's control goes flat while speech or an alarm plays
// (Set.FlatAlerts).
func (t *Tuning) FlatAlerts() bool { return t.set.FlatAlerts }

// MixAfter reports whether the vendor mixes a single driver's channels after the tuning (Set.MixAfter).
func (t *Tuning) MixAfter() bool { return t.set.MixAfter }

// Name is which set this is: "dot", "show", "crown", "spot", "radar", "donut", "lidar", "cannoli" or "laser".
func (t *Tuning) Name() string { return t.set.Name }

// Dir is the directory this tuning was loaded from.
func (t *Tuning) Dir() string { return t.dir }

// Bucket is which filter a fraction of full volume uses: the first one the volume reaches up to, and
// the last of them for anything above the rest.
func (t *Tuning) Bucket(of float64) int {
	for i, e := range t.set.EQ {
		if of <= e.UpTo {
			return i
		}
	}
	return len(t.set.EQ) - 1
}

// Chain is a tuning applied to one stream. It holds the filter history and the compressor's
// envelopes, so it belongs to whoever is playing and is not safe for concurrent use.
type Chain struct {
	tuning *Tuning
	tone   *tone
	fir    *fir
	peq    []*biquad
	comp   dynamics
	trim   float32

	// An IIR set's: the volume EQ, whose coefficients follow the volume, and the driver EQ.
	volEQ  cascade
	bucket int
	driver cascade

	// volume is the share of full volume the FIR's filter was last chosen for, -1 before the first.
	volume float64

	block int
}

// dynamics is what holds the tuning's lift off the driver: the compressor on the FIR sets, the two
// limiters on the Echo Dot 5th gen.
type dynamics interface {
	process(x []float32)
	reset()
	// delay is how many samples late it lets a stream of blocks of block samples out.
	delay(block int) int
}

// Chain builds the processing state for a stream of the given block size. Every call to Process must
// then be exactly that long: the FIR's transform is sized for it.
func (t *Tuning) Chain(block int) (*Chain, error) {
	if block <= 0 {
		return nil, fmt.Errorf("asp: a block is %d samples", block)
	}
	if t.set.Drivers != nil {
		return nil, fmt.Errorf("asp: the %s tuning plays through Split", t.set.Name)
	}
	if t.set.IIR != "" {
		top := len(t.volEQ) - 1
		return &Chain{
			tuning: t,
			tone:   t.newTone(),
			volEQ:  newCascade(t.volEQ[top]),
			bucket: top,
			driver: newCascade(t.driver),
			comp:   t.iirDynamics(block, 1),
			trim:   1,
			block:  block,
		}, nil
	}
	if t.mbcl.Bypass {
		return nil, fmt.Errorf("asp: %s asks to be bypassed", t.set.MBCL)
	}

	var (
		comp dynamics
		err  error
	)
	if t.set.VendorDynamics {
		comp, err = newVendorMBCL(t.mbcl, Rate, block)
	} else {
		comp, err = newMBCL(t.mbcl, Rate)
	}
	if err != nil {
		return nil, err
	}
	f := newFIR(t.filters, block)
	f.fade(t.set.FadeFrames, t.set.FadeFrame)
	return &Chain{
		tuning: t,
		tone:   t.newTone(),
		fir:    f,
		peq:    newPEQ(t.peq, Rate),
		comp:   comp,
		trim:   float32(dbToLinear(t.set.TrimDB)),
		volume: -1,
		block:  block,
	}, nil
}

// Delay is how many samples late the chain lets its input out: the look-ahead of its dynamics, their
// re-framing where the block is not a multiple of their frame, and a FIR's main tap. A sound placed in
// time leads by it.
func (c *Chain) Delay() int { return c.comp.delay(c.block) + c.tuning.firPeak() }

// firPeak is where the loudest bucket's filter peaks, 0 for an IIR set.
func (t *Tuning) firPeak() int {
	if len(t.filters) == 0 {
		return 0
	}
	h, at := t.filters[len(t.filters)-1], 0
	for i, v := range h {
		if math.Abs(float64(v)) > math.Abs(float64(h[at])) {
			at = i
		}
	}
	return at
}

// Volume tells the chain what fraction of full volume is playing, so it uses the filter the vendor
// meant for it. On the Show the quieter buckets are not the same shape turned down: they carry more
// bass and treble, which is the loudness compensation the tuning exists for. The Dot's are one shape
// at different gains (Set).
func (c *Chain) Volume(of float64) {
	if c.fir == nil {
		if b := c.tuning.volBucket(of); b != c.bucket {
			c.volEQ.use(c.tuning.volEQ[b])
			c.bucket = b
		}
		// The Echo Dot 5th gen's full-band ceiling goes by the same steps (limits, iir.go).
		if l, ok := c.comp.(ceilinged); ok {
			l.volume(c.bucket)
		}
		return
	}
	// Only a change of volume chooses again: on a set that fades (Set.FadeFrames), choosing starts a
	// fade, and the write loop tells the chain the volume every period.
	if of != c.volume {
		c.volume = of
		c.fir.use(c.tuning.Bucket(of))
	}
}

// UltrasoundLevel is how loud, as a linear peak, a tone may go under what this tuning plays at a
// fraction of full volume without the sum passing the full-band limiter's own ceiling: the headroom
// the Echo Dot 5th gen's USPD FBL Throttling table keeps for presence detection's ultrasound (limits,
// iir.go). -13.4 dBFS up to 80 %, -16.6 at 90 % and -20.2 at the top. False for a tuning without the
// table.
func (t *Tuning) UltrasoundLevel(of float64) (float64, bool) {
	u := t.limits.USPD
	if len(u) == 0 {
		return 0, false
	}
	b := max(0, min(t.volBucket(of), len(u)-1))
	return max(0, dbToLinear(t.limits.Fullband.ThresholdDB)-dbToLinear(u[b])), true
}

// Throttle tells the chain how hot the unit is, as the kernel's audio_cooler state: 0 for not at all,
// up to 3. On the Echo Dot 5th gen that lowers the limiters as Fire OS does (limits, iir.go); the other
// sets have no table for it, and nothing changes. It is called between blocks, from whoever owns the
// chain.
func (c *Chain) Throttle(state int) {
	if l, ok := c.comp.(ceilinged); ok {
		l.throttle(state)
	}
}

// ceilinged is dynamics whose ceilings the volume and the temperature lower: the Echo Dot 5th gen's
// two limiters, ours (limited) or the vendor's (blockDyn).
type ceilinged interface {
	volume(level int)
	throttle(state int)
}

// iirDynamics is an IIR set's limiters for a stream of the given block size over channels that share
// them: the vendor's block limiters where the set has them (Set.VendorDynamics), ours otherwise, which
// only run one channel.
func (t *Tuning) iirDynamics(block, channels int) dynamics {
	if t.set.VendorDynamics {
		return newBlockDyn(t.limits, Rate, channels, block)
	}
	return newLimited(t.limits, Rate)
}

// newTone is the listener's control for a chain: the vendor's user EQ where the tuning has one
// (usereq.go), TECHO5's shelves otherwise, flat.
func (t *Tuning) newTone() *tone {
	if t.user != nil {
		return newUserTone(Tone{}, t.user, Rate)
	}
	return newTone(Tone{}, Rate)
}

// SetTone sets the listener's own control in front of the tuning. It is called between blocks, from
// whoever owns the chain. Its filters are designed again in place and keep their history, as the
// vendor's user EQ does, so a change moves the sound without a click.
func (c *Chain) SetTone(t Tone) { c.tone.set(t) }

// Process applies the tuning to one block in place. Samples are full scale at ±1, which is what the
// compressor's thresholds are in dB of.
func (c *Chain) Process(x []float32) {
	c.front(x)
	c.comp.process(x)
	c.trimOut(x)
}

// front is everything in front of the compressor: the listener's control, the FIR (or the IIR set's
// volume and driver EQs) and the parametric EQ.
func (c *Chain) front(x []float32) {
	c.tone.process(x)
	if c.fir != nil {
		c.fir.process(x)
	} else {
		c.volEQ.process(x)
		c.driver.process(x)
	}
	cascade64(c.peq, x)
}

// cascade64 runs sections one after another over x, each sample through all of them in double and
// rounded to float32 once at the end, rather than once per section.
func cascade64(fs []*biquad, x []float32) {
	switch len(fs) {
	case 0:
	case 1:
		f := fs[0]
		b0, b1, b2, a1, a2 := f.b0, f.b1, f.b2, f.a1, f.a2
		z1, z2 := f.z1, f.z2
		for i, v := range x {
			in := float64(v)
			out := b0*in + z1
			z1 = b1*in - a1*out + z2
			z2 = b2*in - a2*out
			x[i] = float32(out)
		}
		f.z1, f.z2 = z1, z2
	case 2:
		f, g := fs[0], fs[1]
		fb0, fb1, fb2, fa1, fa2 := f.b0, f.b1, f.b2, f.a1, f.a2
		fz1, fz2 := f.z1, f.z2
		gb0, gb1, gb2, ga1, ga2 := g.b0, g.b1, g.b2, g.a1, g.a2
		gz1, gz2 := g.z1, g.z2
		for i, v := range x {
			in := float64(v)
			y1 := fb0*in + fz1
			fz1 = fb1*in - fa1*y1 + fz2
			fz2 = fb2*in - fa2*y1
			y2 := gb0*y1 + gz1
			gz1 = gb1*y1 - ga1*y2 + gz2
			gz2 = gb2*y1 - ga2*y2
			x[i] = float32(y2)
		}
		f.z1, f.z2 = fz1, fz2
		g.z1, g.z2 = gz1, gz2
	default:
		for i, v := range x {
			y := float64(v)
			for _, f := range fs {
				y = f.step64(y)
			}
			x[i] = float32(y)
		}
	}
}

// trimOut is the fixed gain after the compressor.
func (c *Chain) trimOut(x []float32) {
	// The trim comes after the limiter, so the Echo 2nd gen's 3 dB on a -3 dB ceiling reaches full
	// scale, and a lookahead limiter's overshoot would then pass it. Full scale is the ceiling: past
	// it the sample is the speaker's to clip (clamp16), and this keeps it from having to.
	if c.trim != 1 {
		// max(-1, min(1, v)) to the bit, NaN and signed zeros included, written as comparisons:
		// float min and max are calls on 32-bit ARM.
		for i, v := range x {
			v *= c.trim
			if v > 1 {
				v = 1
			} else if v < -1 {
				v = -1
			}
			x[i] = v
		}
	}
}

// Reset drops the filter's history and the compressor's envelopes, so the next block is processed as
// though it were the first. A chain that stopped being used has a history of whatever was playing
// then, and starting from silence is better than smearing that across what is playing now.
func (c *Chain) Reset() {
	c.resetFront()
	c.comp.reset()
}

// resetFront drops the history of what front runs.
func (c *Chain) resetFront() {
	c.tone.reset()
	if c.fir != nil {
		c.fir.reset()
	} else {
		c.volEQ.reset()
		c.driver.reset()
	}
	for _, f := range c.peq {
		f.z1, f.z2 = 0, 0
	}
}
