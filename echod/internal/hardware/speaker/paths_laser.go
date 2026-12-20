//go:build dot && cannoli && laser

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

// The Echo 4th gen (laser, MT8512) has three drivers on two TI TAS5805M amplifiers across one
// four-channel eTDM2 output (the device tree forces etdm2-out to 4 channels / 96 kHz / 32 bits, two
// codecs tas5805m_1/tas5805m_2 at i2c 0-002c and 0-002d): amplifier A on interconnect O04/O05 ("Master
// TAS5805m Playback Volume A") drives the two tweeters, amplifier B on O06/O07 (Volume B) the woofer,
// confirmed by the microphone array (2026-12-20). The multichannel downlink front end, DLM (mt-snd-card's
// device 0, DAPM inputs I22/I23/I24/I25), feeds all four slots: its four channels reach O04/O05/O06/O07 as
// the Fire OS "normal-playback speaker" path has them, with "Speaker_Power_Enable" on (off from boot) to
// power amp B and its boost rail. A tone through DLM at 96 kHz plays from all three drivers (woofer test
// 2026-12-20). The brownie clone this was forked from drove only DL2 -> O04/O05 (amp A), so the woofer was
// never fed and there was no sub; laser instead opens DLM and expandOutput (output_laser.go) splits the
// stereo mix into the four-channel frame with a crossover. The amplifiers keep the driver's 0 dB default
// (Volume 110, as brownie's DriverTuning was measured at).

// laserSpeakerRoute routes DLM (I22/I23/I24/I25) into eTDM2 (O04/O05/O06/O07) and powers the speaker
// amplifiers; applied at init and on every stream open.
var laserSpeakerRoute = []kctl{
	{name: "Speaker_Power_Enable", level: 1},
	{name: "O04 I22 Switch", level: 1}, // DLM ch0 -> amp A left tweeter
	{name: "O05 I23 Switch", level: 1}, // DLM ch1 -> amp A right tweeter
	{name: "O06 I24 Switch", level: 1}, // DLM ch2 -> amp B woofer
	{name: "O07 I25 Switch", level: 1}, // DLM ch3 -> amp B woofer
}

var initSequence = []kctl{
	laserSpeakerRoute[0],
	laserSpeakerRoute[1],
	laserSpeakerRoute[2],
	laserSpeakerRoute[3],
	laserSpeakerRoute[4],
	// Leave the brownie DL2 stereo route off: laser feeds the tweeters from DLM (I22/I23), not DL2.
	{name: "O04 I40 Switch", level: 0, ifPresent: true},
	{name: "O05 I41 Switch", level: 0, ifPresent: true},
	{name: "O04 I20 Switch", level: 0, ifPresent: true},
	{name: "O05 I21 Switch", level: 0, ifPresent: true},
}

// cannoliSpeaker is the one path: TAS5805M boards keep the driver's 0 dB default (110, no control
// written), and MAX98396 boards set and verify their stock Dot 4 speaker-maxim levels before clearing
// "Speaker Safe Mode A" (amp_brownie.go).
var cannoliSpeaker = []kctl{}

var pathSequence = map[Output][]kctl{
	OutputSpeaker:   cannoliSpeaker,
	OutputHeadphone: cannoliSpeaker,
	OutputBoth:      cannoliSpeaker,
}

// headphoneOff is nothing: there is no jack to leave.
var headphoneOff = []kctl{}

// gainOnPath is off: no Speaker gain is offered on brownie (see mayHaveTAS5805M).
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

// volumeCurves is Fire OS's own speaker music curve for this board (8349 system.img): VolumeCurves.xml's
// <speaker><music> gives each of the 31 steps an index from 0 to 100 (builtinMusicRows), quieter through
// the middle than the Echo Dot 5th gen's, and default_volume_tables.xml's
// DEFAULT_DEVICE_CATEGORY_SPEAKER_VOLUME_CURVE turns an index into dB between its points 1:-58, 20:-40,
// 60:-17 and 100:0, linearly. VolumeGainTuning's per-speaker-vendor offsets are left out.
var volumeCurves = map[Output][VolumeSteps + 1]float64{
	OutputSpeaker:   brownieCurve,
	OutputHeadphone: brownieCurve,
	OutputBoth:      brownieCurve,
}

