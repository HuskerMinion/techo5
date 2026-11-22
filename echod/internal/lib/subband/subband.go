// Package subband is the beamformer the device shipped with: a DFT-modulated filter bank feeding a
// fixed filter-and-sum beamformer, both driven by the vendor's own coefficients.
//
// It is not a better delay-and-sum. Delay-and-sum aligns whole microphones by a fractional sample
// and averages them, which is one gain and one delay per microphone. This has a complex weight per
// band, beam, tap and microphone — thousands of them, generated for this enclosure — so it can shape
// its response differently at 300 Hz than at 3 kHz, which an array 36 mm across needs to do.
//
// The coefficients are on every device we install to and are not ours to ship, so they are read
// from the vendor partition at runtime and this whole mixing option is absent when they are not
// there.
package subband

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// geometry is the shape of one vendor front end. Fire OS 5 and Fire OS 6 ship different ones, and a
// file belongs to exactly one: reading either with the other's dimensions would point the beams at
// nothing, so nothing here is shared between them.
type geometry struct {
	name string

	// Bands is how many subbands carry the signal. The bank is real-input, so these are the lower
	// half of the transform.
	Bands int

	// FFTLen is the transform the fold feeds, and Hop how many new samples each frame takes. Two
	// samples of transform per sample of hop makes the bank twice oversampled, which is what keeps
	// aliasing low enough to filter inside a band.
	FFTLen int
	Hop    int

	// WindowLen is the prototype filter.
	WindowLen int

	// Beams over the circle, and Taps how deep each band's filter is.
	Beams int
	Taps  int

	// How the coefficient file is laid out: order names the four axes outermost first, perGroup how
	// many bands share a block, split whether a block's real parts come before its imaginary ones
	// rather than interleaved, and tapDown whether taps count backwards.
	order    axes
	perGroup int
	split    bool
	tapDown  bool

	// mics are the array channels the weights were generated for, in the order the file holds them.
	// Fire OS 6 beamforms over four of the seven.
	mics []int

	// boostDB is the gain the vendor applies after the beamformer. The weights are not normalized,
	// and without it the mix lands well below the center mic.
	boostDB float64

	windowFile  string
	weightsFile string

	// hardware is the name the vendor's AFE.cfg gives the device ("Hardware Definition", "Name"), for a
	// front end whose files are named like another device's: the 2nd gen Echo Show 8 ships the Dot's
	// Fire OS 6 file names with weights generated for its own array. Empty matches any device that has
	// the files.
	hardware string
}

// The front ends, from each firmware's own AFE.cfg. One that names its hardware is read only on that
// hardware, and there ahead of the others (Load), since it shares their file names.
var known = []geometry{
	{
		name:        "FilterBank_640 + FBF",
		Bands:       64,
		FFTLen:      128,
		Hop:         64,
		WindowLen:   640,
		Beams:       6,
		Taps:        4,
		order:       "aetm",
		perGroup:    4,
		split:       true,
		tapDown:     true,
		mics:        []int{0, 1, 2, 3, 4, 5, 6},
		boostDB:     7.2,
		windowFile:  "coefs_FilterBank_640.cfg",
		weightsFile: "coefs_FBF.cfg",
	},
	{
		// "ASR FilterBank" and "ASR FixedBeamFormerV2", whose Channel Map is [1,2,4,5] with the
		// comment "This selects 4 mics out of 7". LowLatency is what it names for both the normal and
		// the diffused noise case, with EVD disabled.
		//
		// The file runs beam, microphone, band, tap, with real and imaginary parts interleaved, and
		// the Channel Map's numbers are this array's channels as they stand. Read that way the eight
		// beams face 45 degrees apart, each 10-15 dB louder toward its own direction than away from
		// it; read as microphone, band, beam, tap over [0,3,2,1], as this once was, no beam is more
		// than about a decibel louder than another anywhere, which TestVendorBeamsPointSomewhere
		// reports as six of eight beams winning. A band stepping every 16 values fits both readings,
		// which is how the wrong one passed for right.
		name:        "FilterBank_768cvxGLow + FBFV2 8 beams",
		Bands:       128,
		FFTLen:      256,
		Hop:         128,
		WindowLen:   768,
		Beams:       8,
		Taps:        4,
		order:       "emat",
		perGroup:    1,
		mics:        []int{1, 2, 4, 5},
		boostDB:     7.2,
		windowFile:  "coefs_FilterBank_AnalysisSynthesis_768cvxGLow.cfg",
		weightsFile: "coefs_FBFV2_LowLatency_8beams.cfg",
	},
	{
		// The Echo 2nd gen: the same bank and eight four-tap beams over four of the seven
		// microphones, channels [0,1,3,4] as its AFE.cfg "ASR MicChannelMapper" selects, in a file of
		// its own. Read with them, the beams face 45 degrees apart, 20 dB or more louder toward their
		// own direction than away; any other selection or order leaves most facing one way. The file
		// runs beam, microphone, band, tap, real and imaginary side by side.
		name:        "FilterBank_768cvxGLow + FBFV2 8 beams, 4mics Sq",
		Bands:       128,
		FFTLen:      256,
		Hop:         128,
		WindowLen:   768,
		Beams:       8,
		Taps:        4,
		order:       "emat",
		perGroup:    1,
		mics:        []int{0, 1, 3, 4},
		boostDB:     7.2,
		windowFile:  "coefs_FilterBank_AnalysisSynthesis_768cvxGLow.cfg",
		weightsFile: "coefs_FBFV2_4micsSq_8beams_idnr_m15_lowLatency.cfg",
	},
	{
		// The 2nd gen Echo Show 8 (athena): "ASR FilterBank" and "ASR FixedBeamFormerV2" as on the Dot's
		// Fire OS 6, 8 beams of 4 taps, EVD disabled, but over its own four microphones and with no
		// Channel Map: every channel of the array reaches the beamformer.
		//
		// The file runs beam, microphone, band, tap, as the Dot 2's does. The weights go round the array
		// in the order ch0, ch3, ch2, ch1 (back left, front left, front right, back right on TECHO5's
		// kernel: tools/linux/athena/kernel/README.md, "Microphones"); in the channels' own order
		// every direction came out of the same beam. The order was found on a unit (2026-11-22) by
		// running every layout and map over recordings of speech and claps from known directions:
		// with it, the winning beam moves one step for every 45 degrees the talker does, beam 6 in
		// front, 0 to the left, 4 to the right. It is fixed only up to a quarter turn of the array,
		// which moves which beam faces where and nothing else.
		name:      "Athena FilterBank_768cvxGLow + FBFV2 8 beams",
		hardware:  "Athena",
		Bands:     128,
		FFTLen:    256,
		Hop:       128,
		WindowLen: 768,
		Beams:     8,
		Taps:      4,
		order:     "emat",
		perGroup:  1,
		mics:      []int{0, 3, 2, 1},
		// "ASR Output Gain" in athena's AFE.cfg.
		boostDB:     6.0236,
		windowFile:  "coefs_FilterBank_AnalysisSynthesis_768cvxGLow.cfg",
		weightsFile: "coefs_FBFV2_LowLatency_8beams.cfg",
	},
}

