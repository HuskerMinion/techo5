//go:build octave

package asp

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"
)

const octaveBlock = 1024

// All coefficients in this file are made up: a deliberately simple test tuning
// (a low/band/high split with a big woofer bass lift to exercise the limiter), so
// the tests prove the engine — routing, channel map, limiter, and the runtime
// file read — without any vendor data.

// synthOctaveSpecs is a fabricated five-driver tuning in the verified channel
// order: woofer a low pass with a +12 dB low shelf (past full scale when loud),
// tweeter a high pass, the three mids a band pass.
func synthOctaveSpecs(t *testing.T) []octaveDriverSpec {
	t.Helper()
	bq := func(ftype string, fc, q, g float64) iirSection {
		s, err := octaveBiquad(ftype, fc, q, g)
		if err != nil {
			t.Fatalf("octaveBiquad(%s,%g,%g,%g): %v", ftype, fc, q, g, err)
		}
		return s
	}
	specs := make([]octaveDriverSpec, len(octaveDriver))
	for i, d := range octaveDriver {
		var sect []iirSection
		switch d.name {
		case "Woofer":
			sect = []iirSection{bq("LOW_PASS", 400, math.Sqrt2/2, 0), bq("LOW_SHELF", 60, math.Sqrt2/2, 12)}
		case "Tweeter":
			sect = []iirSection{bq("HIGH_PASS", 2400, math.Sqrt2/2, 0)}
		default:
			sect = []iirSection{bq("HIGH_PASS", 400, math.Sqrt2/2, 0), bq("LOW_PASS", 2400, math.Sqrt2/2, 0)}
		}
		specs[i] = octaveDriverSpec{name: d.name, outCh: d.outCh, src: d.src, sect: sect}
	}
	return specs
}

// runSine feeds n frames of a stereo sine (ampL/ampR at hz) through the split in
// block-sized chunks and returns the RMS of each driver and of the mono input,
// measured over the second half once the filters have settled.
func runSine(s *Split, hz, ampL, ampR float64, n int) (drv []float64, inMono float64) {
	nd := s.Drivers()
	src := [][]float32{make([]float32, octaveBlock), make([]float32, octaveBlock)}
	dst := make([][]float32, nd)
	for d := range dst {
		dst[d] = make([]float32, octaveBlock)
	}
	sum := make([]float64, nd)
	var inSum float64
	var cnt int
	done := 0
	for done < n {
		for i := 0; i < octaveBlock; i++ {
			ph := 2 * math.Pi * hz * float64(done+i) / Rate
			src[0][i] = float32(ampL * math.Sin(ph))
			src[1][i] = float32(ampR * math.Sin(ph))
		}
		if err := s.Process(src, dst); err != nil {
			panic(err)
		}
		for i := 0; i < octaveBlock; i++ {
			g := done + i
			if g < n/2 {
				continue
			}
			cnt++
			mono := 0.5 * (ampL + ampR) * math.Sin(2*math.Pi*hz*float64(g)/Rate)
			inSum += mono * mono
			for d := 0; d < nd; d++ {
				v := float64(dst[d][i])
				sum[d] += v * v
			}
		}
		done += octaveBlock
	}
	drv = make([]float64, nd)
	for d := range drv {
		drv[d] = math.Sqrt(sum[d] / float64(cnt))
	}
	return drv, math.Sqrt(inSum / float64(cnt))
}