var brownieCurve = [VolumeSteps + 1]float64{
	-90, -56.11, -54.21, -52.32, -49.47, -43.79, -38.85, -35.4, -32.52, -29.07,
	-26.2, -23.9, -21.02, -19.3, -18.15, -16.57, -14.45, -12.75, -10.62, -9.35,
	-8.5, -7.65, -6.8, -5.95, -5.1, -4.25, -3.4, -2.55, -1.7, -0.85, 0,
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
var speakerFormat = cardFormat{rate: 2 * Rate, bits: Bits, open: laserSpeakerRoute}

// formatFor is the one format, whatever the output is called.
func formatFor(Output) cardFormat { return speakerFormat }

// MediaService is the init service that owns the playback device on Fire OS: Amazon's mixer daemon.
const MediaService = "mixer"

// AmpSwitch is empty: either amplifier is powered with the stream by its driver.
const AmpSwitch = ""

// MuteSwitch is empty: no separate amplifier mute.
const MuteSwitch = ""

// idleGate is the TAS5805M's I2C Deep Sleep / Play state while nothing has wanted the speaker for
// idleAfter (idle.go, amp_brownie.go); nil on MAX98396 units, where the driver powers the amplifier
// with the stream and exposes no idle/sleep control (as on the Echo Dot 5th gen).
var idleGate *ampGate // TODO(laser): TAS5805M I2C deep-sleep gate (amp_laser.go), as amp_brownie.go

// mayHaveTAS5805M is false though some units have a TAS5805M: both amplifiers stay at Amazon's fixed
// calibration from the stock Echo Dot 4th gen mixer_paths.xml (TI at 110 / 0 dB default, MAX98396 at
// the speaker-maxim path's levels in amp_brownie.go), the level the tuning's cone limit was set for
// (DriverTuning), so no Speaker gain is offered (GainAvailable, gain.go).
const mayHaveTAS5805M = false

// OutputBoost is make-up gain on the output.
const OutputBoost = 1.0

// DriverTuning is on: Fire OS's own chain for this board, which is the Echo Dot 5th gen's (lib/asp
// iir.go, asp.Cannoli) with files of its own in the unit's /vendor/etc/audio-algorithms (8349
// system.img), which the boot script adopts from system_a into the store. Its AFE.cfg ("Hardware
// Definition": "Brownie") names the same stages, and besides them a crossover and a second driver EQ
// (Tuple_DEQ.cfg) for a unit paired with another, which are not run here. Singleton_DEQ.cfg lifts
// 80-125 Hz some 16 dB over 1 kHz and takes 3-4 kHz down about 8; the multiband limiter splits at 150,
// 600 and 2400 Hz; the full-band limiter also holds the cone to 2.65 mm by a model of the driver (the
// vendor's limiters, blocklim.go). The thermal table (0, -4, -10, -15 dB) is not followed: nothing here
// reads this board's temperature for it yet (heat_other.go). Without the files the speaker plays flat.
const DriverTuning = true

// tuningSet is asp.Cannoli, by name: no file in the directory says which set it is.
var tuningSet = &asp.Cannoli

// firstCurves puts the volume in front of the tuning, where Fire OS has it: the board's own curve, so
// the limiters see the level they were set for.
var firstCurves = map[string][VolumeSteps + 1]float64{"cannoli": brownieCurve}

// builtinMusicRows are the speaker music rows of this board's VolumeCurves.xml by tuning set, for a unit
// without the file (vendor_volume.go): the tuning chooses its volume EQ and its full-band ceiling by
// these levels.
var builtinMusicRows = map[string][VolumeSteps + 1]int{
	"cannoli": {0, 3, 5, 7, 10, 16, 22, 28, 33, 39, 44, 48, 53, 56, 58, 61, 66, 70, 75, 78, 80, 82, 84,
		86, 88, 90, 92, 94, 96, 98, 100},
}

// HasJack is false for now. The Echo Dot 4th gen has a 3.5 mm audio output, but how it is routed on this
// card (and whether the kernel reports it) has not been read yet, so the speaker is the only output.
const HasJack = false

// HasBoth is false: one output.
const HasBoth = false

// PlaybackDevice is DLM Playback (the multichannel downlink, mt-snd-card's device 0), which feeds all
// four eTDM2 slots (see initSequence); not DL2 (device 1), which reaches only O04/O05.
const (
	PlaybackDevice = 0
	hwTrimDB       = 0.0
)

// ownVolumeTable is false: only the 2nd gen Shows read their AFE.cfg's table (paths_cronos.go).
func ownVolumeTable() bool { return false }
