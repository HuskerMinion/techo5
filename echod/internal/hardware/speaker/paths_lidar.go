//go:build dot && lidar

package speaker

import (
	"slices"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/asp"
)

// Output is one of the device's audio outputs.
type Output string

const (
	OutputSpeaker   Output = "speaker"
	OutputHeadphone Output = "headphone"
	// OutputBoth is the speaker and the jack at once, which lidar does not support (HasBoth).
	OutputBoth Output = "both"
)

// The Echo Plus 2nd gen (lidar) plays through the MT8516 AFE's DL1_FE (hw:0,0 "Playback", locked to
// 48 kHz) over I2S to a TI TLV320AIC3204 codec (i2c2 0x18). The internal speaker is a 2-way bi-amp
// system (LOL -> woofer, LOR -> tweeter) and the 3.5 mm jack is driven from HPL/HPR.
//
// The mainline machine driver (mt8516-amazon-lidar) handles the woofer/tweeter crossover biquads,
// DAC data path, speaker amplifier enable (GPIO105), 500 ms settle delay, MFP5 mute, and jack mux
// (GPIO109) via DAPM and the "Output Route" ("Speaker" / "Line Out") and "Speaker Channel" ("Mix" /
// "Left" / "Right") controls.
//
// There is no hardware jack-detect switch on lidar; switching between internal speaker, line out,
// and line in is controlled manually through the Audio output choice in Home Assistant.
func init() { hasJackDetect = false }

// openSequence is everything the codec needs before the stream opens: DL1 (I05/I06) to the I2S output
// (O03/O04), the mixers, the switches and the gains. Opening the stream powers the codec up and has the kernel
// let go of the amplifier, so a switch written after that pops in the speaker, loudly on a cold start. The
// jack's own switch is not here but in initSequence: the stream is also opened again with the jack playing.
var openSequence = []kctl{
	{name: "O03 I05 Switch", level: 1},
	{name: "O04 I06 Switch", level: 1},
	{name: "Speaker Channel", value: "Mix"},
	{name: "LO Driver Gain Volume", level: 6},  // 0 dB
	{name: "HP Driver Gain Volume", level: 11}, // +5 dB (line out level per UCM2)
	{name: "PCM Playback Volume", level: 127},  // 0 dB; volume is applied in software
	{name: "LOL Output Mixer L_DAC Switch", level: 1},
	{name: "LOR Output Mixer R_DAC Switch", level: 1},
	{name: "HPL Output Mixer L_DAC Switch", level: 1},
	{name: "HPR Output Mixer R_DAC Switch", level: 1},
	{name: "LO DAC Playback Switch", level: 1},
}

// initSequence is written once the stream is open. All of it but the jack's mute is there already.
var initSequence = slices.Concat(openSequence, headphoneOff)

// The jack's switch is let go before the route, while the jack is still disconnected, so that it does not
// click in what is plugged in. The speaker's stays on with the jack playing: the route has the kernel power
// the speaker's drivers and its amplifier down.
var pathSequence = map[Output][]kctl{
	OutputSpeaker: {
		{name: "LO DAC Playback Switch", level: 1},
		{name: "Output Route", value: "Speaker"},
	},
	OutputHeadphone: {
		{name: "HP DAC Playback Switch", level: 1},
		{name: "Output Route", value: "Line Out"},
	},
	OutputBoth: {
		{name: "LO DAC Playback Switch", level: 1},
		{name: "Output Route", value: "Speaker"},
	},
}

// headphoneOff mutes the headphone DAC drivers when leaving line out or during jack idle sleep,
// without switching Output Route back to the speaker amplifier.
var headphoneOff = []kctl{
	{name: "HP DAC Playback Switch", level: 0},
}

// gainOnPath is off until safe headroom above 0 dB on "LO Driver Gain Volume" is verified on hardware.
//
// TODO: Verify on a lidar unit whether raising "LO Driver Gain Volume" above 6 (0 dB) is safe without
// amplifier clipping if a Speaker gain boost control is desired.
const gainOnPath = false

// withSpeakerGain is seq unchanged while gainOnPath is false.
func withSpeakerGain(seq []kctl, _ Output, _ int) []kctl { return seq }

// speakerGainControls is nil while gainOnPath is false.
func speakerGainControls(int) []kctl { return nil }

