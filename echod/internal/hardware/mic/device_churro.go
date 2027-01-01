//go:build dot && cannoli && churro

package mic

import (
	"fmt"
	"log/slog"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/privacy"
	"github.com/HuskerMinion/techo5/echod/internal/lib/alsa"
)

// The Echo Pop 1st gen (churro) capture path, the Echo Dot 5th gen's (device_cannoli.go) on the same
// MT8519 and Linux 6.18: the converters' own stream on the speaker's card, UL9 (mt-snd-card's capture
// device 9, "hw:0,9"), opened six wide at 48 kHz, 32 bits (S32_LE, left-aligned), with the playback
// looped into the same stream as the echo reference.
//
// The microphones go into two TI TLV320ADC5120 converters, each with two inputs, which the mainline
// tlv320adcx140 driver exposes under the prefixes ADC0 (i2c bus 3, 0x4e) and ADC1 (bus 1, 0x4e). Read on
// one unit (2026-12-17, 6.18 kernel): the board has three microphones, not four. UL9's channels 0..2 are
// them (ADC0 CH1 and CH2, ADC1 CH2), channel 3 is ADC1 CH1, which is not wired (the stock device tree's
// channel-enable-map leaves it out), and channels 4 and 5 are the playback. So the frame takes the first
// three and never the fourth.
//
// The inputs have to be single-ended, as the stock board has them: each input's P and M muxes on "Line In"
// (P first, then M) and the 10 kOhm input resistor (churroControls); the analog muxes are left as the driver
// has them. Which port on the enclosure is which channel has not been measured.
const (
	Channels      = 5
	CaptureDevice = churroMicDevice

	Mics     = 3
	RefFirst = 3
	Refs     = 2

	maxMics = 3

	// CenterMic: no microphone in the middle, and no echo coupling has been measured on this board
	// (`echod tools echo`), so ch0 stands in until it is.
	CenterMic = 0

	// CancelOnMix runs the canceller on the chosen mix, so Microphone mixing decides what the wake word
	// hears over music too.
	CancelOnMix = true

	churroMicDevice = 9
	// churroMicChannels: UL9 opened six wide, O26..O31: the converters' four slots, then the playback.
	churroMicChannels = 6
	// churroMicRate is the AFE's rate on this board: 48 kHz, where the Dot 5's is 96.
	churroMicRate = 48000
)

// churroStreamRef are UL9's channels 4 and 5 (O30, O31), where churroRefControls put DL2's two channels
// (I40, I41): the stream the speaker plays, recorded with the microphones on the same memory interface
// and clock, as on the Echo Dot 5th gen (cannoliStreamRef).
var churroStreamRef = []int{4, 5}

var churroRefControls = []athenaControl{
	{"O30 I40 Switch", 1},
	{"O31 I41 Switch", 1},
}

// churroADCs are the converters' control prefixes, and churroInputs their inputs.
var (
	churroADCs   = []string{"ADC0", "ADC1"}
	churroInputs = []int{1, 2}
)

// churroControls set both converters up: the channel enables (the software mute's own switches, see
// athenaChannelEnable), unity digital volume (201, the driver's default), single-ended inputs (muxes on
// "Line In", P before M, and the 10 kOhm resistor), and the interconnect from eTDM1's slots into UL9's
// first four channels, O28 and O29 crossed (I45, I44) as the board wires them.
var churroControls = churroBuildControls()

func churroBuildControls() []athenaControl {
	var c []athenaControl
	for _, adc := range churroADCs {
		for _, in := range churroInputs {
			c = append(c,
				athenaControl{fmt.Sprintf("%s CH%d_ASI_EN Switch", adc, in), 1},
				athenaControl{fmt.Sprintf("%s Digital CH%d Out Volume", adc, in), 201},
				// P first, then M: "Line In" (1) on both is single-ended.
				athenaControl{fmt.Sprintf("%s MIC%dP Input Mux", adc, in), 1},
				athenaControl{fmt.Sprintf("%s MIC%dM Input Mux", adc, in), 1},
				athenaControl{fmt.Sprintf("%s IN%d Analog Mic Resistor", adc, in), 1}, // 10 kOhm
			)
		}
	}
	return append(c,
		athenaControl{"O26 I42 Switch", 1},
		athenaControl{"O27 I43 Switch", 1},
		athenaControl{"O28 I45 Switch", 1},
		athenaControl{"O29 I44 Switch", 1},
	)
}

// churroGainControls are every input's analog gain, the unwired one too (it costs nothing).
func churroGainControls() []string {
	var names []string
	for _, adc := range churroADCs {
		for _, in := range churroInputs {
			names = append(names, fmt.Sprintf("%s Analog CH%d Mic Gain Volume", adc, in))
		}
	}
	return names
}

var churroKernel = athenaKernel{
	micDevice:   churroMicDevice,
	micChannels: churroMicChannels,
	micUse:      Mics,
	micFull:     1 << 31,
	refDevice:   -1,
	streamRef:   churroStreamRef,
	refControls: churroRefControls,
	// softRef stands in where the loopback's routes cannot be set.
	softRef:  true,
	controls: churroControls,
	micRates: []int{churroMicRate},
	refRate:  churroMicRate,
	// 80 ms rings, as the Dot 5's.
	micPeriods: 8,
	refPeriods: 8,
}

// boardKernel is the Pop's capture, which athenaRunning hands the paired capture.
var boardKernel = &churroKernel

func init() {
	// The mainline driver is all there is here, so the software mute holds the converters' channels.
	privacy.SetCodec(athenaCodecCut, athenaCodecRead)
}

// boardReferenceFollows reports whether a silent reference means a silent speaker here: only while the
// reference is the playback looped back into the microphones' own stream (pairedHardRef).
func boardReferenceFollows() bool { return pairedHardRef.Load() }

// adcs is empty: the older Dots' routes gain.go writes are not this board's.
var adcs []string

// setBoardGain sets every input's analog gain on the card the converters are on (athenaGainWrite holds
// each value to what its control allows).
func setBoardGain(m *alsa.Mixer, db int) bool {
	for _, name := range churroGainControls() {
		if !athenaGainWrite(m, name, db) {
			return true
		}
	}
	slog.Info("microphone gain", "db", db)
	return true
}

// MediaService is the init service that holds the capture on Fire OS: Amazon's mixer daemon.
const MediaService = "mixer"

// VendorBeamformer is off: the coefficient sets the daemon reads (lib/subband) are the Dot 2's.
const VendorBeamformer = false

// vendorBeamformerSkipped is false: this board was never offered it.
const vendorBeamformerSkipped = false

// resetsOnMute is false until the mute latch has been tried with the capture open.
func resetsOnMute() bool { return false }

// openDevice is the paired capture on the speaker's card.
func openDevice() (capture, error) { return openAthena() }
