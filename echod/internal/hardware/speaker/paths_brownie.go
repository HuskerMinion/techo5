//go:build dot && cannoli && brownie && !laser

package speaker

import (
	"math"
	"os"
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/asp"
	"github.com/HuskerMinion/techo5/echod/internal/lib/input"
)

// Output is one of the device's audio outputs: the internal speaker, the 3.5 mm line-out / headphone
// jack, or (on TECHO5's mainline 6.18 arm64 kernel only, HasBoth) both at once.
type Output string

const (
	OutputSpeaker   Output = "speaker"
	OutputHeadphone Output = "headphone"
	OutputBoth      Output = "both"
)

// The Echo Dot 4th gen (brownie) plays the way the Echo Dot 5th gen does (paths_cannoli.go), on brownie's
// MT8512: DL2 Playback (mt-snd-card's device 1, DAPM inputs I40/I41) through the interconnect into
// O04/O05, the eTDM2 output, I2S at a fixed 96 kHz, two channels, 32 bits (the device tree's
// etdm2-out-force-*), to a TI TAS5805M at i2c 0-002c or, on some hardware revisions (techo5-dot#121), a
// Maxim MAX98396 at i2c 0-003d. Read on a TAS5805M unit (2026-12-04, slot-B Linux): with "O04 I40 Switch"
// and "O05 I41 Switch" on (off from boot) a tone through DL2 at 96 kHz plays from the speaker, at the
// amplifier's "Master TAS5805m Playback Volume A" of 110 (0 dB, where the driver leaves it; the level
// brownie's DriverTuning was measured at). On MAX98396 units, the amplifier boots with "Speaker Safe Mode A"
// enabled (-30 dB cap); its Fire OS calibration from the stock Echo Dot 4th gen /system/vendor/etc/mixer_paths.xml
// ("normal-playback speaker-maxim" path, paired in that file with the TI path at 110) is written, read back,
// and only then taken out of safe mode by amp_brownie.go.

// brownieMaster caps mainline Linux's tas5805m.c ("Master Playback Volume", 0..158 with 110 at 0 dB)
// at 0 dB; absent and skipped on Amazon's 4.9 kernel ("Master TAS5805m Playback Volume A", already 110)
// and on MAX98396 revisions.
const (
	brownieMaster      = "Master Playback Volume"
	brownieMasterUnity = 110
	swHeadphoneInsert  = 0x02 // SW_HEADPHONE_INSERT on mainline gpio-keys
)

// brownieDL2Route routes DL2 (I40/I41) into eTDM2 (O04/O05); applied at init and on every stream open.
var brownieDL2Route = []kctl{
	{name: "O04 I40 Switch", level: 1},
	{name: "O05 I41 Switch", level: 1},
}

// brownieInit618 initializes the speaker and, on mainline 6.18, the GASRC3 96->48 kHz + INT ADDA
// (mt8512-codec) + external line-out op-amp controls.
var brownieInit618 = []kctl{
	{name: "LineOut_Mute", level: 1, ifPresent: true},
	{name: "LineOut_Enable", level: 0, ifPresent: true},
	{name: "LineOut_Gain_Enable", level: 0, ifPresent: true},
	{name: "GASRC3 Input Mux", value: "Gasrc_2ch", ifPresent: true},
	{name: "GASRC3 Output Mux", value: "Gasrc_2ch", ifPresent: true},
	{name: "O48 I40 Switch", level: 1, ifPresent: true},
	{name: "O49 I41 Switch", level: 1, ifPresent: true},
	brownieDL2Route[0],
	brownieDL2Route[1],
	{name: "O04 I20 Switch", level: 0, ifPresent: true},
	{name: "O05 I21 Switch", level: 0, ifPresent: true},
	{name: brownieMaster, level: brownieMasterUnity, ifPresent: true},
}

