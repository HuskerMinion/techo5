package asp

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// LaserTuning is the Echo 4th gen's three-driver vendor speaker tuning (AFE.cfg "Hardware Definition"
// "Laser", the Singleton config), run at Rate.
//
// Fire OS's playback chain for this board is, in order: UserEQ (flat on the shipped unit) -> Volume
// Dependent EQ -> content EQ and a matrix mixer that fans the channels out to the three drivers -> a
// per-driver crossover (MatrixMixerSingleton's Crossover_Singleton_{Left,Right,Woofer}.cfg) -> a
// per-driver driver EQ (DriverIIREQ's DEQ_{Left,Right,Woofer}.cfg, by speaker vendor) -> two limiter
// groups, the tweeters linked ("Multiband Limiter LR" + "Full Band Limiter LR") and the woofer on its
// own ("Multiband Limiter Woofer" + "Full Band Limiter Woofer").
//
// laser feeds the engine a stereo mix, so this renders the three physical drivers from L and R: the
// left tweeter is L high-passed and driver-EQ'd, the right tweeter the same of R, and the woofer the
// low-passed mono sum. The crossovers are fourth-order Linkwitz-Riley (two Butterworth sections at
// 1600 Hz) plus a 20 Hz subsonic high-pass, so the tweeters and the woofer sum back flat acoustically.
// The two tweeters share one limiter's gain as the vendor links them; the woofer keeps its own, which
// is where the driver EQ's ~tens of dB of bass lift is held off the cone.
//
// The files are Amazon's and are adopted onto the unit from its own Fire OS partition at run time
// (StoreVendorDir / VendorDir); none is shipped in this tree.
type LaserTuning struct {
	// volEQ holds every Volume Dependent EQ bucket's biquads; volL and volR run the selected one over
	// the left and right channels with their own history. levels are the buckets' upper bounds.
	volEQ      [][]iirSection
	levels     []float64
	volL, volR cascade
	bucket     int

	// crossover per driver (Butterworth sections designed from the Crossover_Singleton_* files), each
	// with its own history.
	xoL, xoR, xoW cascade
	// driver EQ per driver (the DEQ_* biquads).
	deqL, deqR, deqW cascade
	driverFiles      [3]string

	// lrDyn limits the two tweeters together; wDyn limits the woofer. Both are the vendor's frame
	// limiters (blocklim.go), read from the board's per-group AFE.cfg sections.
	lrDyn, wDyn *blockDyn
}

// laserDrivers names the three drivers in the order this tuning renders them.
var laserDrivers = [3]string{"Left", "Right", "Woofer"}

