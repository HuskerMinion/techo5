//go:build dot && octave

package speaker

import (
	"log/slog"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/asp"
)

// Output is one of the Echo Studio's audio outputs. The Studio has no headphone jack, so the
// headphone and both names map to the same speaker path for shared code.
type Output string

const (
	OutputSpeaker   Output = "speaker"
	OutputHeadphone Output = "headphone"
	OutputBoth      Output = "both"
)

// The Echo Studio (octave) plays through the stock mt-snd-card's HDMIO backend to the CS42526 codec.
// M2 proved PCM device 0 ("HMDI_PLayback") is the physical speaker path; device 6 (DL1) only reaches
// the dummy I2S backend. The CS42526 takes 48 kHz S16_LE stereo; no sample-rate conversion is needed.
const (
	PlaybackDevice = 0
	hwTrimDB       = 0.0
)

// Safe hardware output level: CS42526 AOUT volumes are 0.5 dB steps with 255 = 0 dB, so 245 is
// -5 dB. Echod's software volume curve sits on top; this keeps the speaker quiet even at the top
// step and avoids repeating the M2 full-volume beep.
const octaveHwVolume = 245

var openSequence = []kctl{
	{name: "Ext_Speaker_Amp_Mute", value: "On"},
	{name: "Ext_Speaker_Amp_Switch", value: "Off"},
	{name: "CS42526 SHUTDOWN", level: 0},
	{name: "CS42526 Init", level: 1},
	{name: "CS42526 Volume Control AOUT1", level: octaveHwVolume},
	{name: "CS42526 Volume Control AOUT2", level: octaveHwVolume},
	{name: "CS42526 Volume Control AOUT3", level: octaveHwVolume},
}

var initSequence = []kctl{
	{name: "Ext_Speaker_Amp_Mute", value: "On"},
	{name: "Ext_Speaker_Amp_Switch", value: "Off"},
	{name: "CS42526 SHUTDOWN", level: 0},
	{name: "CS42526 Init", level: 1},
	{name: "CS42526 Volume Control AOUT1", level: octaveHwVolume},
	{name: "CS42526 Volume Control AOUT2", level: octaveHwVolume},
	{name: "CS42526 Volume Control AOUT3", level: octaveHwVolume},
}

var octavePath = []kctl{
	{name: "CS42526 SHUTDOWN", level: 0},
	{name: "CS42526 Volume Control AOUT1", level: octaveHwVolume},
	{name: "CS42526 Volume Control AOUT2", level: octaveHwVolume},
	{name: "CS42526 Volume Control AOUT3", level: octaveHwVolume},
}

var pathSequence = map[Output][]kctl{
	OutputSpeaker:   octavePath,
	OutputHeadphone: octavePath,
	OutputBoth:      octavePath,
}

var headphoneOff = []kctl{}

const jackPoll = time.Second

// DetectOutput always returns the speaker: octave has no headphone jack.
func DetectOutput() Output { return OutputSpeaker }

// VolumeSteps is the number of software volume steps.
const VolumeSteps = config.VolumeSteps

// octaveCurves use the Dot 3's shape (a quiet bottom, 0 dB at step 30); the CS42526 hardware level
// leaves a further -27.5 dB of fixed headroom in front of it.
var octaveCurves = map[Output][VolumeSteps + 1]float64{
	OutputSpeaker: {
		-90, -55, -51, -47, -43, -39, -35, -31, -27, -23,
		-20, -17, -14, -12, -10, -9, -8, -7, -6, -5,
		-4.5, -4, -3.5, -3, -2.5, -2, -1.5, -1, -0.5, -0.25, 0,
	},
	OutputHeadphone: {
		-90, -55, -51, -47, -43, -39, -35, -31, -27, -23,
		-20, -17, -14, -12, -10, -9, -8, -7, -6, -5,
		-4.5, -4, -3.5, -3, -2.5, -2, -1.5, -1, -0.5, -0.25, 0,
	},
	OutputBoth: {
		-90, -55, -51, -47, -43, -39, -35, -31, -27, -23,
		-20, -17, -14, -12, -10, -9, -8, -7, -6, -5,
		-4.5, -4, -3.5, -3, -2.5, -2, -1.5, -1, -0.5, -0.25, 0,
	},
}

var volumeCurves = octaveCurves

const (
	period  = 1024
	periods = 6
)

const DRAMHold = ""
const startFull = false
const softRef = true

var speakerFormat = cardFormat{rate: Rate, bits: Bits, channels: len(octaveSlots), open: openSequence}

func formatFor(Output) cardFormat { return speakerFormat }

// octaveSlots maps each of the CS42526's six channels to a driver: ch0 woofer, ch1 tweeter,
// ch2 mid right, ch3 mid top, ch4 mid left; ch5 is unused.
var octaveSlots = []int{0, 1, 2, 3, 4, -1}

// boardSplit returns the Studio's voicing split, run on the stereo source to fill the five driver
// channels. The per-driver crossover, driver EQ and global EQ are the vendor's, so they are read off
// the unit's own audio-algorithms files at run time (asp.LoadOctaveSplit), as the Echo 4th gen's are;
// the routing and the safety limiter are ours. A unit whose files are missing plays the bare design
// crossover (asp.NewOctaveCrossover) instead, so it is still safe and still keeps the bass off the tweeter.
func boardSplit() ([]int, *asp.Split) {
	s, dir, err := asp.LoadOctaveSplit(tuningDirs, period)
	if err != nil {
		slog.Error("octave: speaker voicing unavailable, playing the bare crossover", "err", err)
		return octaveSlots, asp.NewOctaveCrossover(period)
	}
	slog.Info("octave: adopted the vendor speaker voicing", "dir", dir)
	return octaveSlots, s
}

const MediaService = "media"

// AmpSwitch and MuteSwitch gate the CS42526 external amplifier and keep it muted whenever the
// daemon is idle. The kernel's machine driver calls these BOOL controls.
const AmpSwitch = "Ext_Speaker_Amp_Switch"
const MuteSwitch = "Ext_Speaker_Amp_Mute"

// idleGate puts the external amplifier to sleep once nothing has wanted the speaker for
// ampIdleAfter: mute the line-out first (Ext_Speaker_Amp_Mute On), then switch the amp off
// (Ext_Speaker_Amp_Switch Off); waking switches the amp on and releases the mute after the settle.
// This keeps the Studio quiet between responses instead of leaving the amplifier awake on silence.
var idleGate = &ampGate{
	control: "Ext_Speaker_Amp_Switch",
	on:      "On",
	off:     "Off",
	mute:    "Ext_Speaker_Amp_Mute",
	muted:   "On",
	unmuted: "Off",
}

const mayHaveTAS5805M = false
const OutputBoost = 1.0

// DriverTuning is off: the Studio does not adopt the vendor tuning through the generic tuningSet path
// (that path reads the vendor's matrix mixer and limiters, which are not ours to use here — the mixer
// is fed by a closed spatial render we cannot reproduce, and the real protection is a nonlinear
// excursion model we do not run). Instead boardSplit reads only the per-driver voicing at run time and
// applies it with our own routing and limiter, so the voicing rides in the board split, not a Tuning.
const DriverTuning = false

var tuningSet *asp.Set

var firstCurves = map[string][VolumeSteps + 1]float64{}
var builtinMusicRows = map[string][VolumeSteps + 1]int{}

const HasJack = false
const HasBoth = false

func ownVolumeTable() bool { return false }

const gainOnPath = false

func withSpeakerGain(seq []kctl, _ Output, _ int) []kctl { return seq }
func speakerGainControls(int) []kctl                     { return nil }