// TestOctaveBiquad checks the RBJ translation against known points: a low shelf
// lifts DC by its gain, a low pass is ~0 dB in band, an all-pass is flat in
// magnitude at every frequency (its job is phase, not level), and an unknown
// type errors.
func TestOctaveBiquad(t *testing.T) {
	ls, err := octaveBiquad("LOW_SHELF", 100, math.Sqrt2/2, 12)
	if err != nil {
		t.Fatal(err)
	}
	if g := iirResponse([]iirSection{ls}, 10); math.Abs(g-12) > 0.5 {
		t.Errorf("low shelf at 10 Hz: %.2f dB, want ~12", g)
	}
	lp, _ := octaveBiquad("LOW_PASS", 1000, math.Sqrt2/2, 0)
	if g := iirResponse([]iirSection{lp}, 100); math.Abs(g) > 0.5 {
		t.Errorf("low pass in band: %.2f dB, want ~0", g)
	}
	ap, err := octaveBiquad("ALL_PASS", 1000, math.Sqrt2/2, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, hz := range []float64{50, 1000, 8000, 20000} {
		if g := iirResponse([]iirSection{ap}, hz); math.Abs(g) > 0.1 {
			t.Errorf("all-pass at %g Hz: %.3f dB, want ~0 (flat magnitude)", hz, g)
		}
	}
	if _, err := octaveBiquad("WOBBLE", 1000, 1, 0); err == nil {
		t.Error("an unknown filter type should be refused")
	}
}

// TestOctaveSplitResponse checks that, below the limiter's ceiling, each driver's
// measured gain equals the gain of the cascade its spec lists (iirResponse over
// the same sections) — so the split runs exactly those filters, routed (unity for
// a centered mono tone) onto the right driver.
func TestOctaveSplitResponse(t *testing.T) {
	specs := synthOctaveSpecs(t)
	cases := []struct {
		hz  float64
		drv int
		nm  string
	}{
		{40, 0, "woofer"}, {9000, 1, "tweeter"}, {700, 2, "mid-right"}, {700, 3, "mid-top"}, {700, 4, "mid-left"},
	}
	for _, tc := range cases {
		s := newOctaveSplit(specs, octaveBlock)
		drv, in := runSine(s, tc.hz, 0.02, 0.02, 48000) // mono, well below any ceiling
		want := iirResponse(specs[tc.drv].sect, tc.hz)
		got := 20 * math.Log10(drv[tc.drv]/in)
		if math.Abs(got-want) > 0.8 {
			t.Errorf("%s (%.0f Hz, driver %d): measured %.2f dB, cascade %.2f dB (diff %.2f)", tc.nm, tc.hz, tc.drv, got, want, got-want)
		} else {
			t.Logf("%s (%.0f Hz, driver %d): measured %.2f dB, cascade %.2f dB OK", tc.nm, tc.hz, tc.drv, got, want)
		}
	}
}

// TestOctaveSplitChannelMap checks the band→driver routing: the woofer dominates
// at 40 Hz, a mid at 700 Hz, the tweeter at 12 kHz.
func TestOctaveSplitChannelMap(t *testing.T) {
	specs := synthOctaveSpecs(t)
	loudest := func(d []float64) int {
		bi, best := -1, -1.0
		for i, v := range d {
			if v > best {
				bi, best = i, v
			}
		}
		return bi
	}
	if d, _ := runSine(newOctaveSplit(specs, octaveBlock), 40, 0.02, 0.02, 48000); loudest(d) != 0 {
		t.Errorf("40 Hz: loudest driver %d, want 0 (woofer)", loudest(d))
	}
	if d, _ := runSine(newOctaveSplit(specs, octaveBlock), 700, 0.02, 0.02, 48000); loudest(d) < 2 {
		t.Errorf("700 Hz: loudest driver %d, want a mid (2..4)", loudest(d))
	}
	if d, _ := runSine(newOctaveSplit(specs, octaveBlock), 12000, 0.02, 0.02, 48000); loudest(d) != 1 {
		t.Errorf("12 kHz: loudest driver %d, want 1 (tweeter)", loudest(d))
	}
}

// TestOctaveSplitStereoMids checks that a hard-left tone reaches the left mid
// (driver 4) and not the right mid (driver 2).
func TestOctaveSplitStereoMids(t *testing.T) {
	specs := synthOctaveSpecs(t)
	d, _ := runSine(newOctaveSplit(specs, octaveBlock), 700, 0.02, 0, 48000) // L only
	if !(d[4] > 10*d[2]) {
		t.Errorf("hard-left: mid-left %.5f vs mid-right %.5f, want left >> right", d[4], d[2])
	} else {
		t.Logf("hard-left: mid-left %.5f >> mid-right %.5f OK", d[4], d[2])
	}
}

// TestOctaveSplitLimiter checks that a loud 40 Hz tone — which the woofer shelf
// would push past full scale — is held near the woofer's ceiling, and that a
// quiet tone passes below it untouched.
func TestOctaveSplitLimiter(t *testing.T) {
	specs := synthOctaveSpecs(t)
	ceil := math.Pow(10, octaveWooferCeilDB/20) // ~0.501
	loud, _ := runSine(newOctaveSplit(specs, octaveBlock), 40, 0.6, 0.6, 48000)
	if loud[0] > ceil*1.25 {
		t.Errorf("limiter: loud woofer RMS %.3f exceeds ceiling %.3f by too much", loud[0], ceil)
	}
	if loud[0] < ceil*0.3 {
		t.Errorf("limiter: loud woofer RMS %.3f implausibly low (silenced?)", loud[0])
	}
	t.Logf("limiter: loud 40 Hz woofer RMS %.3f held near ceiling %.3f OK", loud[0], ceil)

	quiet, in := runSine(newOctaveSplit(specs, octaveBlock), 40, 0.01, 0.01, 48000)
	gotDB := 20 * math.Log10(quiet[0]/in)
	wantDB := iirResponse(specs[0].sect, 40)
	if math.Abs(gotDB-wantDB) > 0.8 {
		t.Errorf("quiet tone limited unexpectedly: %.2f dB vs cascade %.2f dB", gotDB, wantDB)
	}
}

// writeDEQ writes a DEQ_<driver>.cfg holding one biquad set (four biquads; only
// the first does anything) plus its integer delay — the layout readIIR expects:
// five rows of four (a1, a2, b0, b1, b2), a0 implied 1.
func writeDEQ(t *testing.T, path string, b0, a1, a2 float64, delay int) {
	t.Helper()
	row := func(v float64) []float64 { return []float64{v, 0, 0, 0} }
	coeffs := []float64{}
	coeffs = append(coeffs, row(a1)...)
	coeffs = append(coeffs, row(a2)...)
	coeffs = append(coeffs, []float64{b0, 1, 1, 1}...) // b0 of idle rows is 1 (identity)
	coeffs = append(coeffs, row(0)...)                 // b1
	coeffs = append(coeffs, row(0)...)                 // b2
	b, _ := json.Marshal(map[string]any{"Phase Compensation Integer Delay": delay, "Coefficients": coeffs})
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

// writeDefs writes a "Biquad Definitions" file (a crossover or the global EQ).
func writeDefs(t *testing.T, path string, defs []map[string]any) {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"Biquad Definitions": defs})
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestOctaveLoad proves the runtime read end to end: a directory of made-up .cfg
// files in the vendor layout loads into the five driver specs — the right delays,
// the crossover ++ DEQ ++ global chain lengths — and LoadOctaveSplit builds a
// split whose measured response matches the loaded cascade. No vendor data.
func TestOctaveLoad(t *testing.T) {
	dir := t.TempDir()
	def := func(ftype string, fc, q, g float64) map[string]any {
		return map[string]any{"FilterType": ftype, "Fc": fc, "Q": q, "GaindB": g}
	}
	writeDefs(t, filepath.Join(dir, "GlobalEQ.cfg"), []map[string]any{def("HIGH_SHELF", 2000, 0.707, 1)})
	delays := map[string]int{"Woofer": 0, "Tweeter": 8, "MidRight": 16, "MidTop": 0, "MidLeft": 16}
	for _, d := range octaveDriver {
		var xo []map[string]any
		switch d.name {
		case "Woofer":
			xo = []map[string]any{def("LOW_PASS", 400, 0.707, 0), def("ALL_PASS", 400, 0.707, 0)}
		case "Tweeter":
			xo = []map[string]any{def("HIGH_PASS", 2400, 0.707, 0)}
		default:
			xo = []map[string]any{def("HIGH_PASS", 400, 0.707, 0), def("LOW_PASS", 2400, 0.707, 0)}
		}
		writeDefs(t, filepath.Join(dir, "Crossover_Singleton_"+d.name+".cfg"), xo)
		writeDEQ(t, filepath.Join(dir, "DEQ_"+d.name+".cfg"), 1.0, -0.2, 0.05, delays[d.name])
	}

	specs, err := loadOctaveSpecs(dir)
	if err != nil {
		t.Fatalf("loadOctaveSpecs: %v", err)
	}
	if len(specs) != OctaveDrivers {
		t.Fatalf("loaded %d drivers, want %d", len(specs), OctaveDrivers)
	}
	for i, s := range specs {
		if s.delay != delays[s.name] {
			t.Errorf("%s: delay %d, want %d", s.name, s.delay, delays[s.name])
		}
		// crossover defs + 4 DEQ biquads (one set) + 1 global shelf.
		xoN := map[string]int{"Woofer": 2, "Tweeter": 1, "MidRight": 2, "MidTop": 2, "MidLeft": 2}[s.name]
		if want := xoN + 4 + 1; len(s.sect) != want {
			t.Errorf("%s: %d sections, want %d", s.name, len(s.sect), want)
		}
		if s.outCh != octaveDriver[i].outCh {
			t.Errorf("%s: outCh %d, want %d", s.name, s.outCh, octaveDriver[i].outCh)
		}
	}

	s, loadedDir, err := LoadOctaveSplit([]string{"", dir}, octaveBlock)
	if err != nil {
		t.Fatalf("LoadOctaveSplit: %v", err)
	}
	if loadedDir != dir {
		t.Errorf("loaded from %q, want %q", loadedDir, dir)
	}
	if s.Drivers() != OctaveDrivers {
		t.Fatalf("split has %d drivers, want %d", s.Drivers(), OctaveDrivers)
	}
	drv, in := runSine(s, 700, 0.02, 0.02, 48000)
	want := iirResponse(specs[2].sect, 700)
	got := 20 * math.Log10(drv[2]/in)
	if math.Abs(got-want) > 0.8 {
		t.Errorf("mid-right at 700 Hz: measured %.2f dB, loaded cascade %.2f dB", got, want)
	}

	if _, _, err := LoadOctaveSplit([]string{filepath.Join(dir, "nope")}, octaveBlock); err == nil {
		t.Error("a missing directory should fail to load")
	}
}

// TestOctaveFallback checks the coefficient-free design crossover keeps each band
// on its driver (woofer low, mid mid, tweeter high) so a unit whose files are
// missing still plays safely.
func TestOctaveFallback(t *testing.T) {
	loudest := func(d []float64) int {
		bi, best := -1, -1.0
		for i, v := range d {
			if v > best {
				bi, best = i, v
			}
		}
		return bi
	}
	for _, tc := range []struct {
		hz   float64
		want int
		nm   string
	}{{40, 0, "woofer"}, {800, 3, "a mid"}, {12000, 1, "tweeter"}} {
		d, _ := runSine(NewOctaveCrossover(octaveBlock), tc.hz, 0.02, 0.02, 48000)
		got := loudest(d)
		ok := got == tc.want
		if tc.nm == "a mid" {
			ok = got >= 2 && got <= 4
		}
		if !ok {
			t.Errorf("fallback %.0f Hz (%s): loudest driver %d", tc.hz, tc.nm, got)
		}
	}
}
