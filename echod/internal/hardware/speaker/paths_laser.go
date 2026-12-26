//go:build dot && cannoli && brownie && laser

package speaker

import (
	"math"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/asp"
)

// Output is one of the device's audio outputs: the speaker or the 3.5 mm jack. There is no Both here
// (HasBoth), so OutputBoth only names the speaker's path.
type Output string

const (
	OutputSpeaker   Output = "speaker"
	OutputHeadphone Output = "headphone"
	OutputBoth      Output = "both"
)

// The Echo 4th gen (laser) is brownie's MT8512 with three drivers on two TI TAS5805M amplifiers (i2c
// 0-002c and 0-002d). It plays as Fire OS does: DLM (mt-snd-card's device 0, DAPM inputs I22..I25)
// through the interconnect into O04..O07, the eTDM2 output, I2S at a fixed 96 kHz, four slots (the
// device tree's etdm2-out-force-channels 4), the amplifiers taking their pairs of slots (speaker-config 2
// and 5). Measured on the unit (2026-12-20, slot-B Linux, a tone through each slot at 96 kHz and the
// microphones): slots 1 and 2 the tweeters, on opposite sides, slot 3 the woofer, slot 4 nothing. That is
// AFE.cfg's ChannelMapper (L, R, woofer, unused). Fire OS's routes (8349, its live mixer) are O04..O07
// from I22..I25 on and O04/O05 from I40/I41 (DL2, the Echo Dot 4th gen's path) off. DL2 alone reaches
// only O04/O05, the tweeters, and leaves the woofer silent.

// laserDLMRoute routes DLM (I22..I25) into eTDM2 (O04..O07), and takes DL2 off it and DLM out of the jack's
// codec; applied on every open of the speaker's stream.
var laserDLMRoute = []kctl{
	{name: "O20 I22 Switch", level: 0, ifPresent: true},
	{name: "O21 I23 Switch", level: 0, ifPresent: true},
	{name: "O04 I22 Switch", level: 1},
	{name: "O05 I23 Switch", level: 1},
	{name: "O06 I24 Switch", level: 1},
	{name: "O07 I25 Switch", level: 1},
	{name: "O04 I40 Switch", level: 0},
	{name: "O05 I41 Switch", level: 0},
}

// laserJackRoute routes DLM's first two channels into O20/O21 instead, the AFE's INT ADDA output: the
// MT8512's own codec, whose line out is the jack. Fire OS plays the jack out of DL3 into the same two
// outputs (mixer_paths.xml, "normal-playback headphone"). The speaker's routes are off, since its back end
// is held at 96 kHz and the codec takes 48 at most, as on the Echo Dot 4th gen (paths_brownie_49.go).
var laserJackRoute = []kctl{
	{name: "O04 I22 Switch", level: 0},
	{name: "O05 I23 Switch", level: 0},
	{name: "O06 I24 Switch", level: 0},
	{name: "O07 I25 Switch", level: 0},
	{name: "O20 I22 Switch", level: 1},
	{name: "O21 I23 Switch", level: 1},
}

// initSequence is written once the stream is open, so it leaves DLM's routes to the format (formatFor):
// the speaker's written here would take the jack's down on a start with a plug in.
var initSequence = []kctl{
	{name: "O04 I40 Switch", level: 0},
	{name: "O05 I41 Switch", level: 0},
}

// laserJack is Fire OS's "normal-playback headphone": the line-out amplifier on, the jack turned from an
// input into an output, and the mute let go last. The extra gain (LineOut_Gain_Enable) stays off, as Fire
// OS leaves it. It starts with the mute and with the input's power off, which a daemon that stopped short can
// leave the wrong way (linein.go).
var laserJack = []kctl{
	{name: "Line_InOut_Mute", level: 1},
	{name: "LineIn_Power_Enable", level: 0},
	{name: "LineOut_Gain_Enable", level: 0},
	{name: "LineOut_Enable", level: 1},
	{name: "LineOut_Direction_Select", level: 1},
	{name: "Line_InOut_Mute", level: 0},
}

