//go:build dot && cannoli && brownie && !laser

package mic

import (
	"runtime"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/privacy"
)

// The Echo Dot 4th gen (brownie) capture path, the Echo Dot 5th gen's (device_cannoli.go) on brownie's
// MT8512: four microphones into a TI TLV320ADC5140 (i2c 2-004c, on the bus the HiFi DSP provides; the
// slot-B boot starts the DSP for it), or an AKM AK5704 (i2c 2-0010, cannoliAKMKernel) on some hardware
// revisions, which the AFE reads on eTDM1, four slots at 96 kHz, 32 bits, DSP-B (the device tree's
// etdm1-in-force-*). ETDM1 lands on I42..I45 and the interconnect takes them to O26..O29, the first
// four channels of UL9, mt-snd-card's capture device 9; DL2's playback goes to O30/O31 as the
// reference. Read on one unit (2026-12-04, slot-B Linux with the routes below set by hand): UL9 opened
// six wide at 96 kHz gives ch0..ch3 live (a quiet room near -96 dBFS at the converter's boot gain) and
// ch4/ch5 the playback. Fire OS hands eTDM1 to the DSP instead and reads the microphones through its
// own card (snd-voice-dsp-card); opening UL9 there while that runs overruns the DMA and panics the
// kernel, so this path is only for TECHO5's boot, where nothing else holds it.
// Which channel is which microphone on the top is not known yet. Other revisions have an Everest ES7210
// at i2c 2-0040 instead (brownieES7210Kernel, es7210_brownie.go), on the same eTDM1 slots.
const (
	Channels      = 6
	CaptureDevice = cannoliMicDevice

	Mics     = 4
	RefFirst = 4
	Refs     = 2

	maxMics = 4

	// CenterMic: no microphone in the middle, so ch2 stands in: with ch3 it hears the speaker least,
	// 5.5 dB under ch0 and ch1 (`echod tools echo`, cannoliStreamRef), which is the most room for a voice
	// over the music once the canceller has taken what it can.
	CenterMic = 2

	// CancelOnMix runs the canceller on the chosen mix, so Microphone mixing decides what the wake word
	// hears over music too: Center mic is ch2 alone, All microphones (the default here,
	// config.DefaultMixing) the average of the four.
	CancelOnMix = true

	cannoliMicDevice = 9
	// cannoliMicChannels: UL9 opened six wide, O26..O31: the converter's four slots, then the playback.
	cannoliMicChannels = 6
	cannoliMicRate     = 96000
)

// cannoliStreamRef are UL9's channels 4 and 5 (O30, O31), where cannoliRefControls put DL2's two
// channels (I40, I41): the stream the speaker plays, as the AFE hands it to eTDM2, recorded with the
// microphones on the same memory interface and clock, as on the Echo Dot 5th gen (device_cannoli.go). It
// is the digital stream before the amplifier (TAS5805M or MAX98396), so it does not grow with the
// amplifier's gain.
//
// Measured on one unit (2026-12-05, `echod tools echo`, one run of the sweep and one of white noise,
// alike): ch0 and ch1 hear the speaker 8 samples at 16 kHz (0.5 ms) after this reference, ch2 and ch3 9
// (0.56 ms), so the reference leads and the canceller never has to look back. ch0 and ch1 hear the
// speaker alike (-29.3 dBFS for the sweep at level 0.25), ch2 and ch3 5.5 dB under them. One delayed
// copy removes only 1 to 3 dB.
var cannoliStreamRef = []int{4, 5}

var cannoliRefControls = []athenaControl{
	{"O30 I40 Switch", 1},
	{"O31 I41 Switch", 1},
}

// boardReferenceFollows reports whether a silent reference means a silent speaker here
// (Source.ReferenceFollowsSpeaker): only while the reference is the playback looped back into the
// microphones' own stream (cannoliStreamRef, the digital stream ahead of the amplifier: pairedHardRef).
// Where those routes cannot be set the software reference stands in, and a silent one says nothing about
// the speaker.
func boardReferenceFollows() bool { return pairedHardRef.Load() }

// adcs is empty: the TLV320ADC3101 routes gain.go writes are the older Dots'. The TLV320ADC5140's gain is
// setBoardGain's.
var adcs []string

