package asp

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// laserAFE is an AFE.cfg laid out as the Echo 4th gen's: a matrix mixer and limiter sections the
// Playback list names by string, comments, and a trailing comma the vendor's parser takes. Every value
// in it is made up for these tests (as the crossovers' below are); none is the unit's.
const laserAFE = `// a comment before the object
{
    "Hardware Definition": { "Name" : "Laser" },
    "Playback": { "Algorithms": {
        "MatrixMixerSingleton"    : "MatrixMixerSingleton",
        "MBLimiter_LR"            : "Multiband Limiter LR",
        "MBLimiter_Woofer"        : "Multiband Limiter Woofer",
        "DriverFBL_LR"            : "Full Band Limiter LR",
        "DriverFBL_Woofer"        : "Full Band Limiter Woofer",
        "WooferAudioThrottling"   : "Woofer Audio Throttling",
    } },
    "MatrixMixerSingleton":
        {
           "num_input_channels": 5,
           "num_output_channels": 3,
           "InputGains": [1.5, 1.5, 1.5, 1.5, 1.5], // dB
           "Crossovers": ["Crossover_Singleton_Left.cfg", "Crossover_Singleton_Right.cfg", "Crossover_Singleton_Woofer.cfg"],
           "MixerGains": [
                          [1, 0, 0.5, 0, 0.5], // left
                          [0, 1, 0.5, 0, 0.5], // right
                          [1, 1,   1, 1,   1] // woofer
                          ],
           "OutputGains": [-3.0, -3.0, 0.0],
           "OutputDelays": [5, 5, 0],
           "OutputInvert": [true, true, false]
        },
    "Multiband Limiter LR":
        {
            "Bypass"            : false,
            "Num Bands"         : 4,
            "FilterBank FC"     : [100, 600, 6000],
            "Input Volume"      : [0.0, 0.0, 0.0, 0.0],
            "Hold Time"         : [20.0, 12.0, 6.0, 6.0],
            "Release Time"      : [3.0, 3.0, 3.0, 3.0],
            "Threshold"         : [-2.0, -2.0, -2.0, -2.0],
            "LookAhead Time"    : 2.0
        },
    "Multiband Limiter Woofer":
        {
            "Bypass"            : false,
            "Num Bands"         : 3,
            "FilterBank FC"     : [200, 800, 6000], // three bands, and a third frequency all the same
            "Input Volume"      : [0.0, 0.0, 0.0],
            "Hold Time"         : [20.0, 12.0, 6.0],
            "Release Time"      : [3.0, 3.0, 3.0],
            "Threshold"         : [-5.0, -2.0, -2.0],
            "LookAhead Time"    : 2.0
        },
    "Full Band Limiter LR":
        {
            "Bypass"          : false,
            "InputVolume_dB"  : 0.0,
            "Threshold_dB"    : -1.5,
            "LookAhead_ms"    : 2,
            "HoldTime_ms"     : 20,
            "ReleaseTime_ms"  : 5,
            "Enable Excursion Limiter"    : false,
        },
    "Full Band Limiter Woofer":
        {
            "Bypass"          : false,
            "InputVolume_dB"  : 0.0,
            "Threshold_dB"    : -0.8,
            "LookAhead_ms"    : 2,
            "HoldTime_ms"     : 20,
            "ReleaseTime_ms"  : 5,
            "Enable Excursion Limiter"    : false
        }
}
`