// pathSequence is each output's path. The speaker's only takes the jack's down: the amplifiers keep the
// driver's 0 dB default (110), Fire OS's level.
var pathSequence = map[Output][]kctl{
	OutputSpeaker:   headphoneOff,
	OutputHeadphone: laserJack,
	OutputBoth:      headphoneOff,
}

// headphoneOff mutes the jack before its amplifier goes off, so that it does not pop, and takes the input's
// power off too: the speaker's start writes this, after a daemon that left the input up.
var headphoneOff = []kctl{
	{name: "Line_InOut_Mute", level: 1, ifPresent: true},
	{name: "LineOut_Enable", level: 0, ifPresent: true},
	{name: "LineIn_Power_Enable", level: 0, ifPresent: true},
}

// gainOnPath is off: no Speaker gain is offered (mayHaveTAS5805M).
const gainOnPath = false

// withSpeakerGain is seq unchanged: the gain is not on the path.
func withSpeakerGain(seq []kctl, _ Output, _ int) []kctl { return seq }

// speakerGainControls is nothing.
func speakerGainControls(int) []kctl { return nil }

// jackPoll is how often the jack's switch is sampled.
const jackPoll = 500 * time.Millisecond

// DetectOutput picks the output to use. A switch that cannot be read means no jack detection, so assume
// the speaker.
func DetectOutput() Output {
	if inserted, err := jackSwitch49(); err != nil || !inserted {
		return OutputSpeaker
	}
	return OutputHeadphone
}

// VolumeSteps is the number of volume steps; the range is config's.
const VolumeSteps = config.VolumeSteps

// volumeCurves is Fire OS's own speaker music curve for this board (8349 system.img): VolumeCurves.xml's
// <speaker><music> (builtinMusicRows) through default_volume_tables.xml's
// DEFAULT_DEVICE_CATEGORY_SPEAKER_VOLUME_CURVE, linear in dB between its points 1:-58, 20:-40, 60:-17
// and 100:0, as the Echo Dot 4th gen's (paths_brownie.go), whose row it differs from in places.
var volumeCurves = map[Output][VolumeSteps + 1]float64{
	OutputSpeaker:   laserCurve,
	OutputHeadphone: laserJackCurve,
	OutputBoth:      laserCurve,
}

var laserCurve = [VolumeSteps + 1]float64{
	-90, -56.11, -54.21, -52.32, -48.53, -44.74, -39.42, -36.55, -33.1, -30.23,
	-27.35, -24.48, -21.6, -20.45, -18.73, -17.57, -15.72, -14.03, -12.32, -11.47,
	-10.2, -9.35, -8.5, -7.22, -6.38, -5.53, -4.25, -3.4, -2.12, -0.85, 0,
}

// laserJackCurve is Fire OS's for the jack: VolumeCurves.xml's <lineout><music>, the same row as the
// speaker's (builtinMusicRows), through default_volume_tables.xml's
// DEFAULT_DEVICE_CATEGORY_HEADSET_VOLUME_CURVE, linear in dB between its points 1:-49.5, 33:-33.5, 66:-17
// and 100:0.
var laserJackCurve = [VolumeSteps + 1]float64{
	-90, -48.5, -47.5, -46.5, -44.5, -42.5, -39.5, -37, -34, -31.5,
	-29, -26.5, -24, -23, -21.5, -20.5, -18.5, -16.5, -14.5, -13.5,
	-12, -11, -10, -8.5, -7.5, -6.5, -5, -4, -2.5, -1,
	0,
}

// mute is the attenuation the curves use for step 0.
const mute = -90

// gainForStep converts a volume step to a linear gain using the output's curve.
func gainForStep(out Output, step int) float32 {
	curve, ok := volumeCurves[out]
	if !ok {
		curve = volumeCurves[OutputSpeaker]
	}
	step = max(0, min(step, VolumeSteps))
	db := curve[step]
	if db <= mute {
		return 0
	}
	return float32(math.Pow(10, db/20))
}

// The playback ring: six periods of 1024 frames, as the Echo Dot 4th gen's.
const (
	period  = 1024
	periods = 6
)

