//go:build dot && lidar

package mic

import (
	"fmt"
	"log/slog"

	"github.com/HuskerMinion/techo5/echod/internal/lib/alsa"
)

// The Echo Plus 2nd gen (lidar) capture path on mainline Linux (mt8516-amazon-lidar): seven
// microphones on four TI TLV320ADC3101 converters (i2c0 0x18..0x1b, prefixes ADC1..ADC4, mainline
// tlv320adc3xxx driver) feeding TDM_IN_FE (hw:0,1 "Microphone Capture") as 8-channel S32_LE at 48 kHz.
// Channels 0..5 are the six ring microphones (32 mm radius, 60 degrees apart clockwise seen from above;
// mic 2 next to Action, mic 5 next to Mic Mute), channel 6 is the center microphone, and channel 7 is
// the fourth converter's unused right input.
//
// The playback reference is AWB_FE (hw:0,2 "Playback Reference Capture"): 2-channel S16_LE at 48 kHz
// looping back DL1 through the AFE interconnect (O05/O06 from I05/I06). Both streams open at 48 kHz
// and are decimated 3:1 to 16 kHz in pairedCapture (athena.go) with equal-delay filters, falling back
// to the software reference (lib/echoref) if AWB_FE cannot be opened.
//
// TODO: Measure on a lidar unit:
//   - echo coupling and lag with `echod tools echo` (CancelOnMix, near-voice levels in near_levels_*.go);
//   - microphone-to-LED-ring angle alignment with `echod tools beamcal` (arrayGeometry);
//   - whether releasing the hardware privacy latch resets the TLV320ADC3101 converters (resetsOnMute);
//   - whether toggling `ADC1..4 PGA Capture Switch` while streaming is click-free for privacy.SetCodec.
const (
	Channels      = 9
	CaptureDevice = lidarMicDevice

	// Mics is the seven wired microphones (ring 0..5, center 6); RefFirst is the two playback
	// reference channels placed after them in the 16 kHz interleaved frame.
	Mics     = 7
	RefFirst = 7
	Refs     = 2

	// maxMics is the largest Mics this build has to hold.
	maxMics = 7

	// CenterMic is channel 6, the center microphone on the array.
	CenterMic = 6

	// CancelOnMix runs the echo canceller on the chosen mix.
	CancelOnMix = true

	lidarMicDevice   = 1 // TDM_IN_FE ("Microphone Capture")
	lidarMicChannels = 8 // 4x stereo TLV320ADC3101 TDM slots; ch7 unused
	lidarMicRate     = 48000

	lidarRefDevice = 2 // AWB_FE ("Playback Reference Capture")
	lidarRefRate   = 48000
)

// lidarADCs are the four TLV320ADC3101 sound-name-prefix values from the lidar mainline device tree.
var lidarADCs = []string{"ADC1", "ADC2", "ADC3", "ADC4"}

// lidarControls enable the differential microphone inputs and unmute the PGAs on all four
// TLV320ADC3101 converters (mainline tlv320adc3xxx control names).
var lidarControls = lidarBuildControls()

func lidarBuildControls() []athenaControl {
	c := make([]athenaControl, 0, len(lidarADCs)*3)
	for _, adc := range lidarADCs {
		c = append(c,
			athenaControl{adc + " Left Input DIF_2L_3L Capture Switch", 1},
			athenaControl{adc + " Right Input DIF_2R_3R Capture Switch", 1},
			athenaControl{adc + " PGA Capture Switch", 1},
		)
	}
	return c
}

// lidarRefControls route DL1 (I05/I06) into AWB (O05/O06) on the MT8516 AFE. The mainline AFE driver
// enables these at probe; writing them here ensures the loopback path stays connected.
var lidarRefControls = []athenaControl{
	{"O05 I05 Switch", 1},
	{"O06 I06 Switch", 1},
}

var lidarKernel = athenaKernel{
	micDevice:   lidarMicDevice,
	micChannels: lidarMicChannels,
	micUse:      Mics,
	micFull:     1 << 31, // S32_LE, 24-bit left-aligned in 32-bit TDM slots
	refDevice:   lidarRefDevice,
	refName:     "Playback Reference Capture",
	refControls: lidarRefControls,
	controls:    lidarControls,
	softRef:     true,
	micRates:    []int{lidarMicRate},
	refRate:     lidarRefRate,
	micPeriods:  8,
	refPeriods:  8,
}

// boardKernel is the lidar capture description handed to pairedCapture (athena.go).
var boardKernel = &lidarKernel

// boardReferenceFollows reports whether a silent reference means a silent speaker: only while the
// card's AWB_FE loopback is in use rather than the software reference fallback.
func boardReferenceFollows() bool { return pairedHardRef.Load() }

// adcs is empty: the older Fire OS ADC_A..D controls in gain.go are not used on mainline tlv320adc3xxx.
var adcs []string

// setBoardGain sets analog PGA gain on all four TLV320ADC3101 converters. Mainline tlv320adc3xxx
// exposes "ADC<n> PGA Capture Volume" with range 0..80 (0..40 dB in 0.5 dB steps), two channels per
// control; alsa.Mixer.Set writes both channels and athenaGainWrite clamps to the control's range.
func setBoardGain(m *alsa.Mixer, db int) bool {
	steps := db * 2
	for _, adc := range lidarADCs {
		if !athenaGainWrite(m, fmt.Sprintf("%s PGA Capture Volume", adc), steps) {
			return true
		}
	}
	slog.Info("microphone gain", "db", db)
	return true
}

// MediaService is empty: lidar runs mainline Linux without Android's media service.
const MediaService = ""

// VendorBeamformer is off: Fire OS's vendor subband coefficients are not loaded on lidar.
const VendorBeamformer = false

// vendorBeamformerSkipped is false: this board was never offered it.
const vendorBeamformerSkipped = false

// resetsOnMute is false until tested against the hardware privacy latch on a lidar unit.
func resetsOnMute() bool { return false }

// openDevice opens the paired TDM_IN + AWB capture.
func openDevice() (capture, error) { return openAthena() }