// LoadLaserTuning reads the laser tuning's files out of dir for a stream whose period is block samples
// long. block sizes the limiters' re-framing around the vendor's 384-sample frames.
func LoadLaserTuning(dir string, block int) (*LaserTuning, error) {
	t := &LaserTuning{}

	// Volume Dependent EQ: the ten VolEQ files, 0.1..1.0 of full volume.
	for i := 1; i <= 10; i++ {
		name := fmt.Sprintf("VolEQ_%d0.cfg", i)
		if i == 10 {
			name = "VolEQ_100.cfg"
		}
		v, err := readIIR(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		if len(t.volEQ) > 0 && len(v) != len(t.volEQ[0]) {
			return nil, fmt.Errorf("asp: %s has %d biquads, VolEQ_10.cfg %d", name, len(v), len(t.volEQ[0]))
		}
		t.volEQ = append(t.volEQ, v)
		t.levels = append(t.levels, float64(i)/10)
	}
	t.bucket = len(t.volEQ) - 1 // the loudest, where a never-set volume starts
	t.volL = newCascade(t.volEQ[t.bucket])
	t.volR = newCascade(t.volEQ[t.bucket])

	// Driver EQ, by speaker vendor where the unit was built with one of its own (laserVendorFile).
	for i, d := range laserDrivers {
		path, name := laserVendorFile(dir, "DEQ_"+d+".cfg")
		s, err := readIIR(path)
		if err != nil {
			return nil, err
		}
		t.driverFiles[i] = name
		switch i {
		case 0:
			t.deqL = newCascade(s)
		case 1:
			t.deqR = newCascade(s)
		case 2:
			t.deqW = newCascade(s)
		}
	}

	// Per-driver crossover.
	for i, d := range laserDrivers {
		bq, err := readCrossover(filepath.Join(dir, "Crossover_Singleton_"+d+".cfg"))
		if err != nil {
			return nil, err
		}
		switch i {
		case 0:
			t.xoL = bq
		case 1:
			t.xoR = bq
		case 2:
			t.xoW = bq
		}
	}

	// Limiter groups. The tweeters are two channels linked, the woofer one. Throttling is laid out
	// differently here ("Woofer Audio Throttling") than on the Dot 5, so it is not read: the limiters
	// keep the file's ceilings, which is the protection that matters.
	lr, err := readLimitsNamed(filepath.Join(dir, "AFE.cfg"), "Multiband Limiter LR", "Full Band Limiter LR", false)
	if err != nil {
		return nil, err
	}
	w, err := readLimitsNamed(filepath.Join(dir, "AFE.cfg"), "Multiband Limiter Woofer", "Full Band Limiter Woofer", false)
	if err != nil {
		return nil, err
	}
	t.lrDyn = newBlockDyn(lr, Rate, 2, block)
	t.wDyn = newBlockDyn(w, Rate, 1, block)
	return t, nil
}

// laserVendorFile is the vendor's copy of name where the unit names a speaker vendor and a file of that
// vendor's is in dir (GGEC_DEQ_Left.cfg for a GGEC unit), else name itself. The laser names its vendor
// as "Tweeter:GGEC;Woofer:GGEC" in spk_vendor_mix, not the Dot's "FULLRANGE:...", so it is read here.
func laserVendorFile(dir, name string) (path, used string) {
	if v := laserSpeakerVendor(); v != "" && !strings.ContainsAny(v, `/\.`) {
		vn := v + "_" + name
		if _, err := os.Stat(filepath.Join(dir, vn)); err == nil {
			return filepath.Join(dir, vn), vn
		}
	}
	return filepath.Join(dir, name), name
}

// laserSpeakerVendor reads the speaker vendor from spk_vendor_mix, which the laser writes as
// "Tweeter:<V>;Woofer:<V>"; the single vendor token is returned (empty if the two differ or it is
// unreadable).
func laserSpeakerVendor() string {
	b, err := os.ReadFile(SpeakerVendorMix)
	if err != nil {
		return ""
	}
	s := strings.ToUpper(strings.TrimSpace(strings.TrimRight(string(b), "\x00")))
	var vendor string
	for _, part := range strings.Split(s, ";") {
		_, v, ok := strings.Cut(part, ":")
		v = strings.TrimSpace(v)
		if !ok || v == "" {
			continue
		}
		if vendor == "" {
			vendor = v
		} else if vendor != v {
			return "" // tweeter and woofer built by different vendors: no single prefix
		}
	}
	return vendor
}

// readCrossover designs the Butterworth sections of a Crossover_Singleton_*.cfg. The file lists its
// biquads as five four-section groups, one per input channel (L, R, C, LFE, T); since the engine's
// source is stereo and the L and R groups are the same filter, the first group is taken as the
// driver's crossover. Every section is a Butterworth low or high pass (Q 0.707) at 0 dB.
func readCrossover(path string) (cascade, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var f struct {
		Bypass     bool        `json:"Bypass"`
		NumBiquads int         `json:"NumBiquads"`
		Biquads    []peqFilter `json:"Biquad Definitions"`
	}
	if err := json.Unmarshal(stripComments(raw), &f); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if f.Bypass {
		return cascade{}, nil
	}
	group := len(f.Biquads)
	if f.NumBiquads > 0 && f.NumBiquads%5 == 0 {
		group = f.NumBiquads / 5 // one input-channel group
	}
	var out cascade
	for i, b := range f.Biquads {
		if i >= group {
			break
		}
		if b.GaindB != 0 {
			return nil, fmt.Errorf("%s: biquad %d is a %s with %+g dB; the crossover is expected at unity",
				path, i+1, b.FilterType, b.GaindB)
		}
		switch b.FilterType {
		case "BYPASS":
			continue
		case "LOW_PASS":
			if b.Fc <= 0 || b.Fc >= Rate/2 {
				return nil, fmt.Errorf("%s: biquad %d, a low pass at %g Hz, is not a filter", path, i+1, b.Fc)
			}
			out = append(out, newButterworth(b.Fc, Rate, false))
		case "HIGH_PASS":
			if b.Fc <= 0 || b.Fc >= Rate/2 {
				return nil, fmt.Errorf("%s: biquad %d, a high pass at %g Hz, is not a filter", path, i+1, b.Fc)
			}
			out = append(out, newButterworth(b.Fc, Rate, true))
		default:
			return nil, fmt.Errorf("%s: biquad %d is a %s, which the crossover loader does not know",
				path, i+1, b.FilterType)
		}
	}
	return out, nil
}

// DriverFiles are the three driver-EQ file names that loaded, for logging which vendor's EQ a unit took.
func (t *LaserTuning) DriverFiles() [3]string { return t.driverFiles }

// Delay is how many samples late the drivers come out. Both limiter groups have the same look-ahead
// and re-framing, so the drivers stay aligned; the crossover and driver EQ are IIR and add no integer
// delay.
func (t *LaserTuning) Delay(block int) int { return t.lrDyn.delay(block) }

// Process renders one period: l and r are the stereo input (consumed), and the left tweeter, right
// tweeter and woofer are written to tL, tR and w. All five are the same length.
func (t *LaserTuning) Process(l, r, tL, tR, w []float32) {
	n := len(l)
	tL, tR, w = tL[:n], tR[:n], w[:n]

	// Front: the Volume Dependent EQ over each channel (UserEQ is flat on the shipped unit, so it is
	// not run). The woofer takes the mono sum of the front-EQ'd channels.
	copy(tL, l[:n])
	copy(tR, r[:n])
	t.volL.process(tL)
	t.volR.process(tR)
	for i := 0; i < n; i++ {
		w[i] = 0.5*tL[i] + 0.5*tR[i]
	}

	// Per-driver crossover, then driver EQ.
	t.xoL.process(tL)
	t.xoR.process(tR)
	t.xoW.process(w)
	t.deqL.process(tL)
	t.deqR.process(tR)
	t.deqW.process(w)

	// Protection: the tweeters limited together, the woofer on its own.
	t.lrDyn.processN([][]float32{tL, tR})
	t.wDyn.processN([][]float32{w})
}

// Volume tells the tuning what fraction of full volume is playing: it selects the Volume Dependent EQ
// bucket (its filters swapped at their own state, so the sound moves rather than clicks) and the
// limiters' volume step.
func (t *LaserTuning) Volume(of float64) {
	b := len(t.levels) - 1
	for i, up := range t.levels {
		if of <= up {
			b = i
			break
		}
	}
	if b != t.bucket {
		t.bucket = b
		t.volL.use(t.volEQ[b])
		t.volR.use(t.volEQ[b])
	}
	t.lrDyn.volume(b)
	t.wDyn.volume(b)
}

// Throttle tells the woofer's limiter how hot the unit is (0 for none to 3 for the most). The tweeters
// are not throttled on this board.
func (t *LaserTuning) Throttle(state int) {
	t.lrDyn.throttle(state)
	t.wDyn.throttle(state)
}

// Reset starts every filter and both limiters again: the history is no longer about what is playing.
func (t *LaserTuning) Reset() {
	t.volL.reset()
	t.volR.reset()
	t.xoL.reset()
	t.xoR.reset()
	t.xoW.reset()
	t.deqL.reset()
	t.deqR.reset()
	t.deqW.reset()
	t.lrDyn.reset()
	t.wDyn.reset()
}