// writeCrossover writes a crossover file as the vendor lays one out: four definitions for each of five
// content channels, each channel's given as type and Fc, the rest BYPASS.
func writeCrossover(t *testing.T, path string, bypass bool, channels [5][]string) {
	t.Helper()
	var defs []string
	for _, ch := range channels {
		for k := range 4 {
			typ, fc := "BYPASS", "20"
			if k < len(ch) {
				typ, fc, _ = strings.Cut(ch[k], "@")
			}
			defs = append(defs, fmt.Sprintf(`		// Biquad %d
		{ "FilterType" : %q, "Fc" : %s, "Q" : 0.707, "GaindB" : 0 }`, k+1, typ, fc))
		}
	}
	body := fmt.Sprintf("{\n\t\"Bypass\" : %v,\n\t\"NumBiquads\" : 20,\t// four for each content channel\n\t\"Biquad Definitions\":\n\t[\n%s\n\t]\n}\n",
		bypass, strings.Join(defs, ",\n"))
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// The Singleton crossovers, per content channel L, R, C, LFE, T: made-up frequencies, in the shape of
// the unit's files (two sections of one kind, then a high pass at 20 Hz).
var (
	laserTweeter = [5][]string{
		{"HIGH_PASS@2000", "HIGH_PASS@2000", "HIGH_PASS@20"}, {"HIGH_PASS@2000", "HIGH_PASS@2000", "HIGH_PASS@20"},
		{"HIGH_PASS@3000", "HIGH_PASS@3000", "HIGH_PASS@20"}, {"HIGH_PASS@2000", "HIGH_PASS@2000", "HIGH_PASS@20"},
		{"HIGH_PASS@5000", "HIGH_PASS@5000", "HIGH_PASS@20"},
	}
	laserWoofer = [5][]string{
		{"LOW_PASS@2000", "LOW_PASS@2000", "HIGH_PASS@20"}, {"LOW_PASS@2000", "LOW_PASS@2000", "HIGH_PASS@20"},
		{"LOW_PASS@3000", "LOW_PASS@3000", "HIGH_PASS@20"}, {"LOW_PASS@2000", "LOW_PASS@2000", "HIGH_PASS@20"},
		{"LOW_PASS@5000", "LOW_PASS@5000", "HIGH_PASS@20"},
	}
)

// laserDir is a directory laid out as the Echo 4th gen's: flat content and volume EQs, driverEQ as
// every driver's EQ, and the made-up crossovers and limiters above.
func laserDir(t *testing.T, driverEQ []iirSection) string {
	t.Helper()
	dir := t.TempDir()
	for _, b := range Laser.VolEQ {
		writeIIR(t, filepath.Join(dir, b.Name), []iirSection{flat, flat, flat, flat})
	}
	for _, name := range Laser.Drivers.Content {
		writeIIR(t, filepath.Join(dir, name), []iirSection{flat, flat, flat, flat, flat, flat, flat, flat})
	}
	for _, name := range Laser.Drivers.EQ {
		writeIIR(t, filepath.Join(dir, name), driverEQ)
	}
	writeCrossover(t, filepath.Join(dir, "Crossover_Singleton_Left.cfg"), false, laserTweeter)
	writeCrossover(t, filepath.Join(dir, "Crossover_Singleton_Right.cfg"), false, laserTweeter)
	writeCrossover(t, filepath.Join(dir, "Crossover_Singleton_Woofer.cfg"), false, laserWoofer)
	if err := os.WriteFile(filepath.Join(dir, Laser.Limits), []byte(laserAFE), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// noVendor points the speaker vendor files somewhere empty, so the unit's own do not choose the files.
func noVendor(t *testing.T) {
	t.Helper()
	was, wasDT, wasMix := SpeakerVendor, SpeakerVendorDT, SpeakerVendorMix
	none := filepath.Join(t.TempDir(), "none")
	SpeakerVendor, SpeakerVendorDT, SpeakerVendorMix = none, none, none
	t.Cleanup(func() { SpeakerVendor, SpeakerVendorDT, SpeakerVendorMix = was, wasDT, wasMix })
}

// splitRun plays left and right through s at block 1024 and returns each driver.
func splitRun(t *testing.T, s *Split, left, right []float32) [][]float32 {
	t.Helper()
	out := make([][]float32, s.Drivers())
	for d := range out {
		out[d] = make([]float32, len(left))
	}
	l, r := append([]float32(nil), left...), append([]float32(nil), right...)
	for i := 0; i+1024 <= len(l); i += 1024 {
		dst := make([][]float32, len(out))
		for d := range out {
			dst[d] = out[d][i : i+1024]
		}
		if err := s.Process([][]float32{l[i : i+1024], r[i : i+1024]}, dst); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

func loadLaser(t *testing.T, dir string) *Tuning {
	t.Helper()
	tun, err := LoadSet(dir, Laser)
	if err != nil {
		t.Fatal(err)
	}
	return tun
}

func TestTheLaserSplitsTheBandBetweenItsDrivers(t *testing.T) {
	noVendor(t)
	tun := loadLaser(t, laserDir(t, []iirSection{flat}))
	for _, split := range []func() *Split{
		func() *Split { s, err := tun.Split(1024); must(t, err); return s },
		func() *Split { return NewLaserCrossover(1024) },
	} {
		for _, c := range []struct {
			hz           float64
			loud, quiet  []int
			atLeastApart float64
		}{
			{100, []int{2}, []int{0, 1}, 40},
			{8000, []int{0, 1}, []int{2}, 40},
		} {
			s := split()
			x := sine(c.hz, -20, 1)
			out := splitRun(t, s, x, x)
			for _, l := range c.loud {
				for _, q := range c.quiet {
					if d := tailRMS(out[l]) - tailRMS(out[q]); d < c.atLeastApart {
						t.Errorf("%g Hz: driver %d only %.1f dB over driver %d", c.hz, l+1, d, q+1)
					}
				}
			}
		}
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// Each tweeter gets its own side and only that; the woofer both.
func TestTheLaserTweetersPlayTheirOwnSide(t *testing.T) {
	noVendor(t)
	tun := loadLaser(t, laserDir(t, []iirSection{flat}))
	silent := make([]float32, Rate)
	for side := range 2 {
		s, err := tun.Split(1024)
		must(t, err)
		src := [2][]float32{silent, silent}
		src[side] = sine(4000, -20, 1)
		out := splitRun(t, s, src[0], src[1])
		own, other := tailRMS(out[side]), tailRMS(out[1-side])
		if own < -40 || !math.IsInf(other, -1) && other > own-80 {
			t.Errorf("side %d alone: its tweeter at %.1f dB, the other at %.1f", side+1, own, other)
		}
		s, err = tun.Split(1024)
		must(t, err)
		src[side] = sine(200, -20, 1)
		if w := tailRMS(splitRun(t, s, src[0], src[1])[2]); w < -30 {
			t.Errorf("side %d alone: the woofer at %.1f dB", side+1, w)
		}
	}
}

// The built-in mixer's design: the tweeters inverted and 7 samples late, the woofer neither, and the
// tweeters 4 dB under their input.
func TestTheLaserMixerGainsDelaysAndInverts(t *testing.T) {
	s := NewLaserCrossover(1024)
	x := make([]float32, 2048)
	x[0] = 1
	out := splitRun(t, s, x, x)
	first := func(y []float32) int {
		for i, v := range y {
			if v != 0 {
				return i
			}
		}
		return -1
	}
	for d, want := range []int{7, 7, 0} {
		at := first(out[d])
		if at != want {
			t.Errorf("driver %d starts %d samples late, want %d", d+1, at, want)
			continue
		}
		// A high pass and a low pass both start with their b0, which is positive.
		if neg := out[d][at] < 0; neg != (d < 2) {
			t.Errorf("driver %d starts at %g: inverted %v", d+1, out[d][at], neg)
		}
	}
	x = sine(8000, -20, 1)
	out = splitRun(t, NewLaserCrossover(1024), x, x)
	if g := tailRMS(out[0]) - tailRMS(x); math.Abs(g-(-4)) > 0.3 {
		t.Errorf("the tweeter is %+.2f dB on the input, want -4", g)
	}
}

func TestTheLaserDriverEQIsEachDriversVendor(t *testing.T) {
	dir := laserDir(t, []iirSection{flat})
	for _, name := range []string{"GGEC_DEQ_Left.cfg", "GGEC_DEQ_Right.cfg", "TYM_DEQ_Woofer.cfg", "GGEC_DEQ_Woofer.cfg"} {
		writeIIR(t, filepath.Join(dir, name), []iirSection{gainSection(-6)})
	}
	noVendor(t)
	mix := filepath.Join(t.TempDir(), "spk_vendor_mix")
	SpeakerVendorMix = mix
	for _, c := range []struct{ mix, want string }{
		{"Tweeter:GGEC;Woofer:TYM\n", "GGEC_DEQ_Left.cfg,GGEC_DEQ_Right.cfg,TYM_DEQ_Woofer.cfg"},
		{"Tweeter:GGEC;Woofer:GGEC", "GGEC_DEQ_Left.cfg,GGEC_DEQ_Right.cfg,GGEC_DEQ_Woofer.cfg"},
		{"Tweeter:LCH;Woofer:LCH", "DEQ_Left.cfg,DEQ_Right.cfg,DEQ_Woofer.cfg"},
		{"Tweeter:../x;Woofer:", "DEQ_Left.cfg,DEQ_Right.cfg,DEQ_Woofer.cfg"},
	} {
		must(t, os.WriteFile(mix, []byte(c.mix), 0o600))
		if got := loadLaser(t, dir).DriverFile(); got != c.want {
			t.Errorf("%q: %s, want %s", c.mix, got, c.want)
		}
	}
}

// A 12 dB lift on every driver at full scale is held by each group's limiters, under its own ceiling.
func TestTheLaserLimitersHoldEachDriver(t *testing.T) {
	noVendor(t)
	tun := loadLaser(t, laserDir(t, []iirSection{gainSection(12)}))
	for _, c := range []struct {
		hz     float64
		driver int
		ceil   float64
	}{{100, 2, -0.8}, {6000, 0, -1.5}} {
		s, err := tun.Split(1024)
		must(t, err)
		x := sine(c.hz, 0, 2)
		out := splitRun(t, s, x, x)
		if p := peakDB(out[c.driver][len(x)/2:]); p > c.ceil+0.2 {
			t.Errorf("%g Hz: driver %d peaks at %+.2f dB, its ceiling is %g", c.hz, c.driver+1, p, c.ceil)
		}
	}
	if got := tun.groupLimits[1].Multiband.Crossovers; !reflect.DeepEqual(got, []float64{200, 800}) {
		t.Errorf("the woofer's three bands split at %v", got)
	}
}

// The groups' limiters may look ahead by different amounts: with the woofer's looking less far, it is
// held back by the difference, so an impulse reaches every driver at the split's delay, the
// tweeters 5 samples later still by the mixer's own delay.
func TestTheLaserDriversComeOutTogether(t *testing.T) {
	noVendor(t)
	dir := laserDir(t, []iirSection{flat})
	spoilAFE(t, dir, `"Threshold_dB"    : -0.8,
            "LookAhead_ms"    : 2,`, `"Threshold_dB"    : -0.8,
            "LookAhead_ms"    : 1,`)
	s, err := loadLaser(t, dir).Split(1024)
	must(t, err)
	if s.groups[0].dyn.delay(1024) == s.groups[1].dyn.delay(1024) {
		t.Fatal("the groups look ahead alike: the test is not testing alignment")
	}
	x := make([]float32, 8192)
	x[0] = 0.1
	out := splitRun(t, s, x, x)
	for d, want := range []int{s.Delay() + 5, s.Delay() + 5, s.Delay()} {
		at := slices.IndexFunc(out[d], func(v float32) bool { return v != 0 })
		if at != want {
			t.Errorf("driver %d starts at %d, want %d", d+1, at, want)
		}
	}
}

// Reset forgets what played: a split reset mid-stream plays the next block as a new one does. The tuning
// switched off and on again resets it.
func TestTheLaserSplitResetsAsNew(t *testing.T) {
	noVendor(t)
	tun := loadLaser(t, laserDir(t, []iirSection{flat}))
	used, err := tun.Split(1024)
	must(t, err)
	fresh, err := tun.Split(1024)
	must(t, err)
	loud := make([]float32, 4096)
	for i := range loud {
		loud[i] = float32(0.9 * math.Sin(2*math.Pi*100*float64(i)/Rate))
	}
	splitRun(t, used, loud, loud)
	used.Reset()
	next := make([]float32, 2048)
	for i := range next {
		next[i] = float32(0.3 * math.Sin(2*math.Pi*3000*float64(i)/Rate))
	}
	got, want := splitRun(t, used, next, next), splitRun(t, fresh, next, next)
	for d := range want {
		for i := range want[d] {
			if got[d][i] != want[d][i] {
				t.Fatalf("driver %d sample %d: %v after a reset, %v new", d, i, got[d][i], want[d][i])
			}
		}
	}
}

// Untuned, nothing limits the drivers: a full-scale source on both sides, the woofer's case, keeps every
// driver within full scale.
func TestTheLaserCrossoverStaysWithinFullScale(t *testing.T) {
	for _, hz := range []float64{50, 100, 400, 1600, 3000} {
		in := make([]float32, 16384)
		for i := range in {
			in[i] = float32(math.Sin(2 * math.Pi * hz * float64(i) / Rate))
		}
		out := splitRun(t, NewLaserCrossover(1024), in, in)
		for d, x := range out {
			if p := peakOf(x); p > 1 {
				t.Errorf("%g Hz: driver %d peaks at %.3f of full scale", hz, d, p)
			}
		}
	}
}

// A channel whose crossover sections are all BYPASS passes through: only a gain of zero mutes it.
func TestTheLaserBypassedCrossoverPassesThrough(t *testing.T) {
	m := laserMixer
	m.sections = [][][]passDef{{{}, nil}, {nil, {}}, {{}, {}}}
	s := &Split{block: 1024, mix: newDriverMix(m, nil, 1024)}
	x := sine(1000, -20, 1)
	out := splitRun(t, s, x, x)
	for d := range 2 {
		if g := tailRMS(out[d]) - tailRMS(x); math.Abs(g-m.OutputDB[d]) > 0.1 {
			t.Errorf("driver %d is %+.2f dB on the input, want %+.1f", d+1, g, m.OutputDB[d])
		}
	}
}

// spoilAFE writes the fixture's AFE.cfg into dir with one change.
func spoilAFE(t *testing.T, dir, old, new string) {
	t.Helper()
	if !strings.Contains(laserAFE, old) {
		t.Fatalf("laserAFE has no %s", old)
	}
	must(t, os.WriteFile(filepath.Join(dir, Laser.Limits), []byte(strings.Replace(laserAFE, old, new, 1)), 0o600))
}

func TestTheLaserSetRefusesWhatItCannotRun(t *testing.T) {
	noVendor(t)
	for name, spoil := range map[string]func(t *testing.T, dir string){
		"bypassed crossover": func(t *testing.T, dir string) {
			writeCrossover(t, filepath.Join(dir, "Crossover_Singleton_Left.cfg"), true, laserTweeter)
		},
		"unknown filter": func(t *testing.T, dir string) {
			x := laserTweeter
			x[0] = []string{"PEAK@1000"}
			writeCrossover(t, filepath.Join(dir, "Crossover_Singleton_Left.cfg"), false, x)
		},
		"missing driver EQ": func(t *testing.T, dir string) {
			must(t, os.Remove(filepath.Join(dir, "DEQ_Woofer.cfg")))
		},
		"bypassed limiter": func(t *testing.T, dir string) {
			b := strings.Replace(laserAFE, `"Bypass"            : false,
            "Num Bands"         : 3`, `"Bypass"            : true,
            "Num Bands"         : 3`, 1)
			must(t, os.WriteFile(filepath.Join(dir, Laser.Limits), []byte(b), 0o600))
		},
		"no mixer": func(t *testing.T, dir string) {
			b := strings.Replace(laserAFE, `"MatrixMixerSingleton":`, `"MatrixMixerOther":`, 1)
			must(t, os.WriteFile(filepath.Join(dir, Laser.Limits), []byte(b), 0o600))
		},
		"long delay": func(t *testing.T, dir string) {
			b := strings.Replace(laserAFE, `[5, 5, 0]`, `[5, 7000, 0]`, 1)
			must(t, os.WriteFile(filepath.Join(dir, Laser.Limits), []byte(b), 0o600))
		},
		"loud input": func(t *testing.T, dir string) {
			spoilAFE(t, dir, `[1.5, 1.5, 1.5, 1.5, 1.5]`, `[1.5, 1.5, 1.5, 1.5, 13]`)
		},
		"loud output": func(t *testing.T, dir string) {
			spoilAFE(t, dir, `[-3.0, -3.0, 0.0]`, `[-3.0, -3.0, 13]`)
		},
		"loud mix": func(t *testing.T, dir string) {
			spoilAFE(t, dir, `[1, 1,   1, 1,   1]`, `[1, 1,   1, 1,   5]`)
		},
		"crossover in another directory": func(t *testing.T, dir string) {
			spoilAFE(t, dir, `"Crossover_Singleton_Woofer.cfg"]`, `"./Crossover_Singleton_Woofer.cfg"]`)
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := laserDir(t, []iirSection{flat})
			spoil(t, dir)
			if _, err := LoadSet(dir, Laser); err == nil {
				t.Error("loaded")
			}
		})
	}
	// Played through a chain, the set would be one driver: it refuses.
	tun := loadLaser(t, laserDir(t, []iirSection{flat}))
	if _, err := tun.Chain(1024); err == nil {
		t.Error("the laser set made a single chain")
	}
	if _, err := tun.Linked(1024, 2); err == nil {
		t.Error("the laser set made a linked chain")
	}
	if tun.DriverCount() != 3 {
		t.Errorf("%d drivers", tun.DriverCount())
	}
}

// The unit's own files, where ASP_LASER_DIR names a copy of its audio-algorithms: they load as this set,
// and play quiet music through every driver unharmed.
func TestVendorLaserLoads(t *testing.T) {
	dir := os.Getenv("ASP_LASER_DIR")
	if dir == "" {
		t.Skip("ASP_LASER_DIR names a copy of an Echo 4th gen's audio-algorithms")
	}
	noVendor(t)
	tun := loadLaser(t, dir)
	if !reflect.DeepEqual(tun.mixer.Delays, laserMixer.Delays) || !reflect.DeepEqual(tun.mixer.Invert, laserMixer.Invert) {
		t.Errorf("the unit's mixer %+v", tun.mixer)
	}
	for d := range 3 {
		for c := range 2 {
			if tun.mixer.Gains[d][c] != 0 && !reflect.DeepEqual(tun.mixer.sections[d][c], laserMixer.sections[d][c]) {
				t.Errorf("driver %d channel %d: the unit's crossover %v, built in %v", d+1, c+1,
					tun.mixer.sections[d][c], laserMixer.sections[d][c])
			}
			// Built in, the woofer takes half of each side: nothing limits it there.
			want := tun.mixer.Gains[d][c]
			if d == 2 {
				want /= 2
			}
			if laserMixer.Gains[d][c] != want {
				t.Errorf("driver %d channel %d: gain %g built in, want %g", d+1, c+1, laserMixer.Gains[d][c], want)
			}
		}
	}
	// And a decibel less on the woofer, with no gain on the inputs.
	db := append([]float64(nil), tun.mixer.OutputDB...)
	db[2]--
	if !reflect.DeepEqual(laserMixer.OutputDB, db) || !reflect.DeepEqual(laserMixer.InputDB, []float64{0, 0}) {
		t.Errorf("the unit's mixer %+v, built in %+v", tun.mixer, laserMixer)
	}
	s, err := tun.Split(1024)
	must(t, err)
	s.Volume(0.5)
	x := sine(300, -30, 1)
	out := splitRun(t, s, x, x)
	for d, o := range out {
		if p := peakDB(o); p > 0 || math.IsNaN(p) {
			t.Errorf("driver %d peaks at %.1f dB", d+1, p)
		}
	}
}
