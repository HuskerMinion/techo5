//go:build dot && octave

package mic

import (
	"log/slog"

	"github.com/HuskerMinion/techo5/echod/internal/lib/alsa"
	"github.com/HuskerMinion/techo5/echod/internal/lib/echoref"
)

// The Echo Studio (octave) capture path: the stock MT8516 kernel's amzn-mt-spi-pcm FPGA capture is
// PCM device 1 (hw:0,1), 9 channels, S24_3LE at 16/48/96 kHz. Channels 0..6 are the seven microphones
// and channels 7..8 are the card's playback loopback (left/right), measured on the unit in M2:
// quiet captures have ch7/ch8 bit-exact zero, while a tone on the speaker appears coherently on
// ch7/ch8 and acoustically on the microphones. The array accepts 7 microphones averaged for wake /
// AEC, with the same layout as the Dot 2's seven-mic ring.
//
// The loopback is not the speaker, though: it is the card's first slot alone, which is the tweeter.
// Measured on the unit (2027-01-01) with a tone on each of the six playback channels in turn, only
// channel 1 reached ch7/ch8, bit exact: ch7 is every third 48 kHz sample of it (no filter before the
// FPGA takes it to 16 kHz), ch8 the sample after, and the low byte is the top byte of channel 0. The
// mids and the woofer, where the wake word and most of the echo are, are not in it, and what the
// tweeter is sent above 8 kHz folds back under it. With known driver feeds played on the unit, the
// best any 2048-tap filter did from that loopback was 0.4 dB on music-like noise, where the sum of the
// driver slots (speaker.downmixRef) gave 17 to 18 dB. So octave takes the software reference
// (lib/echoref) in ch7/ch8, as the Show 5 and radar do for their own reasons (softref_cronos.go), and
// the loopback goes unused.
const (
	Channels      = 9
	CaptureDevice = 1

	// Mics is how many of the nine channels are microphones; ch7 and ch8 are the playback loopback.
	Mics = 7

	// maxMics is the largest Mics this build has to hold.
	maxMics = 7

	// RefFirst is the first loopback channel and Refs how many follow it, left then right.
	RefFirst = 7
	Refs     = 2

	// CenterMic is the middle microphone in the seven-mic layout.
	CenterMic = 6

	// CancelOnMix runs the echo canceller on the averaged microphone mix, as on the Dot 2.
	CancelOnMix = true
)

// boardReferenceFollows reports whether a silent reference means a silent speaker: only where the
// reference is the card's own loopback, which octave keeps just for a capture that cannot be placed in
// time (openDevice). The software reference it otherwise runs on is what the daemon sent, not what the
// card played.
func boardReferenceFollows() bool { return !echoref.InUse() }

// adcs is unused on octave (routeInputsOctave writes the ADC5140 controls directly), but gain.go
// references it on every non-panel build.
var adcs = []string{"A", "B"}

// MediaService is the init service that holds the capture device on Fire OS.
const MediaService = "media"

// VendorBeamformer is off: the coefficient sets the daemon reads are the Dot 2's seven-microphone
// tuning, not the Studio's FPGA/ADC5140 front end.
const VendorBeamformer = false

const vendorBeamformerSkipped = false

// resetsOnMute is false: the mute latch leaves the ADC5140 path alone.
func resetsOnMute() bool { return false }

// openDevice opens the FPGA capture with the software reference written over its loopback channels
// (see the top of this file for why). withSoftRef is not used: in dot builds it engages on radar only,
// and left octave on the tweeter-only loopback.
func openDevice() (capture, error) {
	c, err := openPlain()
	if err != nil {
		return nil, err
	}
	d, ok := c.(delayedCapture)
	if !ok || Refs != 2 {
		return c, nil
	}
	echoref.Use(true)
	echoref.Rejoin()
	return &softRefCapture{delayedCapture: d, clock: echoref.NewClock(Rate)}, nil
}

func init() { routeInputsHook = routeInputsOctave }