// jackPoll is unused: with no switch in the jack there is nothing to watch (watchJack).
const jackPoll = time.Second

// DetectOutput always returns OutputSpeaker because lidar has no hardware jack-detect switch.
// Manual selection of Headphones / AUX and Line In is permitted via hasJackDetect = false.
func DetectOutput() Output { return OutputSpeaker }

// VolumeSteps is the number of volume steps; the range is config's.
const VolumeSteps = config.VolumeSteps

// volumeCurves are attenuation in dB per volume step.
//
// TODO: Read Fire OS's VolumeCurves.xml from a lidar unit and measure per-step loudness on both the
// internal speaker and the 3.5 mm line out; the curve is made up until then.
var volumeCurves = map[Output][VolumeSteps + 1]float64{
	OutputSpeaker:   lidarPlaceholderCurve,
	OutputHeadphone: lidarPlaceholderCurve,
	OutputBoth:      lidarPlaceholderCurve,
}

// lidarPlaceholderCurve starts and ends where the other Dots' curves do. No step is bigger than the one
// below it, from 3 dB at the bottom to 0.7 dB at the top. The top is 0 dB: the codec's own volume is at
// 0 dB too, which is as loud as Fire OS plays.
var lidarPlaceholderCurve = [VolumeSteps + 1]float64{
	-90, -54, -51, -48, -45, -42, -39, -36, -33, -30,
	-27.5, -25, -22.5, -20, -18, -16, -14, -12.5, -11, -9.5,
	-8.25, -7, -6, -5, -4.2, -3.5, -2.8, -2.1, -1.4, -0.7, 0,
}

// The playback ring: six periods of 1024 frames at 48 kHz (128 ms, 24 KB). The mainline MT8516 AFE
// driver allocates normal DMA memory rather than internal SRAM.
const (
	period  = 1024
	periods = 6
)

// DRAMHold is unused on mainline Linux.
const DRAMHold = ""

// startFull is off: no restart storm has been seen on this driver.
const startFull = false

// softRef is on as a fallback when AWB_FE cannot be opened (mic/device_lidar.go).
const softRef = true

// MediaService is empty: lidar runs mainline Linux without Android's media service.
const MediaService = ""

// AmpSwitch and MuteSwitch are empty: the mt8516-amazon-lidar machine driver manages GPIO105,
// the 500 ms settle delay, and MFP5 mute inside DAPM.
const (
	AmpSwitch  = ""
	MuteSwitch = ""
)

// idleGate is nil: the kernel machine driver controls amplifier power with the stream and route.
var idleGate *ampGate

// mayHaveTAS5805M is false: lidar uses a TLV320AIC3204 codec and external class-D speaker amp.
const mayHaveTAS5805M = false

// OutputBoost is make-up gain on the output.
const OutputBoost = 1.0

// DriverTuning is off for now: the woofer/tweeter crossover runs in the DAC biquads managed by the
// kernel driver, while Fire OS's upstream ASP files have not yet been read and wired into lib/asp.
//
// TODO: Read Fire OS's /vendor/etc/audio-algorithms (AFE.cfg, EQ_50/90/100.cfg, ParametricEQ.cfg,
// MBCL.cfg) from a lidar unit and add an asp.Set if upstream dynamic EQ/limiter tuning is wanted.
const DriverTuning = false

// tuningSet is nil while DriverTuning is false.
var tuningSet *asp.Set

// firstCurves and builtinMusicRows are empty while DriverTuning is false.
var (
	firstCurves      = map[string][VolumeSteps + 1]float64{}
	builtinMusicRows = map[string][VolumeSteps + 1]int{}
)

// HasJack is true: lidar has a 3.5 mm line-out / line-in jack.
const HasJack = true

// HasBoth is false: the hardware jack mux cannot drive both speaker and line out together.
const HasBoth = false

// PlaybackDevice is DL1_FE ("Playback") on amazon-lidar (hw:0,0), locked to 48 kHz S16_LE.
const (
	PlaybackDevice = 0
	hwRate         = Rate
	hwTrimDB       = 0.0
	hwBits         = Bits
)

// ownVolumeTable is false: only the 2nd gen Shows read their AFE.cfg's table.
func ownVolumeTable() bool { return false }