// Inputs is how many microphones the weights combine.
func (g geometry) Inputs() int { return len(g.mics) }

// Channels is how many the array has to deliver for the selection above to be satisfiable.
func (g geometry) Channels() int {
	most := 0
	for _, m := range g.mics {
		most = max(most, m)
	}
	return most + 1
}

// The beam is chosen on roughly 250 Hz to 4 kHz. Below that the array has no directivity to speak of
// and the room has most of its energy; above it, little of speech is left. The bank spans 8 kHz
// whatever its width, so the edges follow the band count.
func (g geometry) firstSpeechBand() int { return g.Bands / 32 }
func (g geometry) lastSpeechBand() int  { return g.Bands / 2 }

// holdFrames is how long a direction has to keep winning before the beam switches — about 160 ms, so
// a door closing off to one side does not swing the beam mid-word. A frame is Hop samples at 16 kHz.
func (g geometry) holdFrames() int { return 160 * 16000 / 1000 / g.Hop }

// VendorDir is where the vendor keeps its tuning.
const VendorDir = "/vendor/etc/audio-algorithms"

// Weights is everything parsed out of the vendor's files, shared by every stream that uses it.
type Weights struct {
	g geometry

	// window is the filter bank's prototype.
	window []float32

	// fbf is the beamformer, indexed by weight below.
	fbf []complex64
}

// weight is the microphone weights for one band, beam and tap.
func (w *Weights) weight(band, beam, tap int) []complex64 {
	n := w.g.Inputs()
	at := ((band*w.g.Beams+beam)*w.g.Taps + tap) * n
	return w.fbf[at : at+n]
}

// Bands and Beams describe what was loaded, for whoever wants to say so.
func (w *Weights) Bands() int   { return w.g.Bands }
func (w *Weights) Beams() int   { return w.g.Beams }
func (w *Weights) Name() string { return w.g.name }
func (w *Weights) Inputs() int  { return w.g.Inputs() }

// Load reads the coefficients out of a directory, normally VendorDir. Which front end a device has is
// decided by which weights are there.
func Load(dir string) (*Weights, error) {
	hardware := hardwareName(filepath.Join(dir, "AFE.cfg"))
	// A front end made for this hardware first: its files can carry another device's names, and the
	// device may hold that device's set as well.
	for _, own := range []bool{true, false} {
		for _, g := range known {
			if (g.hardware != "") != own || (own && g.hardware != hardware) {
				continue
			}
			if _, err := os.Stat(filepath.Join(dir, g.weightsFile)); err != nil {
				continue
			}
			return g.load(dir)
		}
	}
	return nil, fmt.Errorf("%s holds none of the coefficient sets we know", dir)
}

// hardwareNamePattern is the device's name in AFE.cfg's "Hardware Definition": the first "Name" after
// it. The file is JSON with C comments, which encoding/json does not take, and the name is all that is
// wanted from it.
var hardwareNamePattern = regexp.MustCompile(`"Name"\s*:\s*"([^"]*)"`)

// hardwareName is the name AFE.cfg gives the device, or empty without one.
func hardwareName(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	_, after, ok := strings.Cut(string(b), `"Hardware Definition"`)
	if !ok {
		return ""
	}
	m := hardwareNamePattern.FindStringSubmatch(after)
	if m == nil {
		return ""
	}
	return m[1]
}

func (g geometry) load(dir string) (*Weights, error) {
	window, err := readFloats(filepath.Join(dir, g.windowFile), g.WindowLen)
	if err != nil {
		return nil, err
	}
	w := &Weights{g: g, window: window}
	if err := w.readFBF(filepath.Join(dir, g.weightsFile)); err != nil {
		return nil, err
	}
	return w, nil
}
