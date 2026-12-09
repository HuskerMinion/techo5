//go:build dot && donut

package speaker

import (
	"math"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/asp"
)

// Output is one of the device's audio outputs.
type Output string

const (
	OutputSpeaker   Output = "speaker"
	OutputHeadphone Output = "headphone"
	// OutputBoth is the speaker and the jack at once, which this board does not do (HasBoth).
	OutputBoth Output = "both"
)

// The mixer sequences below come from the device: Fire OS's mixer_paths.xml on the Echo Dot 3rd gen
// (donut), unit 1, 2026-10-23.
// The Dot 3 plays out of the MT8516's AFE two ways, both from the AFE's O03/O04: over I2S to a TI
// TAS2770 amplifier on the speaker, or through the SoC's own codec to the jack, fed from DL1 (I05/I06)
// as Fire OS feeds them. (DL2, I07/I08, reaches the jack's codec and the echo reference but not the
// amplifier: on unit 1 a tone on it was quieter than the room.) On the jack both back ends are
// connected (formatFor; on the speaker the jack's is off) and the path picks the output by muting the
// other: the amplifier's digital volume (PCM Playback Volume) is at
// full on the speaker's path and zero on the jack's, which is how Fire OS keeps the speaker quiet while
// the jack plays, and the jack's mux is open on the speaker's. The amplifier's own level is DAC
// Playback Volume, 16 of 0 to 20 from boot, 11 to 21 dBV full scale at 0.5 dB a step. Found by
// echo-dot-assist (Gamer92000, MIT: devices/donut/README.md) and read off the unit.
var initSequence = []kctl{
	{name: "LINEOUT Ext Amp Switch", level: 0},
	{name: "HP Ext Amp Switch", level: 0},
	{name: "O03 I05 Switch", level: 1},
	{name: "O04 I06 Switch", level: 1},
	{name: "O03 I07 Switch", level: 0},
	{name: "O04 I08 Switch", level: 0},
	// The back ends (INT ADDA and I2S O03_O04) are the format's (formatFor): written here, the jack's
	// would join a stream already open at the speaker's 96 kHz, which its codec refuses.
}

var pathSequence = boardPaths(layout.Cupcake())

// dotPaths are the Echo Dot 3's two outputs, the speaker and the jack.
var dotPaths = map[Output][]kctl{
	OutputSpeaker: {
		{name: "Audio Amp Playback Volume", level: 0},
		{name: "PCM Playback Volume", level: 255},
		{name: ampLevel, level: ampUnity},
		{name: "LINEOUT Mux", value: "VOICE_AMP"},
		{name: "HPOUT Mux", value: "OPEN"},
	},
	OutputHeadphone: {
		{name: "Audio Amp Playback Volume", level: 3},
		{name: "PCM Playback Volume", level: 0},
		{name: "LINEOUT Mux", value: "OPEN"},
		{name: "HPOUT Mux", value: "AUDIO_AMP"},
	},
}

// The Echo Input (cupcake) is this board with no speaker and no amplifier: its only wired output is the
// MT8167 codec's 3.5 mm line out, which Amazon sells as a line out for a speaker of your own. So on
// the Echo Input the line out stands where the speaker is in everything else: one output, called
// OutputSpeaker, with no Audio output choice (HasJack), no Speaker gain (gainOnPath) and no jack
// switch to follow (DetectOutput). Its path is the Dot 3's jack path with the amplifier's controls left
// to the board that has them (ifPresent), and both of the codec's output muxes open: the jack is the
// codec's HPOUT on the Dot 3, and which of HPOUT and LINEOUT carries the Echo Input's socket has not
// been read off a unit yet (echo-dot-assist, devices/cupcake: "no amplifier in the DTB").
var cupcakeLineOut = []kctl{
	{name: "Audio Amp Playback Volume", level: 3},
	{name: "PCM Playback Volume", level: 0, ifPresent: true},
	{name: "LINEOUT Mux", value: "VOICE_AMP"},
	{name: "HPOUT Mux", value: "AUDIO_AMP"},
}

