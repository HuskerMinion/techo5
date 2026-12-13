//go:build dot && cannoli && !brownie

package mic

import (
	"fmt"
	"log/slog"
	"math"
	"path/filepath"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/privacy"
	"github.com/HuskerMinion/techo5/echod/internal/lib/alsa"
)

// The Echo Dot 5th gen (cannoli) capture path: the converter's own stream on the speaker's card, without
// the HiFi5 DSP. The microphones go into a TI TLV320ADC5140 (i2c 4-004c), or an AKM AK5704 on some
// boards (cannoliAKMKernel), which the MT8519's AFE reads on
// eTDM1 (four slots at 96 kHz, 32 bits: the DVT device tree's etdm1-in-fix-*). ETDM1 Capture lands on the
// AFE's inputs I42..I45 (mt8519-afe-pcm.c in the 6.5.5.5 GPL tree), and the interconnect takes them to
// O26..O29, the first four channels of the UL9 memory interface: mt-snd-card's capture device 9,
// "UL9 Capture" (listed on the unit, 2026-11-21). Fire OS hands eTDM1 to the DSP instead (Amazon's
// voice_dsp_card and its closed dsp_lifecycle make a card of their own, sndvoicedspcard), which a slot-B
// boot does not load; the DSP shares UL9 there.
//
// So the capture is athena's paired one (athena.go) on card 0, device 9: the microphones decimated to
// 16 kHz by athena's filters, with the playback in the same stream (cannoliRefControls). The
// converter is the 2nd gen Echo Show 8's, on the same Amazon driver, and is woken the same way: its
// "ADC Reset A" handler takes it out of sleep (athena.go, athenaControls), which nothing else does.
//
// The converter has four inputs and the board three microphones. On one unit (2026-11-21,
// `echod tools mic`, at the default 20 dB): ch0..ch2 are live, a quiet room at -57 to -60 dBFS rms and
// speech at -46 to -51; ch3 stays at -80 whatever is said, the unwired input, so the frame takes the
// first three. The samples are left-aligned in the 32 bits (micFull 1<<31): read against 2^23, as
// athena's on the same converter are, that room would sit 48 dB louder than full scale allows.
//
// Which channel is which microphone on the top, measured on one unit (2026-12-13, a phone tone held a
// few mm at each top port in turn, echod held and `echod tools mic` recording, ~18 to 40 dB over the
// other two): ch0 is the front-right port (between Volume-Up and Mute), ch1 the front-left (between Mute
// and Volume-Down), ch2 the rear-left (between Volume-Down and Action). The fourth corner, rear-right
// (between Action and Volume-Up), is the unpopulated slot MK3 — bare on the board and silent to a tone
// at it, so the three are an L with ch1 in the corner, as geometry_cannoli.go's fit found independently.
const (
	Channels      = 5
	CaptureDevice = cannoliMicDevice

	Mics     = 3
	RefFirst = 3
	Refs     = 2

	maxMics = 3

	// CenterMic: no microphone in the middle, so ch2 stands in: of the three it hears the speaker least,
	// 6 dB under ch0 and ch1 (`echod tools echo`, cannoliStreamRef), which is the most room for a voice
	// over the music once the canceller has taken what it can. ch0, as on the Dot 3, was the loudest.
	CenterMic = 2

	// CancelOnMix runs the canceller on the chosen mix, so Microphone mixing decides what the wake word
	// hears over music too: Center mic is ch2 alone, All microphones the average of the three, and the
	// superdirective beam (the default, config.DefaultMixing) its speaker-nulled beam, held while it
	// plays (steered_mix.go).
	CancelOnMix = true

	cannoliMicDevice = 9
	// cannoliMicChannels: UL9 opened six wide, O26..O31: the converter's four slots, then the playback.
	cannoliMicChannels = 6
	cannoliMicRate     = 96000
)

// cannoliStreamRef are UL9's channels 4 and 5 (O30, O31), where cannoliRefControls put DL2's two
// channels (I40, I41): the stream the speaker plays, as the AFE hands it to eTDM2, recorded with the
// microphones on the same memory interface and clock. UL9 takes O26..O41 (mt8519-afe-pcm.c: "UL9" from
// O26 to O41; "O30 I40 Switch" on AFE_CONN30_1 bit 8, "O31 I41 Switch" on AFE_CONN31_1 bit 9). It is
// the digital stream before the MAX98396, so it does not grow with the amplifier's gain, and it holds
// none of the speaker's distortion.
//
// Measured on one unit (2026-11-22, `echod tools echo`, five runs of the sweep and of white
// noise, all alike): the microphones hear the speaker 8 samples at 16 kHz (0.5 ms) after this
// reference, ch2 9 (0.56 ms), so the reference leads and the canceller never has to look back. The
// polarity is the same: the strongest positive correlation is at that lag for white noise too, which
// an inverted reference would not give. ch0 and ch1 hear the speaker alike (-34.9 dBFS at level 0.25),
// ch2 6 dB under them. One delayed copy removes only 1 to 3 dB (the driver and the enclosure filter
// what reaches the microphones); the 1024-tap canceller took 31 dB off the sweep and 15 off the noise.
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