// browniePaths618 switches DL2, on mainline 6.18, between the internal speaker (eTDM2 O04/O05), the 3.5 mm line-out /
// headphone jack (GASRC3 O48/O49 -> INT ADDA O20/O21 + op-amp GPIOs), or both. Every transition
// enables the target back-end switch(es) before disabling the inactive back-end switch(es) so DPCM
// never sees DL2 with zero active back ends.
var browniePaths618 = map[Output][]kctl{
	OutputSpeaker: {
		{name: "O04 I40 Switch", level: 1},
		{name: "O05 I41 Switch", level: 1},
		{name: brownieMaster, level: brownieMasterUnity, ifPresent: true},
		{name: "O20 I38 Switch", level: 0, ifPresent: true},
		{name: "O21 I39 Switch", level: 0, ifPresent: true},
	},
	OutputHeadphone: {
		{name: "O48 I40 Switch", level: 1},
		{name: "O49 I41 Switch", level: 1},
		{name: "O20 I38 Switch", level: 1},
		{name: "O21 I39 Switch", level: 1},
		{name: "O04 I40 Switch", level: 0},
		{name: "O05 I41 Switch", level: 0},
		{name: "LineOut_Gain_Enable", level: 0},
		{name: "LineOut_Enable", level: 1},
		{name: "LineOut_Mute", level: 0},
	},
	OutputBoth: {
		{name: "O04 I40 Switch", level: 1},
		{name: "O05 I41 Switch", level: 1},
		{name: brownieMaster, level: brownieMasterUnity, ifPresent: true},
		{name: "O48 I40 Switch", level: 1},
		{name: "O49 I41 Switch", level: 1},
		{name: "O20 I38 Switch", level: 1},
		{name: "O21 I39 Switch", level: 1},
		{name: "LineOut_Gain_Enable", level: 0},
		{name: "LineOut_Enable", level: 1},
		{name: "LineOut_Mute", level: 0},
	},
}

// headphoneOff mutes the external line-out op-amp before disabling it (pop-free). Both controls are
// ifPresent so 4.9 arm kernels without the line-out controls skip them cleanly.
var headphoneOff = []kctl{
	{name: "LineOut_Mute", level: 1, ifPresent: true},
	{name: "LineOut_Enable", level: 0, ifPresent: true},
}

// gainOnPath is off: no Speaker gain is offered on brownie (see mayHaveTAS5805M).
const gainOnPath = false

// withSpeakerGain is seq unchanged: the gain is not on the path.
func withSpeakerGain(seq []kctl, _ Output, _ int) []kctl { return seq }

// speakerGainControls is nothing: gain.go writes the amplifier's level.
func speakerGainControls(int) []kctl { return nil }

// jackPoll is how often the headphone jack switch is sampled.
const jackPoll = 500 * time.Millisecond

// jackState is the 4.9 kernel's jack switch, 1 while something is plugged in: an attribute of Amazon's
// accdet driver (accdet_amzn.c), since that kernel has no /sys/class/switch/h2w.
var jackState = "/sys/bus/platform/drivers/Accdet_Driver/accdet_plugged"

// detectJackSwitch is whether something is in the jack: SW_HEADPHONE_INSERT of mainline's gpio-keys, or
// jackState on 4.9. Tests replace it.
var detectJackSwitch = byKernel(jackSwitch618, jackSwitch49)

func jackSwitch618() (bool, error) {
	dev, err := input.Find("gpio-keys")
	if err != nil {
		return false, err
	}
	defer dev.Close()
	return dev.Switch(swHeadphoneInsert)
}

func jackSwitch49() (bool, error) {
	b, err := os.ReadFile(jackState)
	return err == nil && strings.TrimSpace(string(b)) == "1", err
}

// DetectOutput picks the output to use. A switch that cannot be read means no jack detection, so assume
// the speaker.
func DetectOutput() Output {
	inserted, err := detectJackSwitch()
	if err != nil || !inserted {
		return OutputSpeaker
	}
	return OutputHeadphone
}

// VolumeSteps is the number of volume steps; the range is config's.
const VolumeSteps = config.VolumeSteps

// volumeCurves is Fire OS's own speaker music curve for this board (8349 system.img) on the speaker
// and Both paths, and the smooth untuned Dot/Spot 3.5 mm jack curve on OutputHeadphone.
var volumeCurves = map[Output][VolumeSteps + 1]float64{
	OutputSpeaker:   brownieCurve,
	OutputHeadphone: byKernel(brownieHeadphoneCurve, brownieJackCurve),
	OutputBoth:      brownieCurve,
}