// DRAMHold is unused here.
const DRAMHold = ""

// startFull is off.
const startFull = false

// softRef is on as a fallback: the capture reads the drivers' slots looped back on UL9
// (mic/device_laser.go), as Fire OS does, and turns the software reference off.
const softRef = true

// speakerFormat is eTDM2's own rate and four slots: the FE gets 16-bit samples, each driver in its slot
// (driverSlots), and the back end widens them to its 32-bit slots.
var speakerFormat = cardFormat{rate: 2 * Rate, bits: Bits, channels: len(laserSlots), open: laserDLMRoute}

// jackFormat is the jack's: plain stereo at 48 kHz, the most the SoC's codec takes. The player opens the
// stream again when the output moves between the two.
var jackFormat = cardFormat{rate: Rate, bits: Bits, open: laserJackRoute}

func formatFor(out Output) cardFormat {
	if out == OutputHeadphone {
		return jackFormat
	}
	return speakerFormat
}

// laserSlots is which driver each of DLM's four slots plays: the left tweeter, the right, the woofer,
// and nothing.
var laserSlots = []int{0, 1, 2, -1}

// boardSplit is the Echo 4th gen's three drivers in their slots, and its crossover for playing untuned.
func boardSplit() ([]int, *asp.Split) { return laserSlots, asp.NewLaserCrossover(period) }

// MediaService is the init service that owns the playback device on Fire OS: Amazon's mixer daemon.
const MediaService = "mixer"

// AmpSwitch is empty: the amplifiers are powered with the stream by their driver.
const AmpSwitch = ""

// MuteSwitch is empty: no separate amplifier mute.
const MuteSwitch = ""

// laserWooferAmp is the woofer's TAS5805M, at 0-002d; the tweeters' is at the Dot 4's address, 0-002c.
const laserWooferAmp = 0x2d

// idleGate is the Echo Dot 4th gen's TAS5805M Deep Sleep (amp_brownie.go) for both of this board's
// amplifiers: the tweeters' and the woofer's sleep and wake together.
var idleGate = &ampGate{state: tas5805m{second: laserWooferAmp}}

// mayHaveTAS5805M is false: the amplifiers stay at Fire OS's 0 dB, which the tuning's limiters were set
// for, so no Speaker gain is offered (GainAvailable, gain.go).
const mayHaveTAS5805M = false

// OutputBoost is make-up gain on the output.
const OutputBoost = 1.0

// DriverTuning is on: Fire OS's own chain for this board (lib/asp drivers.go, asp.Laser), from the files
// in the unit's /vendor/etc/audio-algorithms, which the boot script adopts from system_a into the store.
// Without them, or with the tuning switched off, the speaker plays through the crossover alone
// (boardSplit), so the tweeters never get the whole band.
const DriverTuning = true

// tuningSet is asp.Laser, by name.
var tuningSet = &asp.Laser

// firstCurves puts the volume in front of the tuning, where Fire OS has it.
var firstCurves = map[string][VolumeSteps + 1]float64{"laser": laserCurve}

// builtinMusicRows is the speaker music row of this board's VolumeCurves.xml (8349 system.img). The unit's
// own file is not read on this board (vendorVolumeSets), so every unit plays by this row.
var builtinMusicRows = map[string][VolumeSteps + 1]int{
	"laser": {0, 3, 5, 7, 11, 15, 21, 26, 32, 37, 42, 47, 52, 54, 57, 59, 63, 67, 71, 73, 76, 78, 80, 83,
		85, 87, 90, 92, 95, 98, 100},
}

// HasJack is true: the 3.5 mm output is the SoC codec's line out.
const HasJack = true

// HasBoth is false: the speaker's back end runs at 96 kHz alone, and the jack's codec takes 48 at most.
const HasBoth = false

// PlaybackDevice is DLM on mt-snd-card (laserDLMRoute).
const (
	PlaybackDevice = 0
	hwTrimDB       = 0.0
)

// ownVolumeTable is false: only the 2nd gen Shows read their AFE.cfg's table (paths_cronos.go).
func ownVolumeTable() bool { return false }
