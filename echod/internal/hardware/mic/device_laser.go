//go:build dot && cannoli && brownie && laser

package mic

import (
	"fmt"
	"log/slog"

	"github.com/HuskerMinion/techo5/echod/internal/lib/alsa"
)

// The Echo 4th gen (laser) capture path, the Echo Dot 4th gen's (device_brownie.go) with six microphones
// on two TI TLV320ADC5140s, converter A at i2c 2-004c and B at 2-004e, on the bus the HiFi DSP provides.
// Both send on eTDM1, eight 32-bit slots at 96 kHz; eTDM1 lands on I42..I47 and the interconnect takes
// them to O26..O31, the first six channels of UL9 (mt-snd-card's capture device 9), opened eight wide,
// S32_LE; DLM's left tweeter and woofer slots go to O32 and its right tweeter's to O33 as the reference.
//
// The converters' slots are Fire OS's (its mixer_paths.xml): A's channels 1 to 3 on slots 0, 1 and 2, B's
// on 3, 32 and 33, and each converter's channel 4 (slots 34 and 35) unused at gain 0. Left at the driver's
// defaults, both converters sit on slots 0 to 3. Read on one unit (2026-12-20, TWRP, the DSP started by
// hand): UL9's channels 0 to 2 are A's channels 1 to 3 and 3 to 5 are B's, each silenced on its own by
// its digital volume, and a tone on DL2's left channel, the playback then, read on channel 6 alone. Fire
// OS routes UL9 from the GASRCs (I32..I39) instead, which only its DSP's own back end feeds: read without
// it, they are digital zero.
//
// Which channel is which microphone on the top has not been measured.
const (
	Channels      = 8
	CaptureDevice = laserMicDevice

	Mics     = 6
	RefFirst = 6
	Refs     = 2

	maxMics = 6

	// CenterMic: no microphone in the middle is known, and no echo coupling has been measured on this
	// board (`echod tools echo`), so ch0 stands in until it is.
	CenterMic = 0

	// CancelOnMix runs the canceller on the chosen mix, so Microphone mixing decides what the wake word
	// hears over music too.
	CancelOnMix = true

	laserMicDevice = 9
	// laserMicChannels: UL9 opened eight wide, O26..O33: the six microphones, then the playback.
	laserMicChannels = 8
	laserMicRate     = 96000
)

// laserStreamRef are UL9's channels 6 and 7 (O32, O33), where laserRefControls put what the speaker
// plays (speaker/paths_laser.go), recorded with the microphones on the same memory interface and clock:
// channel 6 the left tweeter's DLM slot (I22) with the woofer's (I24) added, channel 7 the right
// tweeter's (I23). Fire OS gives each slot its own channel instead (8349, its live mixer read 2026-12-20
// and its mixer_paths.xml: O32 I22, O33 I23, O34 I24, O35 I25), for its canceller of one reference per
// driver (asp.cfg's ASR input, nine channels: six microphones and three). The canceller here takes one
// reference, channel 6 (cancel.go, referenceInto), so the woofer goes into that one: with the tweeter
// alone it had nothing below the 1600 Hz crossover, where the microphones hear the woofer loudest
// (measured 2026-12-20 with `tools echo --level 0.05`: the sweep's 300 Hz end -120 dBFS on the reference
// against -46 on mic 0, the canceller's best 7.3 dB; with O32 I24 on, the reference within 3 dB of the
// microphone from 300 Hz up and the best 17.2 dB). O32 has no route from I23, so the right tweeter stays
// out of it, as the right channel does on the other boards. The interconnect's sum saturates at full
// scale rather than wrapping (measured with the speaker routes off: two 0.6 slots clipped at 0 dBFS),
// and the two slots can pass it together: at the top step, full-scale pink noise through the unit's
// tuning sums to +1.3 dBFS, 0.13% of samples clipped, the error 46 dB under the reference, well below
// anything the canceller reaches. DL2 (I40, I41), the Echo Dot 4th gen's reference, is silent here: the
// speaker plays through DLM.
var laserStreamRef = []int{6, 7}

var laserRefControls = []athenaControl{
	{"O32 I22 Switch", 1},
	{"O32 I24 Switch", 1},
	{"O33 I23 Switch", 1},
	{"O32 I40 Switch", 0},
	{"O33 I41 Switch", 0},
}

// laserADCs are the converters' control suffixes (Amazon's driver names them "... A" and "... B"),
// laserInputs the inputs wired to microphones, and laserSlots each input's TDM slot, by converter.
var (
	laserADCs   = []string{"A", "B"}
	laserInputs = []int{1, 2, 3}
	laserSlots  = map[string][4]uint32{"A": {0, 1, 2, 34}, "B": {3, 32, 33, 35}}
)

// laserControls wake both converters, put their channels on Fire OS's slots, and route eTDM1's six slots
// (I42..I47) into UL9's first six channels (O26..O31), one to one.
var laserControls = laserBuildControls()

func laserBuildControls() []athenaControl {
	var c []athenaControl
	for _, adc := range laserADCs {
		c = append(c, athenaControl{"ADC Reset " + adc, 1})
		for ch, slot := range laserSlots[adc] {
			c = append(c, athenaControl{fmt.Sprintf("Ch%d Slot Offset %s", ch+1, adc), slot})
		}
	}
	for i := range Mics {
		c = append(c, athenaControl{fmt.Sprintf("O%d I%d Switch", 26+i, 42+i), 1})
	}
	return c
}

// laserGainControls are the six wired inputs' analog gain, on both converters.
func laserGainControls() []string {
	var names []string
	for _, adc := range laserADCs {
		for _, in := range laserInputs {
			names = append(names, fmt.Sprintf("Ch%d Gain %s", in, adc))
		}
	}
	return names
}

var laserKernel = athenaKernel{
	micDevice:   laserMicDevice,
	micChannels: laserMicChannels,
	micUse:      Mics,
	micFull:     1 << 31,
	refDevice:   -1,
	streamRef:   laserStreamRef,
	refControls: laserRefControls,
	// softRef stands in where the loopback's routes cannot be set.
	softRef:  true,
	controls: laserControls,
	micRates: []int{laserMicRate},
	refRate:  Rate,
	// 80 ms rings, as the Echo Dot 4th gen's.
	micPeriods: 8,
	refPeriods: 8,
}

// boardKernel is the Echo 4th gen's capture, which athenaRunning hands the paired capture.
var boardKernel = &laserKernel

// boardReferenceFollows reports whether a silent reference means a silent speaker here: only while the
// reference is the playback looped back into the microphones' own stream (pairedHardRef).
func boardReferenceFollows() bool { return pairedHardRef.Load() }

// adcs is empty: the older Dots' routes gain.go writes are not this board's.
var adcs []string

// setBoardGain sets the six wired inputs' analog gain on both converters (athenaGainWrite holds each value
// to what its control allows).
func setBoardGain(m *alsa.Mixer, db int) bool {
	for _, name := range laserGainControls() {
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
