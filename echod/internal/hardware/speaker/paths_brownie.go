//go:build dot && cannoli && brownie

package speaker

import (
	"math"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/asp"
)

// Output is one of the device's audio outputs. The Echo Dot 5th gen has the speaker alone (no jack this
// generation), so OutputHeadphone and OutputBoth only name the same path for the code that asks.
type Output string

const (
	OutputSpeaker   Output = "speaker"
	OutputHeadphone Output = "headphone"
	OutputBoth      Output = "both"
)

type kctl struct {
	name  string
	value string
	level int32
	blob  []byte
	// ifPresent writes the control only on a unit that has it.
	ifPresent bool
}

// The Echo Dot 4th gen (brownie) plays the way the Echo Dot 5th gen does (paths_cannoli.go), on brownie's
// MT8512: DL2 Playback (mt-snd-card's device 1, DAPM inputs I40/I41) through the interconnect into
// O04/O05, the eTDM2 output, I2S at a fixed 96 kHz, two channels, 32 bits (the device tree's
// etdm2-out-force-*), to a TI TAS5805M at i2c 0-002c. Read on one unit (2026-12-04, slot-B Linux): with
// "O04 I40 Switch" and "O05 I41 Switch" on (off from boot) a tone through DL2 at 96 kHz plays from the
// speaker, at the amplifier's "Master TAS5805m Playback Volume A" of 110 (0 dB, where the driver leaves
// it, and gain.go's scale). The amplifier is the 2nd gen Echo Show's part on the same Amazon driver, so
// its level is gain.go's (mayHaveTAS5805M), not the path's.
var initSequence = []kctl{
	{name: "O04 I40 Switch", level: 1},
	{name: "O05 I41 Switch", level: 1},
	{name: "O04 I20 Switch", level: 0, ifPresent: true},
	{name: "O05 I21 Switch", level: 0, ifPresent: true},
}

// cannoliSpeaker is the one path: nothing to set on it, the amplifier's level being gain.go's.
var cannoliSpeaker = []kctl{}

var pathSequence = map[Output][]kctl{
	OutputSpeaker:   cannoliSpeaker,
	OutputHeadphone: cannoliSpeaker,
	OutputBoth:      cannoliSpeaker,
}

// headphoneOff is nothing: there is no jack to leave.
var headphoneOff = []kctl{}

// gainOnPath is off: the Speaker gain setting goes to the TAS5805M's own control (gain.go).
const gainOnPath = false

// withSpeakerGain is seq unchanged: the gain is not on the path.
func withSpeakerGain(seq []kctl, _ Output, _ int) []kctl { return seq }

// speakerGainControls is nothing: gain.go writes the amplifier's level.
func speakerGainControls(int) []kctl { return nil }

// jackPoll is how often the jack would be sampled; there is none (DetectOutput).
const jackPoll = time.Second

// DetectOutput is always the speaker: there is no jack.
func DetectOutput() Output { return OutputSpeaker }

// VolumeSteps is the number of volume steps; the range is config's.
const VolumeSteps = config.VolumeSteps

// volumeCurves is, for now, the Echo Dot 5th gen's: Fire OS's own speaker music curve on that unit (8349 system.img): VolumeCurves.xml's
// <speaker><music> gives each of the 31 steps an index from 0 to 100 (0,5,8,15,20,26,32,40,45,51,56,60,
// 65,68,70,73,78,82,87,89,90..100), and audio_policy's DEFAULT_DEVICE_CATEGORY_SPEAKER_VOLUME_CURVE
// turns an index into dB between its points 1:-58, 20:-40, 60:-17 and 100:0, linearly. AFE.cfg has no
// music_volTab here (lib/asp), and VolumeGainTuning's per-speaker-vendor offsets (at most about +-5 dB a
// step) are left out. Listened to on one unit against the Dot 3's (2026-11-21): this one is
// better.
var volumeCurves = map[Output][VolumeSteps + 1]float64{
	OutputSpeaker:   cannoliCurve,
	OutputHeadphone: cannoliCurve,
	OutputBoth:      cannoliCurve,
}

var cannoliCurve = [VolumeSteps + 1]float64{
	-90, -54.21, -51.37, -44.74, -40, -36.55, -33.1, -28.5, -25.63, -22.18,
	-19.3, -17, -14.88, -13.6, -12.75, -11.48, -9.35, -7.65, -5.53, -4.68,
	-4.25, -3.83, -3.4, -2.98, -2.55, -2.13, -1.7, -1.28, -0.85, -0.43, 0,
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

// The playback ring: six periods of 1024 frames at 96 kHz, 64 ms, inside HardwareTail. The MT8519's
// DL2 buffer size has not been read; the Dot 3's 48 KB rule (paths_donut.go) does not apply to this
// AFE, but the same size keeps clear of it anyway.
const (
	period  = 1024
	periods = 6
)

// DRAMHold is unused here.
const DRAMHold = ""

// startFull is off: no restart storm has been seen on this board.
const startFull = false

// softRef is on as a fallback: the capture reads the playback looped back on UL9 (mic/device_cannoli.go)
// and turns the software reference off (echoref.Use), so this player only feeds it where that loopback's
// routes could not be set.
const softRef = true

// speakerFormat is eTDM2's own rate, 96 kHz, so the AFE has nothing to convert on the way out; the FE
// gets 16-bit samples and the back end widens them to its 32-bit slots.
var speakerFormat = cardFormat{rate: 2 * Rate, bits: Bits, open: initSequence[0:2]}

// formatFor is the one format, whatever the output is called.
func formatFor(Output) cardFormat { return speakerFormat }

// MediaService is the init service that owns the playback device on Fire OS: Amazon's mixer daemon.
const MediaService = "mixer"

// AmpSwitch is empty: either amplifier is powered with the stream by its driver.
const AmpSwitch = ""

// MuteSwitch is empty: no separate amplifier mute.
const MuteSwitch = ""

// idleGate is none: nothing on this card to put to sleep (idle.go).
var idleGate *ampGate

// mayHaveTAS5805M is true: the amplifier is a TAS5805M (GainAvailable, gain.go).
const mayHaveTAS5805M = true

// OutputBoost is make-up gain on the output.
const OutputBoost = 1.0

// DriverTuning is off for now: the Echo Dot 5th gen's chain (asp.Cannoli) was read from its own Fire OS's
// /vendor/etc/audio-algorithms; brownie's has the same kind of files (AFE.cfg, Singleton_DEQ.cfg, the
// MBCL limiters) but they are not read or listened to yet, so the speaker plays flat.
const DriverTuning = false

// tuningSet is none: the speaker plays untuned (DriverTuning).
var tuningSet *asp.Set

// firstCurves is empty: no tuning to put the volume in front of.
var firstCurves = map[string][VolumeSteps + 1]float64{}

// HasJack is false for now. The Echo Dot 4th gen has a 3.5 mm audio output, but how it is routed on this
// card (and whether the kernel reports it) has not been read yet, so the speaker is the only output.
const HasJack = false

// HasBoth is false: one output.
const HasBoth = false

// PlaybackDevice is DL2 Playback on mt-snd-card (see initSequence).
const (
	PlaybackDevice = 1
	hwTrimDB       = 0.0
)

// ownVolumeTable is false: only the 2nd gen Shows read their AFE.cfg's table (paths_cronos.go).
func ownVolumeTable() bool { return false }