var brownieCurve = [VolumeSteps + 1]float64{
	-90, -56.11, -54.21, -52.32, -49.47, -43.79, -38.85, -35.4, -32.52, -29.07,
	-26.2, -23.9, -21.02, -19.3, -18.15, -16.57, -14.45, -12.75, -10.62, -9.35,
	-8.5, -7.65, -6.8, -5.95, -5.1, -4.25, -3.4, -2.55, -1.7, -0.85, 0,
}

var brownieHeadphoneCurve = [VolumeSteps + 1]float64{
	-100, -39, -38, -36, -34, -33, -31, -29, -27, -26,
	-25, -24, -23, -21, -20, -19, -18, -17, -15, -14,
	-13, -12, -11, -9, -8, -7, -6, -4, -3, -2, 0,
}

// brownieJackCurve is Fire OS's for the jack, used on 4.9: VolumeCurves.xml's <lineout><music>, the same 31 levels as
// the speaker's, through default_volume_tables.xml's DEFAULT_DEVICE_CATEGORY_HEADSET_VOLUME_CURVE,
// between its points 1:-49.5, 33:-33.5, 66:-17 and 100:0.
var brownieJackCurve = [VolumeSteps + 1]float64{
	-90, -48.5, -47.5, -46.5, -45, -42, -39, -36, -33.5, -30.5,
	-28, -26, -23.5, -22, -21, -19.5, -17, -15, -12.5, -11,
	-10, -9, -8, -7, -6, -5, -4, -3, -2, -1,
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
var speakerFormat = cardFormat{rate: 2 * Rate, bits: Bits, open: brownieDL2Route}

// brownieJackFormat49 is the jack's on 4.9: 48 kHz, the most the SoC's codec takes, with nothing converting in
// front of it as GASRC3 does on 6.18. The player opens the stream again when the output moves between the two.
var brownieJackFormat49 = cardFormat{rate: Rate, bits: Bits, open: brownieJackRoute49}

// formatFor is the speaker's format on every output on 6.18, and on 4.9 the jack's own on the jack.
func formatFor(out Output) cardFormat {
	if brownieMainline() {
		return speakerFormat
	}
	return brownieFormat49(out)
}

func brownieFormat49(out Output) cardFormat {
	if out == OutputHeadphone {
		return brownieJackFormat49
	}
	return brownieSpeakerFormat49
}

// brownieSpeakerFormat49 is speakerFormat with the jack's route taken down as it opens.
var brownieSpeakerFormat49 = cardFormat{rate: 2 * Rate, bits: Bits, open: brownieSpeakerRoute49}

// MediaService is the init service that owns the playback device on Fire OS: Amazon's mixer daemon.
const MediaService = "mixer"

// AmpSwitch is empty: either amplifier is powered with the stream by its driver.
const AmpSwitch = ""

// MuteSwitch is empty: no separate amplifier mute.
const MuteSwitch = ""

// idleGate is the TAS5805M's I2C Deep Sleep / Play state while nothing has wanted the speaker for
// idleAfter (idle.go, amp_brownie.go); nil on MAX98396 units, where the driver powers the amplifier
// with the stream and exposes no idle/sleep control (as on the Echo Dot 5th gen).
var idleGate = brownieIdleGate()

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

// HasJack is true: the 3.5 mm output is the SoC codec's line out, on both kernels.
const HasJack = true

// HasBoth is true on mainline 6.18, where GASRC3 converts for the line out while DL2 feeds the speaker. On
// 4.9 the speaker's back end runs at 96 kHz alone and the jack's codec takes 48 at most.
var HasBoth = brownieMainline()

// PlaybackDevice is DL2 Playback on mt-snd-card (see initSequence).
const (
	PlaybackDevice = 1
	hwTrimDB       = 0.0
)

// ownVolumeTable is false: only the 2nd gen Shows read their AFE.cfg's table (paths_cronos.go).
func ownVolumeTable() bool { return false }