// routeInputsOctave writes the capture controls that are not the analog gain. The full stock
// mixer_paths.xml initialisation is also applied by the octave boot script before echod starts; these
// writes make a capture reopen self-sufficient.
func routeInputsOctave() {
	m, err := alsa.OpenMixer(Card)
	if err != nil {
		slog.Error("opening the mixer failed", "err", err)
		return
	}
	defer m.Close()

	// Enum first: AIN Mux selects the external ADC path into the AFE and DAIBT Mux routes the
	// capture back end. These are the capture-relevant controls from the stock mixer_paths.xml
	// /com/amazon/echo/octave init sequence. The amplifier stays off; the speaker path owns it.
	if err := m.SetEnum("AIN Mux", "EXT ADC"); err != nil {
		slog.Warn("octave capture: AIN Mux", "err", err)
	}
	if err := m.SetEnum("DAIBT Mux", "MRG"); err != nil {
		slog.Warn("octave capture: DAIBT Mux", "err", err)
	}
	for _, c := range []octaveControl{
		{"INT ADDA O03_O04 Switch", 1},
		{"MRG BT O02 Switch", 1},
		{"PCM0 O02 Switch", 0},
		{"O03 I05 Switch", 1},
		{"O04 I06 Switch", 1},
		{"O03 I07 Switch", 0},
		{"O04 I08 Switch", 0},
		{"O05 I05 Switch", 0},
		{"O06 I06 Switch", 0},
		{"O05 I07 Switch", 0},
		{"O06 I08 Switch", 0},
		{"O11 I02 Switch", 0},
		{"O09 I03 Switch", 1},
		{"O10 I04 Switch", 1},
		{"I2S O03_O04 Switch", 1},
		{"ADC Reset A", 1},
		{"ADC Reset B", 1},
		{"Ch1 Slot Offset A", 3},
		{"Ch2 Slot Offset A", 2},
		{"Ch3 Slot Offset A", 1},
		{"Ch4 Slot Offset A", 0},
		{"Ch1 Slot Offset B", 4},
		{"Ch2 Slot Offset B", 7},
		{"Ch3 Slot Offset B", 5},
		{"Ch4 Slot Offset B", 6},
		{"Ch1 Digital Capture Vol A", 201},
		{"Ch2 Digital Capture Vol A", 201},
		{"Ch3 Digital Capture Vol A", 201},
		{"Ch4 Digital Capture Vol A", 201},
		{"Ch1 Digital Capture Vol B", 201},
		{"Ch2 Digital Capture Vol B", 0},
		{"Ch3 Digital Capture Vol B", 201},
		{"Ch4 Digital Capture Vol B", 201},
		{"DRE Trigger Level A", 4},
		{"DRE Max Gain A", 11},
		{"DRE Trigger Level B", 4},
		{"DRE Max Gain B", 11},
		{"Ch1 DRE Enable A", 0},
		{"Ch2 DRE Enable A", 0},
		{"Ch3 DRE Enable A", 0},
		{"Ch4 DRE Enable A", 0},
		{"Ch1 DRE Enable B", 0},
		{"Ch2 DRE Enable B", 0},
		{"Ch3 DRE Enable B", 0},
		{"Ch4 DRE Enable B", 0},
		{"Aux_Audio_Enable", 1},
		{"SPDIF In En", 1},
	} {
		if !octaveWrite(m, c.name, c.value) {
			continue
		}
	}
}

// setBoardGain writes the TLV320ADC5140 analog channel gains (Ch%d Gain A/B, 0..42 dB). The two
// converters have four channels each; only seven microphones are used, so the unused eighth is
// harmless. The analog gain is applied ahead of the digital capture volume and FPGA, as on the Dots.
func setBoardGain(m *alsa.Mixer, db int) bool {
	if db < 0 {
		db = 0
	}
	if db > 42 {
		db = 42
	}
	for _, conv := range []string{"A", "B"} {
		for ch := 1; ch <= 4; ch++ {
			name := "Ch" + itoa(ch) + " Gain " + conv
			c, err := m.Lookup(name)
			if err != nil {
				slog.Warn("octave capture: mixer control not on this unit", "control", name)
				continue
			}
			if err := m.Set(c, uint32(db)); err != nil {
				slog.Error("setting microphone gain failed", "control", name, "err", err)
				return true
			}
		}
	}
	slog.Info("microphone gain", "db", db)
	return true
}

type octaveControl struct {
	name  string
	value uint32
}

func octaveWrite(m *alsa.Mixer, name string, v uint32) bool {
	c, err := m.Lookup(name)
	if err != nil {
		slog.Warn("octave capture: mixer control not on this unit", "control", name)
		return false
	}
	if err := m.Set(c, v); err != nil {
		slog.Error("octave capture: mixer write failed", "control", name, "err", err)
		return false
	}
	return true
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [8]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