// AK5704 boards: same microphones, another converter (i2c 4-0010 on stock 5.4, 3-0010 on mainline 6.12).
// cannoli_hwfixup brings up the one that answers and links the card to it. Its slots 3, 2, 1 carry the
// TI's channels 1, 2, 3, so ch0..ch2 are the same microphones on both boards; slot 0 is unwired.
var cannoliAKMGlob = "/sys/bus/i2c/drivers/ak5704/*-0010"

var cannoliAKMControls = []athenaControl{
	{"AK5704 Pull-down Disable bits PSW0N", 1},
	{"AK5704 Pull-down Disable bits PSW1N", 1},
	{"AK5704 Pull-down Disable bits PSW2N", 1},
	{"AK5704 Clock Mode Select", 2}, // MKCI PLL Mode
	{"AK5704 SDTO Data Length", 2},  // 32-bit Linear
	{"AK5704 TDM Mode Select", 1},   // TDM128
	{"AK5704 ADC1A Enable", 1},
	{"AK5704 ADC1B Enable", 1},
	{"AK5704 ADC2A Enable", 1},
	{"AK5704 ADC2B Enable", 1},
	{"AK5704 SDTO1 MUX", 0}, // ADC1
	{"AK5704 SDTO2 MUX", 0}, // ADC2
	{"O26 I45 Switch", 1},
	{"O27 I44 Switch", 1},
	{"O28 I43 Switch", 1},
	{"O29 I42 Switch", 1},
}

// cannoliAKMKernel is cannoliKernel with the AK5704's controls; akmGain sets its gain.
var cannoliAKMKernel = func() athenaKernel {
	k := cannoliKernel
	k.controls = cannoliAKMControls
	k.gainControl = ""
	return k
}()

// Mainline Linux's tlv320adcx140 driver wakes the converter at codec probe and uses
// CH1..4_ASI_EN Switch, Digital CH1..4 Out Volume (201 = 0 dB), and Analog CH%d Mic Gain Volume.
var cannoliTIMainlineGlob = "/sys/bus/i2c/drivers/tlv320adcx140-codec/*-004c"

var cannoliTIMainlineControls = []athenaControl{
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

var cannoliTIMainlineKernel = func() athenaKernel {
	k := cannoliKernel
	k.controls = cannoliTIMainlineControls
	k.gainControl = "Analog CH%d Mic Gain Volume"
	return k
}()

// cannoliTIMainline is whether mainline Linux's tlv320adcx140 driver is bound.
func cannoliTIMainline() bool {
	matches, _ := filepath.Glob(cannoliTIMainlineGlob)
	return len(matches) > 0
}

// cannoliAKM is whether the AK5704's driver is bound on any I2C bus.
func cannoliAKM() bool {
	matches, _ := filepath.Glob(cannoliAKMGlob)
	return len(matches) > 0
}

// cannoliBoard is the capture for the converter fitted.
func cannoliBoard() *athenaKernel {
	if cannoliAKM() {
		return &cannoliAKMKernel
	}
	if cannoliTIMainline() {
		return &cannoliTIMainlineKernel
	}
	return &cannoliKernel
}

// boardKernel is the Dot 5's capture, which athenaRunning hands the paired capture.
var boardKernel = cannoliBoard()

func init() {
	if boardKernel == &cannoliTIMainlineKernel {
		privacy.SetCodec(athenaCodecCut, athenaCodecRead)
	}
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

// setBoardGain sets the converter's gain per microphone (athenaGain on the TLV320ADC5140, akmGain on the
// AK5704), on the card the converter is linked to, the speaker's (captureDevice gives Card).
func setBoardGain(m *alsa.Mixer, db int) bool {
	if athenaRunning() == &cannoliAKMKernel {
		akmGain(m, db)
		return true
	}
	athenaGain(m, db)
	return true
}

// akmSteps splits db into the AK5704's amplifier (3 dB steps, 0..15) and digital volume (0.375 dB
// steps, 145 = 0 dB). At the same setting it reads the speech band within 1 dB of an Echo 2nd gen
// beside it.
func akmSteps(db int) (amp, digital uint32) {
	total := float64(db)
	a := min(max(math.Floor(total/3), 0), 15)
	d := min(max(145+math.Round((total-3*a)/0.375), 0), 255)
	return uint32(a), uint32(d)
}

// akmGain sets the AK5704's four inputs to db (akmSteps), each value held to what its control allows.
func akmGain(m *alsa.Mixer, db int) {
	amp, digital := akmSteps(db)
	for _, in := range []string{"1A", "1B", "2A", "2B"} {
		for _, w := range []struct {
			name string
			v    uint32
		}{{"AK5704 MIC Amp Gain " + in, amp}, {"AK5704 Input Digital Volume " + in, digital}} {
			c, err := m.Lookup(w.name)
			if err != nil {
				slog.Warn("athena: mixer control not on this unit", "control", w.name)
				continue
			}
			if err := m.Set(c, akmClamp(c, w.v)); err != nil {
				slog.Error("setting the microphone gain failed", "control", w.name, "err", err)
				return
			}
		}
	}
	slog.Info("microphone gain", "db", db, "converter", "ak5704", "amp_db", fmt.Sprint(3*amp), "digital", digital)
}

// akmClamp holds v to c's range, as athenaGain does.
func akmClamp(c alsa.Control, v uint32) uint32 {
	if c.Max > c.Min {
		return uint32(min(max(int64(v), c.Min), c.Max))
	}
	return v
}
