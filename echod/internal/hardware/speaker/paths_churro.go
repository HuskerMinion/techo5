//go:build dot && cannoli && churro

package speaker

import (
	"math"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/asp"
)

// Output is one of the device's audio outputs. The Echo Pop has the speaker alone (no jack), so
// OutputHeadphone and OutputBoth only name the same path for the code that asks.
type Output string

const (
	OutputSpeaker   Output = "speaker"
	OutputHeadphone Output = "headphone"
	OutputBoth      Output = "both"
)

// The Echo Pop 1st gen (churro) plays the way the Echo Dot 5th gen does (paths_cannoli.go) on the same
// MT8519 and Linux 6.18: DL2 Playback (mt-snd-card's device 1, hw:0,1, DAPM inputs I40/I41) through the
// interconnect into O04/O05, the eTDM2 output, to a TI TAS5805M. Read on one unit (2026-12-17): DL2 at
// 48 kHz with those two routes on plays from the speaker.
//
// The amplifier's "Master Playback Volume" runs 0..158 with 110 at 0 dB and 1 dB a step, so anything over
// 110 is gain, and the kernel refuses it. The daemon never writes above churroMasterUnity: no Speaker gain
// is offered here (gainOnPath is off), and the one write there is, in initSequence, is 110 itself.
const (
	churroMaster      = "Master Playback Volume"
	churroMasterUnity = 110
)

// churroDL2Route routes DL2 (I40/I41) into eTDM2 (O04/O05); applied at init and on every stream open.
var churroDL2Route = []kctl{
	{name: "O04 I40 Switch", level: 1},
	{name: "O05 I41 Switch", level: 1},
}

var initSequence = []kctl{
	churroDL2Route[0],
	churroDL2Route[1],
	{name: "O04 I20 Switch", level: 0, ifPresent: true},
	{name: "O05 I21 Switch", level: 0, ifPresent: true},
	{name: churroMaster, level: churroMasterUnity},
}

// churroSpeaker is the one path: the amplifier at 0 dB.
var churroSpeaker = []kctl{{name: churroMaster, level: churroMasterUnity}}

var pathSequence = map[Output][]kctl{
	OutputSpeaker:   churroSpeaker,
	OutputHeadphone: churroSpeaker,
	OutputBoth:      churroSpeaker,
}

// headphoneOff is nothing: there is no jack to leave.
var headphoneOff = []kctl{}

// gainOnPath is off: the amplifier's volume above 110 is gain the kernel refuses, so no Speaker gain is
// offered on this board (see mayHaveTAS5805M).
const gainOnPath = false

// withSpeakerGain is seq unchanged: the gain is not on the path.
func withSpeakerGain(seq []kctl, _ Output, _ int) []kctl { return seq }

// speakerGainControls is nothing.
func speakerGainControls(int) []kctl { return nil }

// jackPoll is how often the jack would be sampled; there is none (DetectOutput).
const jackPoll = time.Second

// DetectOutput is always the speaker: there is no jack.
func DetectOutput() Output { return OutputSpeaker }

// VolumeSteps is the number of volume steps; the range is config's.
const VolumeSteps = config.VolumeSteps

// volumeCurves is the Echo Pop's own: its Fire OS VolumeCurves.xml speaker music row
// (0,5,9,18,24,31,36,43,50,54,58,61,65,68,72,77,79,82,86,89,90..100, read 2026-12-17) through the audio
// policy's default speaker curve, linear in dB between 1:-58, 20:-40, 60:-17 and 100:0, as the Dot 5th gen's
// (paths_cannoli.go), without the per-speaker-vendor offsets (VolumeGainTuning, at most about 5 dB a step):
// -90 dB (silent) at step 0 up to 0 dB at the top step.
var volumeCurves = map[Output][VolumeSteps + 1]float64{
	OutputSpeaker:   churroCurve,
	OutputHeadphone: churroCurve,
	OutputBoth:      churroCurve,
}

var churroCurve = [VolumeSteps + 1]float64{
	-90, -54.21, -50.42, -41.89, -37.7, -33.68, -30.8, -26.78, -22.75, -20.45,
	-18.15, -16.58, -14.88, -13.6, -11.9, -9.78, -8.93, -7.65, -5.95, -4.68,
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

// The playback ring: six periods of 1024 frames at 48 kHz, 128 ms. The MT8519's DL2 buffer size has
// not been read on this board.
const (
	period  = 1024
	periods = 6
)

// DRAMHold is unused here.
const DRAMHold = ""

// startFull is off: no restart storm has been seen on this board.
const startFull = false

// softRef is on as a fallback: the capture reads the playback looped back on UL9 (mic/device_churro.go)
// and turns the software reference off (echoref.Use), so this player only feeds it where that loopback's
// routes could not be set.
const softRef = true

// speakerFormat is eTDM2's rate on this board, 48 kHz (Rate), so nothing is resampled on the way out; the
// FE gets 16-bit samples and the back end widens them to its 32-bit slots.
var speakerFormat = cardFormat{rate: Rate, bits: Bits, open: churroDL2Route}

// formatFor is the one format, whatever the output is called.
func formatFor(Output) cardFormat { return speakerFormat }

// MediaService is the init service that owns the playback device on Fire OS: Amazon's mixer daemon.
const MediaService = "mixer"

// AmpSwitch is empty: the amplifier is powered with the stream by its driver.
const AmpSwitch = ""

// MuteSwitch is empty: no separate amplifier mute.
const MuteSwitch = ""

// idleGate is none: the driver powers the amplifier with the stream and no idle gate has been written
// for this board.
var idleGate *ampGate

// mayHaveTAS5805M is false: the TAS5805M's volume here is "Master Playback Volume" (churroMaster), not the
// control gain.go looks for, and its range above 110 is gain this board never uses.
const mayHaveTAS5805M = false

// OutputBoost is make-up gain on the output.
const OutputBoost = 1.0

// DriverTuning is off: Fire OS's tuning files for this board (/vendor/etc/audio-algorithms) have not been
// read, so the speaker plays flat, through volumeCurves.
const DriverTuning = false

// tuningSet is nil: there is no vendor tuning to load (DriverTuning).
var tuningSet *asp.Set

// firstCurves is empty: no tuning to put the volume in front of.
var firstCurves = map[string][VolumeSteps + 1]float64{}

// builtinMusicRows is empty: no tuning set here chooses its filters by a built-in VolumeCurves.xml row.
var builtinMusicRows = map[string][VolumeSteps + 1]int{}

// HasJack is false: no jack on the Echo Pop.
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
