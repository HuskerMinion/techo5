//go:build dot && iris

package speaker

import (
	"os"
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/asp"
)

// Output is one of the device's audio outputs.
type Output string

const (
	OutputSpeaker   Output = "speaker"
	OutputHeadphone Output = "headphone"
	OutputBoth      Output = "both"
)

// The Iris uses an ESMT AD82128 (sn5805 driver) on I2C bus 0 at 0x2d for its speaker.
// The ALSA card is AML-AUGESOUND with TDM-C playback on device 0.
// The amp needs to be moved from Deep Sleep to Play over I2C before audio comes out (amp_iris.go).
var initSequence []kctl
var pathSequence = map[Output][]kctl{
	OutputSpeaker: {},
}
var headphoneOff []kctl

func init() {
	// Bass and Treble go in front of the speaker's own EQ (eq_iris.go), which lifts nothing over full scale.
	ToneWithoutTuning = true
	hissingAmp = func() bool { return false }
	toneCeilingStep = func() int { return 0 }
	topLimitStep = func() int { return 0 }
}

const jackState = ""
const jackPoll = 500 * time.Millisecond

func DetectOutput() Output { return OutputSpeaker }

const VolumeSteps = config.VolumeSteps

var volumeCurves = map[Output][VolumeSteps + 1]float64{
	OutputSpeaker: {
		-90, -39, -36, -33, -32, -30, -28, -26, -24, -23,
		-21, -20, -19, -17, -16, -15, -14, -13, -13, -12,
		-12, -12, -12, -11, -11, -11, -11, -11, -10, -10, -10,
	},
}

// The playback ring: 32 periods, 683 ms, as the card's DMA stops now and then and a shorter ring ran dry
// (irisSystemTune). It is longer than HardwareTail, so a sound counts as over while the end of it still
// plays; what has to know when the room is quiet goes by Player.Latency (a follow-up question, voice).
const (
	period  = 1024
	periods = 32
)

const DRAMHold = ""
const startFull = false

// softRef: the microphones' echo reference is made from what the speaker sent (mic/device_iris.go).
const softRef = true

var openSequence []kctl

const MediaService = "media"
const AmpSwitch = ""

var MuteSwitch = ""
var idleGate *ampGate

const mayHaveTAS5805M = true
const OutputBoost = 1.0

// DriverTuning is off: a FIR as long as the stock one (1024 taps) saturates the A113X
// during music. The speaker's EQ is a few biquads instead (eq_iris.go).
const DriverTuning = false

var tuningSet *asp.Set
var firstCurves = map[string][VolumeSteps + 1]float64{}
var builtinMusicRows = map[string][VolumeSteps + 1]int{}

const HasJack = false
const HasBoth = false
const gainOnPath = false

func withSpeakerGain(seq []kctl, out Output, db int) []kctl { return seq }
func speakerGainControls(db int) []kctl                     { return nil }

const (
	PlaybackDevice = 0
	hwRate         = Rate
	hwTrimDB       = 0.0
	hwBits         = Bits
)

func ownVolumeTable() bool { return false }

func DetectHeadphone() bool {
	if jackState == "" {
		return false
	}
	b, err := os.ReadFile(jackState)
	if err != nil || strings.TrimSpace(string(b)) == "0" {
		return false
	}
	return true
}