// boardPaths is the board's paths: the Dot 3's, or on the Echo Input its line out as the one output.
func boardPaths(cupcake bool) map[Output][]kctl {
	if !cupcake {
		return dotPaths
	}
	return map[Output][]kctl{
		OutputSpeaker:   cupcakeLineOut,
		OutputHeadphone: cupcakeLineOut,
	}
}

// headphoneOff takes the jack's path down when it is left.
var headphoneOff = []kctl{
	{name: "HPOUT Mux", value: "OPEN"},
}

// ampLevel is the TAS2770's level, 0.5 dB a step; ampUnity is where the board boots it and where Fire
// OS leaves it.
const (
	ampLevel = "DAC Playback Volume"
	ampUnity = 16
	ampMax   = 20
)

// gainOnPath is whether the Speaker gain setting is written with the speaker's path: here it is the
// amplifier's own level, raised from ampUnity by up to 2 dB, which is all the control has above it. The
// Echo Input has no amplifier, so no Speaker gain: its volume is the line out's, and the speaker that
// is plugged into it has its own.
var gainOnPath = !layout.Cupcake()

// withSpeakerGain is seq, out's path, with the Speaker gain in it.
func withSpeakerGain(seq []kctl, out Output, db int) []kctl {
	if out != OutputSpeaker {
		return seq
	}
	gained := slices.Clone(seq)
	for i := range gained {
		if gained[i].name == ampLevel {
			gained[i].level = ampFor(db)
		}
	}
	return gained
}

// speakerGainControls is what a change of the Speaker gain writes while the speaker plays.
func speakerGainControls(db int) []kctl {
	return []kctl{{name: ampLevel, level: ampFor(db)}}
}

// ampFor is the amplifier's level for a Speaker gain of db dB.
func ampFor(db int) int32 {
	db = max(0, min(db, config.SpeakerGainMax))
	return int32(min(ampUnity+2*db, ampMax))
}

// jackState is the kernel's headphone jack switch: 1 while something is plugged in.
const jackState = "/sys/class/switch/h2w/state"

// jackPoll is how often the jack switch is sampled.
const jackPoll = 500 * time.Millisecond

// DetectOutput picks the output to use. A missing switch means no jack detection, so assume the
// speaker. The Echo Input has one output, its line out, played as the speaker (boardPaths).
func DetectOutput() Output {
	if layout.Cupcake() {
		return OutputSpeaker
	}
	b, err := os.ReadFile(jackState)
	if err != nil || strings.TrimSpace(string(b)) == "0" {
		return OutputSpeaker
	}
	return OutputHeadphone
}

// VolumeSteps is the number of volume steps; the range is config's.
const VolumeSteps = config.VolumeSteps

// volumeCurves are the board's volume curves: index is the volume step, value is attenuation in dB.
//
// The speaker's low end is its own. The Dot 2's curve, which it started with, has its first step at
// -33 dB, and through the Dot 3's TAS2770 that was still far from quiet (the user, 2026-10-25, on
// dot-v1.0.33). So the first step is -55 dB, and the low steps come up 3 to 4 dB at a time to meet the
// Dot 2's curve at step 12; from there up it is the Dot 2's, smoothed where that one repeats a value.
// This is the curve the speaker plays by untuned. With the tuning, the unit's own music volume table
// goes in front of it instead (firstCurves), which also starts at -55 dB.
//
// The Echo Input's line out takes the jack's curve for both: it is the same codec output, and a line
// out drives a speaker that has its own volume, not a speaker of the Echo's own.
var volumeCurves = boardCurves(layout.Cupcake())