// cannoliControls wake the converter and route eTDM1's four slots (I42..I45) into UL9's first four
// channels (O26..O29), the one-to-one switches among the many the AFE offers there.
var cannoliControls = []athenaControl{
	{"ADC Reset A", 1},
	{"O26 I42 Switch", 1},
	{"O27 I43 Switch", 1},
	{"O28 I44 Switch", 1},
	{"O29 I45 Switch", 1},
}

var cannoliKernel = athenaKernel{
	micDevice:   cannoliMicDevice,
	micChannels: cannoliMicChannels,
	micUse:      Mics,
	micFull:     1 << 31,
	refDevice:   -1,
	streamRef:   cannoliStreamRef,
	refControls: cannoliRefControls,
	// softRef stands in where the loopback's routes cannot be set (an older kernel or card).
	softRef:  true,
	controls: cannoliControls,
	// The converter's analog gain on Amazon's TLV320ADC5140 driver, as athena's (athenaGainControl).
	gainControl: athenaGainControl,
	micRates:    []int{cannoliMicRate},
	refRate:     Rate,
	// 80 ms rings, as the Dot 3's: the AFE's ring sizes here are not known.
	micPeriods: 8,
	refPeriods: 8,
}

// AK5704 boards (i2c 2-0010, techo5-dot#121): four microphones on eTDM1, routed in ascending order
// O26..O29 from I42..I45 on MT8512's AFE (unlike Dot 5's reversed three-mic mapping).
var cannoliAKMControls = ak5704Controls(
	athenaControl{"O26 I42 Switch", 1},
	athenaControl{"O27 I43 Switch", 1},
	athenaControl{"O28 I44 Switch", 1},
	athenaControl{"O29 I45 Switch", 1},
)

// cannoliAKMKernel is cannoliKernel with the AK5704's controls; akmGain sets its gain.
var cannoliAKMKernel = ak5704Kernel(cannoliKernel, cannoliAKMControls)

// brownieArch is runtime.GOARCH ("arm" on Amazon's 32-bit 4.9 kernel, "arm64" on TECHO5's 64-bit
// mainline 6.18 kernel). A variable so tests can exercise both kernels on any host.
var brownieArch = runtime.GOARCH

func brownieMainline() bool {
	return brownieArch == "arm64"
}

// Mainline Linux 6.18 drives the TI TLV320ADC5140 with upstream tlv320adcx140.c (no sound-name-prefix):
// it wakes the converter at probe, enables CH1..4_ASI_EN Switch (which also back Home Assistant's
// software mute via athenaCodecCut), sets unity Digital CH1..4 Out Volume (201 = 0 dB), routes eTDM1
// (I42..I45) into UL9 (O26..O29), and uses Analog CH%d Mic Gain Volume for per-channel analog gain.
var brownieTIMainlineControls = []athenaControl{
	{"CH1_ASI_EN Switch", 1},
	{"CH2_ASI_EN Switch", 1},
	{"CH3_ASI_EN Switch", 1},
	{"CH4_ASI_EN Switch", 1},
	{"Digital CH1 Out Volume", 201},
	{"Digital CH2 Out Volume", 201},
	{"Digital CH3 Out Volume", 201},
	{"Digital CH4 Out Volume", 201},
	{"O26 I42 Switch", 1},
	{"O27 I43 Switch", 1},
	{"O28 I44 Switch", 1},
	{"O29 I45 Switch", 1},
}

var brownieTIMainlineKernel = func() athenaKernel {
	k := cannoliKernel
	k.controls = brownieTIMainlineControls
	k.gainControl = "Analog CH%d Mic Gain Volume"
	return k
}()

// brownieBoard is the capture for the converter and kernel fitted. AK5704 revisions (i2c 2-0010) take
// precedence over the TI converter on either kernel.
func brownieBoard() *athenaKernel {
	if cannoliAKM() {
		return &cannoliAKMKernel
	}
	if brownieMainline() {
		return &brownieTIMainlineKernel
	}
	if brownieES7210() {
		return &brownieES7210Kernel
	}
	return &cannoliKernel
}

// boardKernel is the Dot 4's capture, which athenaRunning hands the paired capture.
var boardKernel *athenaKernel

func brownieSetup() *athenaKernel {
	boardKernel = brownieBoard()
	if boardKernel == &brownieTIMainlineKernel {
		privacy.SetCodec(athenaCodecCut, athenaCodecRead)
	} else {
		privacy.SetCodec(nil, nil)
	}
	return boardKernel
}

func init() {
	brownieSetup()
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