// dotCurves are the Echo Dot 3's curves.
var dotCurves = map[Output][VolumeSteps + 1]float64{
	OutputSpeaker: {
		-90, -55, -51, -47, -43, -39, -35, -31, -27, -23,
		-20, -17, -14, -12, -10, -9, -8, -7, -6, -5,
		-4.5, -4, -3.5, -3, -2.5, -2, -1.5, -1, -0.5, -0.25, 0,
	},
	OutputHeadphone: {
		-100, -39, -38, -36, -34, -33, -31, -29, -27, -26,
		-25, -24, -23, -21, -20, -19, -18, -17, -15, -14,
		-13, -12, -11, -9, -8, -7, -6, -4, -3, -2, 0,
	},
}

// boardCurves is the board's volume curves: the Dot 3's, or the jack's for both outputs on the Echo Input.
func boardCurves(cupcake bool) map[Output][VolumeSteps + 1]float64 {
	if !cupcake {
		return dotCurves
	}
	return map[Output][VolumeSteps + 1]float64{
		OutputSpeaker:   dotCurves[OutputHeadphone],
		OutputHeadphone: dotCurves[OutputHeadphone],
	}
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

// The playback ring: over 36 KB, always, and inside the quiet margin. The MT8516 AFE driver puts a DL1
// ring of 36 KB or less in its internal SRAM (mt8167-afe-pcm.c, max_sram_size), mapped as device
// memory, and zeroing it at the start of the stream (a memset that uses DC ZVA) takes an alignment
// fault and panics the kernel: a 4096-frame 16-bit ring (16 KB) did exactly that on unit 1, 2026-10-23,
// three times. The ring also has to stay under HardwareTail (150 ms), and at 48 kHz 16-bit both cannot
// hold. Both formats below make six periods of 1024 frames at Rate, 128 ms and 48 KB: the speaker's at
// 96 kHz 16-bit, the jack's at 48 kHz in 32-bit containers.
const (
	period  = 1024
	periods = 6
)

// DRAMHold is unused here.
const DRAMHold = ""

// startFull is off: no restart storm has been seen on this board.
const startFull = false

// softRef is on: the capture uses the card's DL1_AWB_Record where it opens, and otherwise asks for
// the software reference (echoref.InUse), which this player then feeds.
const softRef = true

// The card runs two ways, and the player opens it again when the output moves from one to the other.
//
// The speaker's: 96 kHz, 16-bit, the amplifier's I2S back end alone. At 48 kHz the TAS2770 turns the
// upper frequencies of speech and music into static (techo5-dot#20): a sweep is clean low and gritty at
// the top, and the same sentence that is clean on a Show crackles here, from echod and from aplay alike.
// At 96 kHz it is clean, as it was in the port's first build (donut.3, 2b9c706c): the user's bench unit
// played with static on every build from donut.8 (48 kHz S24_LE) to v1.0.32 and without it on donut.3,
// 2026-10-24. The jack's codec refuses 96 kHz, and with its back end connected DL1 will not open at that
// rate at all, so it is off here.
//
// The jack's: 48 kHz in 32-bit containers (S24_LE), both back ends connected, as the jack needs; the
// amplifier is silent on this path, so its static is not heard. Its digital volume goes to zero before
// the stream opens: the jack's path (pathSequence) is written only after setOutput's drain, and until
// then the amplifier would play the 48 kHz stream at full. DPCM refuses to prepare a
// front end with no back end enabled ("ASoC: no backend DAIs enabled for DL1 Playback", EINVAL), so the
// routes go on before the device opens.
var (
	speakerFormat = cardFormat{rate: 2 * Rate, bits: Bits, open: []kctl{
		{name: "O03 I05 Switch", level: 1},
		{name: "O04 I06 Switch", level: 1},
		{name: "INT ADDA O03_O04 Switch", level: 0},
		{name: "I2S O03_O04 Switch", level: 1},
	}}
	jackFormat = cardFormat{rate: Rate, bits: 32, open: []kctl{
		// The amplifier's, which the Echo Input does not have.
		{name: "PCM Playback Volume", level: 0, ifPresent: true},
		{name: "O03 I05 Switch", level: 1},
		{name: "O04 I06 Switch", level: 1},
		{name: "INT ADDA O03_O04 Switch", level: 1},
		{name: "I2S O03_O04 Switch", level: 1},
	}}
)

// formatFor is the speaker's format on the speaker and the jack's on the jack. The Echo Input plays
// its line out, the jack's codec, in the jack's format whatever the output is called.
func formatFor(out Output) cardFormat {
	if out == OutputSpeaker && !layout.Cupcake() {
		return speakerFormat
	}
	return jackFormat
}

// MediaService is the init service that owns Android's audio HAL on Fire OS.
const MediaService = "media"

// AmpSwitch is empty: the TAS2770 has no gate of its own on this card; its digital volume carries the
// speaker's on and off (pathSequence).
const AmpSwitch = ""

// MuteSwitch is empty: no separate amplifier mute.
const MuteSwitch = ""

// idleGate is none: nothing on this card to put to sleep (idle.go).
var idleGate *ampGate

// mayHaveTAS5805M is false: the amplifier is a TAS2770.
const mayHaveTAS5805M = false

// OutputBoost is make-up gain on the output.
const OutputBoost = 1.0

// DriverTuning is on for the Dot 3: Fire OS's own chain for it (asp.Donut: UserEQ, six 2048-tap
// filters and the compressor and limiters), read from the unit's /vendor/etc/audio-algorithms, which
// the boot script adopts from Fire OS's system partition into the store (techo5-dot#73). Without it the
// speaker plays flat and thin, and Speaker EQ, Bass, Treble and Clearer speech have nothing to work
// on. The Echo Input's line out drives a speaker of the owner's, which the Dot 3's tuning is not for,
// so it plays untuned.
var DriverTuning = !layout.Cupcake()

// tuningSet is asp.Donut, by name: its directory looks like the Dot 2's to asp.SetFor.
var tuningSet = &asp.Donut

// firstCurves puts the volume in front of the tuning, where Fire OS has it: the unit's own music volume
// table, which its AFE.cfg gives the vendor's chain ("music_volTab", read by ownVolumeTable). This copy
// of unit 1's table is for a unit whose AFE.cfg has none: 0 dB at the top step, so full volume is
// Fire OS's own, and the tuning's compressor and limiters see the level they were set for.
var firstCurves = map[string][VolumeSteps + 1]float64{"donut": donutMusicTable}

// donutMusicTable is the Dot 3's music_volTab (AFE.cfg, unit 1, 2026-10-23), with mute for its -200.
var donutMusicTable = [VolumeSteps + 1]float64{
	-90, -55, -50, -46, -43, -40, -38, -35, -32, -31,
	-28, -25, -24, -22, -21, -20, -18, -16, -13, -13,
	-12, -11, -10, -9, -8, -6, -5, -4, -2, -1, 0,
}

// builtinMusicRows is empty: no tuning set here chooses its filters by a built-in VolumeCurves.xml row
// (vendor_volume.go).
var builtinMusicRows = map[string][VolumeSteps + 1]int{}

// HasJack is whether the device has a headphone jack beside its speaker, and so the Audio output
// choice: the Dot 3 has one, on the SoC codec. The Echo Input's line out is its only output, so there
// is nothing to choose (boardPaths).
var HasJack = !layout.Cupcake()

// HasBoth is whether the speaker and the jack can play at once: not tried, so not offered.
const HasBoth = false

// PlaybackDevice is DL1_Playback, at the output's format (formatFor). S24_LE on the jack's: the
// amplifier plays nothing of S32_LE, though it takes it (unit 1, 2026-10-23).
const (
	PlaybackDevice = 6
	hwTrimDB       = 0.0
)

// ownVolumeTable is whether the unit's AFE.cfg volume table is used in place of firstCurves: on the
// Dot 3, whose AFE.cfg gives its chain one ("music_volTab", as the 2nd gen Shows' do, paths_cronos.go).
func ownVolumeTable() bool { return !layout.Cupcake() }
