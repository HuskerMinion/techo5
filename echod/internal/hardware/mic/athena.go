//go:build (!dot && !spot && !panel) || donut || cannoli || lidar

package mic

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/asp"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/privacy"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/alsa"
	"github.com/HuskerMinion/techo5/echod/internal/lib/audio"
	"github.com/HuskerMinion/techo5/echod/internal/lib/echoref"
)

// The 2nd gen Echo Show 8 (athena) on Amazon's own 32-bit 4.4 kernel. Its one card, mt-snd-card,
// has the microphones and the playback reference on two capture devices, where every other board has
// one device with the loopback inside the frame:
//
//   - hw:0,17 "I2S2ADC2_Capture": a TLV320ADC5140, four microphones, ch1/ch2 on its first data line
//     and ch3/ch4 on the second. Fire OS opens it at 96 kHz in 32-bit slots, four channels (asp.cfg
//     "Mics": 4 at 96000; AFE.cfg "Mics Input SamplingRate": 96000), and so does this.
//   - hw:0,9 "DL1_AWB_Record": the AFE writing back what its DL1 memory interface sends the
//     amplifier, so a digital copy of the playback, sample for sample, at the speaker's 96 kHz.
//
// Both are what Fire OS's own HAL opens for the recording Alexa hears: its PcmMerge capture
// provider (AudioALSACaptureDataProviderPcmMerge::open in vendor audio.primary.mt8183.so) takes
// "I2S2ADC2_Capture" as the main stream, S32_LE, 4 channels, 96 kHz, 4 periods, and
// "DL1_AWB_Record" as the sub stream, S16_LE, 2 channels, 96 kHz, the same period, and merges the
// two into asp.cfg's "6-channel pcm8.24 at 96 kHz" input. hw:0,16 (I2S0AWB) and hw:0,33 (I2S0VUL2)
// read digital zero on the unit with the speaker playing (M5, 2026-10-14); the HAL opens I2S0AWB only
// for a USB/BT echo path and never opens I2S0VUL2.
//
// Both are brought down to 16 kHz and interleaved into the 1st gen Show 8's frame (S24_3LE, six
// channels, the microphones then the reference: see device_cronos.go), so the canceller, the
// beamformer, the leveler and everything raw downstream read athena as they read crown.
//
// Alignment. The two streams run off the same AFE clocks, so they do not drift; what can differ is
// where each starts. Both are configured and prepared first and then started back to back, and what the
// reference has more than the microphones is dropped (startPair): a sound sits further into the longer
// stream, and a canceller can only remove an echo whose cause it has already seen. An overrun on either
// starts both over the same way. The two decimators
// delay by the same time (lib/audio), so they add nothing. `techo5 echo` reports the lag that is
// left.
const (
	athenaMicDevice   = 17
	athenaMicRate     = 96000
	athenaMicChannels = 4
	athenaMicBits     = 32

	athenaRefDevice   = 9
	athenaRefRate     = 96000
	athenaRefChannels = 2
	athenaRefBits     = 16

	// athenaMicFull is the microphones' full scale. hw:0,17 is S32_LE by name, but the AFE hands over
	// the converter's 24 bits sign-extended in the low three bytes, not left-aligned: on recordings of
	// the unit (2026-10-14) the largest sample was about 2^17.5 and the low byte was set in 99.6% of
	// samples, which a left-aligned 24-bit sample never does. Fire OS reads the same stream as "pcm8.24"
	// (asp.cfg). Read against 2^31, M5 to M7 heard everything 48 dB too quiet: a quiet room at -103 dBFS
	// rather than about -55, and a wake word that never fired. A sample past 24 bits saturates in
	// putS24.
	athenaMicFull = 1 << 23

	// 10 ms periods, and rings that fit what Amazon's driver set aside for each device. hw_params
	// advertises far more than that (16384 frames on hw:0,17) and does not check: asked for a ring
	// larger than its DMA block, the driver clears past the end of it in hw_params and the kernel
	// panics (M4 on the unit, 2026-10-14: a 61440-byte ring on hw:0,17, data abort in set_mem_block
	// 48 KB in, mtk_i2s2_adc2_pcm_hw_params). So the rings are sized here, never left to the driver:
	//   - hw:0,17: at most athenaMicRingMax. Three periods, 46080 bytes, 30 ms.
	//   - hw:0,9: 4 periods, as Fire OS has it, 15360 bytes: the size hw:0,16 opened cleanly with on
	//     the unit. The driver uses a preallocated block for it the same way (set_mem_block), whose
	//     size is not known, so the ring stays this small.
	athenaMicPeriod  = athenaMicRate / 100
	athenaMicPeriods = 3
	athenaRefPeriod  = athenaRefRate / 100
	athenaRefPeriods = 4

	// athenaMicRingMax is the microphone DMA block that is really there: the next device's block
	// starts 48 KB after hw:0,17's, and the fault came at exactly 48 KB.
	athenaMicRingMax = 48 << 10
	athenaRefRingMax = 15360

	// Decimator lengths in the ratio of the rates, so both delay by the same 1 ms.
	athenaMicTaps = 192
	athenaRefTaps = 192

	// athenaMicBoostDB is what Fire OS adds after the same conversion: "Athena AFE mic input (post
	// 96KHz to 16Khz SRC) levels is 5.89dB lower than Crown" (AFE.cfg, MicBoostdB). With it the room
	// reads at crown's level, which is what the leveler and the wake word were set against.
	athenaMicBoostDB = 5.89
)

// athenaControls are the converter's initial settings, as Fire OS's audio HAL writes them at start
// (vendor /etc/audio_device_tas5805m.xml), in its order: ch1/ch2 in the left and right slots of the
// first data line, ch3/ch4 the same on the second (GPIO1 as SDOUT2), digital volume at 0 dB (201),
// and dynamic range enhancement off. The analog gain, which the same file sets to 20 dB, is the
// daemon's own setting (athenaGain). Nothing here is the speaker's: Amazon's kernel driver sets the
// amplifier up itself.
//
// "ADC Reset A" is not a reset. Its handler in Amazon's driver (adc5140_reset_set) does nothing for 0
// and, for anything else, writes SLEEP_CFG (register 0x02) = 0x81: the internal regulator on and the
// converter out of sleep, then waits 10 ms. The chip comes out of its reset asleep, and nothing else in
// the driver wakes it, so without this write the microphones are never sampled. It always reads back
// "off". Its effect shows in the kernel log as two "adc5140_reset" lines.
var athenaControls = []athenaControl{
	{"ADC Reset A", 1},
	{"Ch1 Output A", 0},
	{"Ch1 Slot Offset A", 0},
	{"Ch2 Output A", 0},
	{"Ch2 Slot Offset A", 32},
	{"Ch3 Output A", 1},
	{"Ch3 Slot Offset A", 0},
	{"Ch4 Output A", 1},
	{"Ch4 Slot Offset A", 32},
	{"Enable Secondary Output A", 3},
	{"Ch1 Digital Capture Vol A", 201},
	{"Ch2 Digital Capture Vol A", 201},
	{"Ch3 Digital Capture Vol A", 201},
	{"Ch4 Digital Capture Vol A", 201},
	{"DRE Trigger Level A", 4},
	{"DRE Max Gain A", 11},
	{"Ch1 DRE Enable A", 0},
	{"Ch2 DRE Enable A", 0},
	{"Ch3 DRE Enable A", 0},
	{"Ch4 DRE Enable A", 0},
}

// athenaGainControl is the converter's analog gain, one control per microphone, in dB.
const athenaGainControl = "Ch%d Gain A"

// athenaKernel is what differs between the two kernels athena can run: Amazon's 4.4 (everything
// above) and TECHO5's mainline one (tools/linux/athena/kernel), whose machine driver is
// mt8183-athena. On mainline the converter is the upstream tlv320adcx140 driver, with its own control
// names; the mics come from the Capture_1 front end (UL1, the AFE's VUL12 in its 4-channel mode),
// hw:0,2: ch1/ch2 off the converter's first data line (I2S2_DI) and ch3/ch4 off its second
// (I2S2_DI2), which needs the kernel's AFE patch for the second data line (patches/patch-afe-di2.py
// there); the samples are 24-bit, left-aligned in 32. The reference is hw:0,1 "DL1_AWB_Record", as on
// Amazon's kernel: the AFE's AWB memory interface (UL2) recording what DL1 sends the amplifier's I2S1,
// through the interconnect switches athenaMainlineRefControls sets (the AFE's routes:
// tools/linux/athena's patches/patch-afe-awb-dl1.py). The speaker amplifier's own output reaches no pin
// the SoC reads, so this digital copy is the closest there is. So both kernels run alike: microphones
// and reference at 96 kHz on the same AFE clocks, decimated by filters of the same delay. A kernel
// without that device, or one where it does not open, keeps the microphones at 96 kHz and takes
// lib/echoref's software reference, as before the card had one.
type athenaKernel struct {
	micDevice   int
	micChannels int
	// micUse is how many of the stream's micChannels are microphones, the first ones; the rest are
	// left out of the frame. Zero: all of them.
	micUse int
	// micBits is the microphones' sample width: 32 (S32_LE) on athena, where zero means it, or 16
	// (S16_LE) for a codec that captures in that.
	micBits   int
	micFull   float32
	refDevice int // -1: none
	// refName is the reference's PCM id as the kernel lists it (/proc/asound), checked before it is
	// opened, so an older kernel's device at that number is never taken for it. Empty: not checked.
	refName string
	// refControls are written before the reference is opened; one that fails means no reference.
	refControls []athenaControl
	// streamRef are the channels of the microphone stream that carry the playback, where the card loops
	// it into the same capture (the Dot 5's UL9): read with the microphones, on their clock and at their
	// rate, so the two cannot drift apart. refControls route it there. Nil: no reference in the stream.
	streamRef []int
	controls  []athenaControl
	// before runs ahead of the capture opening, for a converter TECHO5 sets up itself, and heard is given
	// every block of the microphones as captured (the Smart Display's, ivy_adc.go). Nil: neither.
	before      func()
	heard       func(pcm []byte)
	gainControl string
	// softRef: without the card's reference, it is lib/echoref's, made from what the speaker sent.
	softRef bool
	// amazon: the PMIC microphone path and the converter's bias write (athena_bias.go), which
	// Amazon's drivers leave to userspace. The mainline driver powers the bias itself.
	amazon bool
	// micRates are the rates to open the microphones at, the first the card takes. Every athena
	// kernel opens them at 96 kHz, and the decimators in convert make the 16 kHz stream (lib/audio).
	micRates []int
	// refRate is the rate the reference is opened at; at Rate it is used as it comes.
	refRate int
	// boostDB is added to the microphones after conversion (athenaMicBoostDB on athena).
	boostDB float64
	// micPeriods and refPeriods are the rings' lengths in 10 ms periods; zero is athena's
	// (athenaMicPeriods, athenaRefPeriods), held to what Amazon's driver set aside.
	micPeriods, refPeriods int
}

type athenaControl = struct {
	name  string
	value uint32
}

var athenaAmazonKernel = athenaKernel{
	micDevice:   athenaMicDevice,
	micChannels: athenaMicChannels,
	micFull:     athenaMicFull,
	refDevice:   athenaRefDevice,
	controls:    athenaControls,
	gainControl: athenaGainControl,
	amazon:      true,
	micRates:    []int{athenaMicRate},
	refRate:     athenaRefRate,
	boostDB:     athenaMicBoostDB,
}

// athenaMainlineControls are the routes and settings the mainline card needs, as used on unit 1 on
// TECHO5's mainline kernel (2026-10-15): I2S2 in the AFE's low-jitter mode, the AFE interconnect from I2S2's four
// channels into UL1's, the converter's ASI channel enables, and digital volume at 0 dB (201). The
// converter's slots and second output are the machine driver's own. Without low-jitter mode the
// converter sees no valid clocks at 96 kHz (ASI_STS 0xff) and every sample is zero; the machine driver
// sets it at probe, and the write here is a second line of defense.
//
// Which physical microphone each channel is has not been checked yet (a tap test); the order here is
// the converter's.
var athenaMainlineControls = []athenaControl{
	{"I2S2_HD_Mux", 1},
	{"UL1_CH1 I2S2_CH1", 1},
	{"UL1_CH2 I2S2_CH2", 1},
	{"UL1_CH3 I2S2_CH3", 1},
	{"UL1_CH4 I2S2_CH4", 1},
	{"CH1_ASI_EN Switch", 1},
	{"CH2_ASI_EN Switch", 1},
	{"CH3_ASI_EN Switch", 1},
	{"CH4_ASI_EN Switch", 1},
	{"Digital CH1 Out Volume", 201},
	{"Digital CH2 Out Volume", 201},
	{"Digital CH3 Out Volume", 201},
	{"Digital CH4 Out Volume", 201},
}

// athenaMainlineRefControls are the AFE interconnect from DL1's two channels into UL2's (O05/O06 from
// I05/I06), the path DL1_AWB_Record records. The switches only take effect while DL1 plays (DAPM
// powers the path with the stream), so with nothing playing the reference reads zero.
var athenaMainlineRefControls = []athenaControl{
	{"UL2_CH1 DL1_CH1", 1},
	{"UL2_CH2 DL1_CH2", 1},
}

var athenaMainlineKernel = athenaKernel{
	micDevice:   2,
	micChannels: 4,
	micFull:     1 << 31,
	refDevice:   1,
	refName:     "DL1_AWB_Record",
	refControls: athenaMainlineRefControls,
	controls:    athenaMainlineControls,
	gainControl: "Analog CH%d Mic Gain Volume",
	softRef:     true,
	// Mainline allocates each ALSA DMA ring dynamically; protect both streams from
	// CPU scheduling stalls. Amazon's fixed DMA blocks keep their old 3/4 periods.
	micPeriods: 8,
	refPeriods: 8,
	// The microphones at 96 kHz, with the reference and without it: without it the software
	// reference is used, as before the card had one.
	micRates: []int{athenaMicRate},
	refRate:  athenaRefRate,
	boostDB:  athenaMicBoostDB,
}

// mics is how many of the microphone stream's channels go into the frame.
func (k *athenaKernel) mics() int {
	if k.micUse > 0 {
		return min(k.micUse, k.micChannels)
	}
	return k.micChannels
}

// athenaRunning is the kernel this unit is on; a workstation reads as Amazon's.
func athenaRunning() *athenaKernel {
	if boardKernel != nil {
		return boardKernel
	}
	if layout.AthenaMainline() {
		return &athenaMainlineKernel
	}
	return &athenaAmazonKernel
}

// athenaWrite sets one control, looked up by name alone: this card has controls that do things when
// read (a timestamp, a playback state), so nothing here walks the list. A control the unit does not
// have is said once and skipped.
func athenaWrite(m *alsa.Mixer, name string, v uint32) bool {
	c, err := m.Lookup(name)
	if err != nil {
		openLog.warn("athena: mixer control not on this unit", "control", name)
		return false
	}
	if err := m.Set(c, v); err != nil {
		openLog.error("athena: mixer write failed", "control", name, "err", err)
		return false
	}
	return true
}

// athenaGain sets the analog gain on every microphone, held to what the control allows.
func athenaGain(m *alsa.Mixer, db int) {
	k := athenaRunning()
	for ch := 1; ch <= k.mics(); ch++ {
		if !athenaGainWrite(m, fmt.Sprintf(k.gainControl, ch), db) {
			return
		}
	}
	slog.Info("microphone gain", "db", db)
}

// athenaGainWrite sets one gain control to db, held to what the control allows. A control the unit does
// not have is said and skipped (true); false is a write that failed, after which the caller stops.
func athenaGainWrite(m *alsa.Mixer, name string, db int) bool {
	c, err := m.Lookup(name)
	if err != nil {
		slog.Warn("athena: mixer control not on this unit", "control", name)
		return true
	}
	v := int64(db)
	if c.Max > c.Min {
		v = min(max(v, c.Min), c.Max)
	}
	if err := m.Set(c, uint32(v)); err != nil {
		slog.Error("setting the microphone gain failed", "control", name, "err", err)
		return false
	}
	return true
}

// athenaInit writes the kernel's controls before the converter is opened, as the HAL does.
func athenaInit(k *athenaKernel) {
	m, err := alsa.OpenMixer(Card)
	if err != nil {
		openLog.error("opening the mixer failed", "err", err)
		return
	}
	defer m.Close()
	failed := 0
	// The mute is read and the channels written as one, against athenaCodecCut: a mute from Home
	// Assistant that lands while the capture opens is either seen here or written after these writes,
	// never lost between the read and the write.
	athenaChannels.Lock()
	defer athenaChannels.Unlock()
	cut := privacy.SoftwareCut()
	here := privacy.MuteHeldHere()
	skipped := false
	for _, c := range k.controls {
		v := c.value
		if athenaChannelEnable(c.name) {
			var write bool
			if v, write = athenaChannelValue(c.value, cut, here); !write {
				skipped = true
				continue
			}
		}
		if !athenaWrite(m, c.name, v) {
			failed++
		}
	}
	slog.Info("athena: converter set up", "controls", len(k.controls), "failed", failed, "software_mute", cut)
	if skipped {
		if off, err := athenaCodecRead(); err == nil && off {
			openLog.warn("athena: the converter's channels are off; the daemon's mute holds them")
		}
	}
}

// athenaChannels is held while the converter's channel switches are decided and written, by the
// capture opening (athenaInit) and by the software mute (athenaCodecCut).
var athenaChannels sync.Mutex

// athenaChannelValue is what a channel enable gets when the capture opens, and whether it is written at
// all. The software mute's own switches: a microphone opened while it is on opens with its channels off,
// so not one frame of the room reaches the bus (privacy, platform_athena.go). Only the daemon, which
// holds the mute (privacy.MuteHeldHere), writes them at all. Any other process (the CLI's tools) has
// only its own copy of the mute, which means nothing: written from it, the switches could go on behind
// a software mute the daemon holds, or off under a daemon whose microphones are live, with nothing to
// say why. There they are left as they are (athenaInit warns when they are off).
func athenaChannelValue(want uint32, cut, here bool) (v uint32, write bool) {
	if !here {
		return 0, false
	}
	if cut {
		return 0, true
	}
	return want, true
}

// athenaChannelEnable is whether a control is one of the mainline converter's channel enables, which
// the software mute switches off.
//
// A board with several converters (the Echo Pop's two) names them with a prefix, "ADC0 CH1_ASI_EN
// Switch": the channel's own name, the last word before the suffix, is what has to start with CH.
func athenaChannelEnable(name string) bool {
	head, ok := strings.CutSuffix(name, "_ASI_EN Switch")
	if !ok {
		return false
	}
	if i := strings.LastIndexByte(head, ' '); i >= 0 {
		head = head[i+1:]
	}
	return strings.HasPrefix(head, "CH")
}

// athenaCodecCut switches the converter's microphone channels off (cut) or back on, under a running
// capture as well: every sample reads zero within a period, and the stream does not have to be opened
// again (measured on a unit, 2026-11-22). It is the software mute's hold on the hardware on TECHO5's
// mainline kernel, handed to privacy at start.
func athenaCodecCut(cut bool) error {
	athenaChannels.Lock()
	defer athenaChannels.Unlock()
	k := athenaRunning()
	m, err := alsa.OpenMixer(Card)
	if err != nil {
		return fmt.Errorf("athena: opening the mixer: %w", err)
	}
	defer m.Close()
	var v uint32
	if !cut {
		v = 1
	}
	failed := 0
	for _, c := range k.controls {
		if athenaChannelEnable(c.name) && !athenaWrite(m, c.name, v) {
			failed++
		}
	}
	if failed > 0 {
		return fmt.Errorf("athena: %d of the converter's channel switches did not take", failed)
	}
	return nil
}

// athenaCodecRead is whether the converter's microphone channels are off: every channel enable reads
// off. A channel left on is live, so one is enough to say not cut.
func athenaCodecRead() (bool, error) {
	k := athenaRunning()
	m, err := alsa.OpenMixer(Card)
	if err != nil {
		return false, fmt.Errorf("athena: opening the mixer: %w", err)
	}
	defer m.Close()
	for _, c := range k.controls {
		if !athenaChannelEnable(c.name) {
			continue
		}
		ctl, err := m.Lookup(c.name)
		if err != nil {
			return false, fmt.Errorf("athena: %s: %w", c.name, err)
		}
		v, err := m.Get(ctl)
		if err != nil {
			return false, err
		}
		if len(v) > 0 && v[0] != 0 {
			return false, nil
		}
	}
	return true, nil
}

func init() {
	if layout.AthenaMainline() {
		privacy.SetCodec(athenaCodecCut, athenaCodecRead)
	}
}

// pairedCapture is the two devices read as one.
type pairedCapture struct {
	mics *alsa.Capture
	// ref is nil when the reference could not be opened: the frame then carries silence there, which
	// the canceller reads as nothing playing, and everything else works.
	ref *alsa.Capture
	k   *athenaKernel
	// micRate is the rate the microphones were opened at (athenaKernel.micRates).
	micRate int

	micBuf, refBuf []byte
	micDec         []*audio.Decimator
	refDec         [athenaRefChannels]*audio.Decimator
	boost          float32
	meter          athenaMeter

	// inStream: the reference is the microphone stream's own streamRef channels, routed at open.
	inStream bool

	// The software reference (athenaKernel.softRef): clock stamps the microphones' frames, got
	// counts them since the stream started, and soft holds what Fill gave for the current read.
	clock        echoref.Clock
	got          uint64
	softL, softR []float32
	softOK       bool
}

// pairedHardRef is whether the paired capture last opened reads the card's own copy of what it plays: a
// reference device (DL1_AWB_Record) or the playback routed into the microphones' stream (streamRef). Not
// the software reference, and not a capture left with no reference at all. Where it holds, the
// reference carries whatever the card is sent, so a silent one is a silent speaker
// (boardReferenceFollows).
var pairedHardRef atomic.Bool

func openAthena() (capture, error) {
	k := athenaRunning()
	if k.before != nil {
		k.before()
	}
	athenaInit(k)

	// A reference in the microphone stream takes the place of a reference device; where its routes
	// cannot be set, the stream's channels carry nothing and the software reference stands in.
	inStream := len(k.streamRef) > 0 && athenaRefRoutes(k)
	var ref *alsa.Capture
	if !inStream {
		ref = openAthenaRef(k)
	}
	rates := k.micRates
	soft := ref == nil && !inStream && k.softRef
	pairedHardRef.Store(ref != nil || inStream)
	echoref.Use(soft)
	echoref.Rejoin()

	var mics *alsa.Capture
	var err error
	micRate := 0
	for _, rate := range rates {
		format := alsa.FormatS32_LE
		if k.bits() == 16 {
			format = alsa.FormatS16_LE
		}
		mics, err = alsa.OpenPrepared(Card, k.micDevice, alsa.Config{
			Channels:   k.micChannels,
			Rate:       rate,
			Format:     format,
			Bits:       k.bits(),
			PeriodSize: rate / 100,
			Periods:    periodsOr(k.micPeriods, athenaMicPeriods),
		})
		if err == nil {
			micRate = rate
			break
		}
		openLog.warn("athena: microphones refused a rate", "rate", rate, "err", err)
	}
	if err != nil {
		if ref != nil {
			_ = ref.Close()
		}
		return nil, err
	}

	c := newPairedCapture(mics, ref, micRate)
	c.inStream = inStream
	if err := c.start(); err != nil {
		_ = c.Close()
		return nil, err
	}
	// As Fire OS does once both streams run: the PMIC's microphone path, which is where the bias for
	// the analog microphones is read to come from (athena_bias.go).
	if k.amazon {
		athenaPmicMic(true)
		athenaADCBiasOn()
	}
	slog.Info("athena: capture open", "mics", fmt.Sprintf("hw:%d,%d", Card, k.micDevice),
		"channels", k.micChannels, "microphones", k.mics(), "rate", micRate, "reference", ref != nil || inStream, "ref_device", k.refDevice, "ref_in_stream", inStream,
		"software_reference", soft)
	return c, nil
}

// openAthenaRef opens the card's reference, prepared and not started, or says why there is none.
func openAthenaRef(k *athenaKernel) *alsa.Capture {
	if k.refDevice < 0 {
		return nil
	}
	if k.refName != "" && !athenaPCMIs(k.refDevice, k.refName) {
		slog.Info("athena: no reference device on this kernel", "device", k.refDevice, "want", k.refName)
		return nil
	}
	if !athenaRefRoutes(k) {
		return nil
	}
	ref, err := alsa.OpenPrepared(Card, k.refDevice, alsa.Config{
		Channels:   athenaRefChannels,
		Rate:       k.refRate,
		Format:     alsa.FormatS16_LE,
		Bits:       athenaRefBits,
		PeriodSize: k.refRate / 100,
		Periods:    periodsOr(k.refPeriods, athenaRefPeriods),
	})
	if err != nil {
		openLog.warn("athena: no playback reference", "device", k.refDevice, "err", err)
		return nil
	}
	return ref
}

// athenaRefRoutes writes the reference's routes (refControls), and is whether every one took.
func athenaRefRoutes(k *athenaKernel) bool {
	if len(k.refControls) == 0 {
		return true
	}
	m, err := alsa.OpenMixer(Card)
	if err != nil {
		openLog.warn("athena: no playback reference", "err", err)
		return false
	}
	ok := true
	for _, c := range k.refControls {
		ok = athenaWrite(m, c.name, c.value) && ok
	}
	_ = m.Close()
	if !ok {
		openLog.warn("athena: no playback reference, its routes could not be set")
	}
	return ok
}

// bits is the microphones' sample width.
func (k *athenaKernel) bits() int {
	if k.micBits > 0 {
		return k.micBits
	}
	return athenaMicBits
}

// periodsOr is n, or athena's own count where the kernel sets none.
func periodsOr(n, athena int) int {
	if n > 0 {
		return n
	}
	return athena
}

// athenaPCMIs is whether capture device dev of the card is the PCM named name: the kernel lists its
// id as the link's stream name, then the codec's DAI ("DL1_AWB_Record snd-soc-dummy-dai-1").
func athenaPCMIs(dev int, name string) bool {
	b, err := os.ReadFile(fmt.Sprintf("/proc/asound/card%d/pcm%dc/info", Card, dev))
	if err != nil {
		return false
	}
	return athenaInfoNames(string(b), name)
}

func athenaInfoNames(info, name string) bool {
	for line := range strings.SplitSeq(info, "\n") {
		if id, ok := strings.CutPrefix(line, "id: "); ok {
			return id == name || strings.HasPrefix(id, name+" ")
		}
	}
	return false
}

func newPairedCapture(mics, ref *alsa.Capture, micRate int) *pairedCapture {
	c := newPairedCaptureFor(athenaRunning(), micRate)
	c.mics, c.ref = mics, ref
	return c
}

// newPairedCaptureFor is a capture of kernel k's streams at micRate, its filters made, its devices not set.
func newPairedCaptureFor(k *athenaKernel, micRate int) *pairedCapture {
	c := &pairedCapture{k: k, micRate: micRate,
		boost: float32(math.Pow(10, k.boostDB/20)), clock: echoref.NewClock(Rate)}
	if micRate != Rate { // at Rate the converter has decimated already
		c.micDec = make([]*audio.Decimator, k.mics())
		for i := range c.micDec {
			c.micDec[i] = audio.NewDecimator(micRate/Rate, athenaMicTaps)
		}
	}
	refRate := k.refRate
	if len(k.streamRef) > 0 { // a reference in the microphone stream comes at the microphones' rate
		refRate = micRate
	}
	if refRate != Rate { // at Rate the reference is used as it comes
		for i := range c.refDec {
			c.refDec[i] = audio.NewDecimator(refRate/Rate, athenaRefTaps)
		}
	}
	return c
}

// start runs both streams, the reference first, and lines them up.
func (c *pairedCapture) start() error {
	if c.ref == nil {
		return c.mics.Start()
	}
	return startPair(c.ref, c.mics, c.k.refRate, c.micRate, c.ref.Config().PeriodSize*c.ref.Config().Periods)
}

// The two streams start with a call each, so a stall between them leaves the reference the longer one: the
// echo then comes that much earlier against it, for as long as the streams run, and the canceller reaches
// only back. On a 2019 Dot 3 the reference is 4 or 5 frames behind after most starts, and was 8 and 47 frames
// ahead after 2 of 40 (2026-12-28, techo5-dot#212). It is read off before anything is, and dropped.
const (
	pairLooks = 5    // readings of the two positions, the middle one taken
	pairSlack = 8000 // 1/pairSlack s ahead is left: the readings' own spread
	pairTries = 3    // starts, when a stream overruns while they are lined up
)

// pairStream is a capture as startPair uses it.
type pairStream interface {
	Start() error
	Rewind() error
	Delay() (int, error)
	Read([]byte) (int, error)
	FrameBytes() int
}

// startPair starts ref and mics and drops what ref is ahead by. ring is how many frames ref's holds. An overrun
// meanwhile restarts the one stream alone (alsa.Capture.Read), so both are started over, and the last time
// they run as they started: never lined up is better than not running. It never returns alsa.ErrOverrun.
func startPair(ref, mics pairStream, refRate, micRate, ring int) error {
	for try := 1; ; try++ {
		if err := ref.Start(); err != nil {
			return err
		}
		if err := mics.Start(); err != nil {
			return err
		}
		if try == pairTries {
			openLog.warn("athena: the two captures could not be lined up")
			return nil
		}
		ahead, ok := pairAhead(ref.Delay, mics.Delay, refRate, micRate)
		if !ok || ahead >= int64(ring)/2 { // a position no stream just started can be at
			slog.Debug("athena: where the two captures started could not be read", "ahead", ahead)
			return nil
		}
		if ahead <= int64(refRate/pairSlack) {
			return nil
		}
		err := readFull(ref, make([]byte, int(ahead)*ref.FrameBytes()))
		if err == nil {
			slog.Info("athena: the reference started ahead of the microphones, lined up", "frames", ahead, "rate", refRate)
			return nil
		}
		if !errors.Is(err, alsa.ErrOverrun) {
			return err
		}
		if err := ref.Rewind(); err != nil {
			return err
		}
		if err := mics.Rewind(); err != nil {
			return err
		}
	}
}

// pairAhead is how many of its own frames the reference has more than the microphones, from what each has
// captured and nobody has read yet. The reference is read on both sides of the microphones, which takes out
// the time between the calls.
func pairAhead(ref, mics func() (int, error), refRate, micRate int) (int64, bool) {
	var ahead []int64
	for range pairLooks {
		r1, err1 := ref()
		m, err2 := mics()
		r2, err3 := ref()
		if err1 != nil || err2 != nil || err3 != nil || r1 < 0 || m < 0 || r2 < 0 {
			return 0, false
		}
		ahead = append(ahead, (int64(r1)+int64(r2))/2-int64(m)*int64(refRate)/int64(micRate))
	}
	slices.Sort(ahead)
	return ahead[len(ahead)/2], true
}

// restart starts both over together after either lost audio, and start lines them up again.
func (c *pairedCapture) restart() error {
	if c.ref != nil {
		if err := c.ref.Rewind(); err != nil {
			return err
		}
	}
	if err := c.mics.Rewind(); err != nil {
		return err
	}
	for _, d := range c.micDec {
		d.Reset()
	}
	for _, d := range c.refDec {
		if d != nil {
			d.Reset()
		}
	}
	c.clock.Reset()
	c.got = 0
	echoref.Rejoin()
	if err := c.start(); err != nil {
		return err
	}
	// The driver's prepare rewrites PWR_CFG on every start.
	if c.k.amazon {
		athenaADCBiasOn()
	}
	return nil
}

// Read fills buf with whole 16 kHz frames in the 1st gen Show 8's layout. An overrun on either device
// starts both over and is reported as alsa.ErrOverrun, as a single device's is.
// Read preserves the existing stock 16 kHz interleaved S24_3LE contract.
func (c *pairedCapture) Read(buf []byte) (int, error) {
	n, _, err := c.ReadWithNative(buf, func() bool { return false }, nil)
	return n, err
}

// ReadWithNative invokes visit on original MIC and both REF L/R buffers BEFORE convert.
// Both slices are borrowed until the next Read; no buffer or channel samples are copied.
// The policy callback is evaluated exactly once AFTER both capture devices finish reading.
func (c *pairedCapture) ReadWithNative(buf []byte, policy func() bool, visit func(NativeBlock)) (int, bool, error) {
	micRead := func(b []byte) error { return readFull(c.mics, b) }
	var refRead func([]byte) error
	if c.ref != nil {
		refRead = func(b []byte) error { return readFull(c.ref, b) }
	}
	return c.readWithNative(buf, policy, visit, micRead, refRead, c.softFill)
}

// readWithNative accepts the stock read/fill operations explicitly so synthetic fixtures
// can exercise the actual boundary and conversion without opening an ALSA device.
func (c *pairedCapture) readWithNative(buf []byte, policy func() bool, visit func(NativeBlock),
	micRead, refRead func([]byte) error, fill func(int)) (int, bool, error) {
	frameBytes := Channels * Bits / 8
	frames := len(buf) / frameBytes
	if frames == 0 {
		return 0, false, fmt.Errorf("buffer smaller than one frame (%d bytes)", frameBytes)
	}

	micBytes := frames * (c.micRate / Rate) * c.k.micChannels * c.k.bits() / 8
	if len(c.micBuf) < micBytes {
		c.micBuf = make([]byte, micBytes)
	}
	mics := c.micBuf[:micBytes]
	if err := micRead(mics); err != nil {
		return 0, false, c.lost(err)
	}
	if c.k.heard != nil {
		c.k.heard(mics)
	}

	refBytes := frames * (c.k.refRate / Rate) * athenaRefChannels * athenaRefBits / 8
	var ref []byte
	if refRead != nil {
		if len(c.refBuf) < refBytes {
			c.refBuf = make([]byte, refBytes)
		}
		ref = c.refBuf[:refBytes]
		if err := refRead(ref); err != nil {
			return 0, false, c.lost(err)
		}
	}
	// The single SoftwareCut decision now sees the complete native capture block.
	cut := policy()
	if c.micRate > Rate {
		emitRaw(RawBlock{PCM: mics, Rate: c.micRate, Channels: c.k.micChannels, Mics: c.k.mics(),
			Width: c.k.bits() / 8, Full: c.k.micFull, Cut: cut})
	}
	if cut || visit != nil {
		shift := uint8(0)
		if c.k.micFull == 1<<31 {
			shift = 8
		} // mainline S32 high-aligned signed24
		native := nativeInterleaved(mics, uint32(c.micRate), asp.FormatS32, 24, shift, c.k.micChannels, 0)
		if ref != nil {
			r := nativeInterleaved(ref, uint32(c.k.refRate), asp.FormatS16, 16, 0, 0, athenaRefChannels)
			r.Geometry.Buffers[0].Offset = uint32(len(mics))
			r.Geometry.Buffers[0].FirstChannel = uint16(len(native.Geometry.Channels))
			for i := range r.Geometry.Channels {
				r.Geometry.Channels[i].BufferIndex = 1
			}
			native.Buffers = append(native.Buffers, ref)
			native.Geometry.Buffers = append(native.Geometry.Buffers, r.Geometry.Buffers[0])
			native.Geometry.Channels = append(native.Geometry.Channels, r.Geometry.Channels...)
		}
		if cut {
			zeroNative(native)
		}
		if visit != nil {
			visit(native)
		}
	}
	if ref == nil && !c.inStream && c.k.softRef {
		fill(frames)
	}
	c.convert(buf[:frames*frameBytes], mics, ref)
	// Software reference is generated by stock conversion and has no hardware input.
	// It must obey the SAME cut that already muted native hardware samples.
	if cut {
		clear(buf[:frames*frameBytes])
	}
	c.got += uint64(frames)
	c.meter.frames += frames
	c.meter.report()
	return frames * frameBytes, cut, nil
}

// micDelay is the microphones' decimator delay: a frame out of it is the input from this far back.
// Nothing at Rate, where the converter decimates (its own filter's delay is not counted: `techo5 echo`
// reports the lag that is left).
func (c *pairedCapture) micDelay() time.Duration {
	if c.micDec == nil {
		return 0
	}
	return time.Duration((athenaMicTaps - 1) * int64(time.Second) / 2 / int64(c.micRate))
}

// softFill stamps the read just made, from the capture's own delay, and takes the reference for it.
// A read the delay cannot be had for carries silence, as a missing reference does.
func (c *pairedCapture) softFill(frames int) {
	if len(c.softL) < frames {
		c.softL, c.softR = make([]float32, frames), make([]float32, frames)
	}
	c.softL, c.softR = c.softL[:frames], c.softR[:frames]
	c.softOK = false
	d, err := c.mics.Delay()
	if err != nil || d < 0 {
		return
	}
	// The last frame read was recorded d input frames ago, and the decimator holds it back further.
	last := time.Now().Add(-time.Duration(d)*time.Second/time.Duration(c.micRate) - c.micDelay())
	c.clock.Mark(c.got+uint64(frames)-1, last)
	c.softOK = echoref.Fill(c.softL, c.softR, c.clock.At(c.got))
}

// lost handles a read that failed: an overrun starts both over, anything else is the caller's.
func (c *pairedCapture) lost(err error) error {
	if !errors.Is(err, alsa.ErrOverrun) {
		return err
	}
	if rerr := c.restart(); rerr != nil {
		return fmt.Errorf("mic: starting the capture over: %v", rerr) // %v: never taken for an overrun got over
	}
	return alsa.ErrOverrun
}

// convert decimates what Read gathered, mics and ref (nil without a reference), into out. The sizes
// agree: every output frame is a whole number of input frames on each.
func (c *pairedCapture) convert(out, mics, ref []byte) {
	frameBytes := Channels * Bits / 8
	frames := len(out) / frameBytes

	f := 0
	width := c.k.bits() / 8
	step := c.k.micChannels * width
	sample := func(b []byte) float32 {
		if width == 2 {
			return float32(int16(binary.LittleEndian.Uint16(b)))
		}
		return float32(int32(binary.LittleEndian.Uint32(b)))
	}
	if c.micDec == nil { // the converter's own 16 kHz: a frame in is a frame out
		for at := 0; at+step <= len(mics) && f < frames; at, f = at+step, f+1 {
			for ch := range c.k.mics() {
				y := sample(mics[at+width*ch:]) / c.k.micFull * c.boost
				putS24(out[f*frameBytes+3*ch:], y)
				c.meter.mic[ch] += float64(y) * float64(y)
				c.meter.micPeak[ch] = max(c.meter.micPeak[ch], abs32(y))
			}
		}
	}
	for at := 0; c.micDec != nil && at+step <= len(mics) && f < frames; at += step {
		var ready bool
		for ch, d := range c.micDec {
			x := sample(mics[at+width*ch:]) / c.k.micFull
			y, ok := d.Push(x * c.boost)
			if ok {
				putS24(out[f*frameBytes+3*ch:], y)
				c.meter.mic[ch] += float64(y) * float64(y)
				c.meter.micPeak[ch] = max(c.meter.micPeak[ch], abs32(y))
			}
			ready = ok
		}
		if ready {
			f++
		}
	}

	if c.inStream {
		c.convertStreamRef(out, mics)
		return
	}
	if ref == nil && c.softOK {
		for f := range min(frames, len(c.softL)) {
			putRef(out[f*frameBytes:], c.softL[f], c.softR[f], &c.meter.ref)
		}
		return
	}
	if ref == nil {
		for f := range frames {
			clear(out[f*frameBytes+3*RefFirst : f*frameBytes+3*(RefFirst+Refs)])
		}
		return
	}
	f = 0
	for at := 0; at+athenaRefChannels*2 <= len(ref) && f < frames; at += athenaRefChannels * 2 {
		var ys [athenaRefChannels]float32
		var ready bool
		for ch, d := range c.refDec {
			x := float32(int16(binary.LittleEndian.Uint16(ref[at+2*ch:]))) / (1 << 15)
			if d == nil { // a reference at Rate: a frame in is a frame out
				ys[ch], ready = x, true
				continue
			}
			ys[ch], ready = d.Push(x)
		}
		if ready {
			putRef(out[f*frameBytes:], ys[0], ys[1], &c.meter.ref)
			f++
		}
	}
}

// convertStreamRef takes the reference out of the microphone stream's streamRef channels, through the
// same decimation as the microphones (athenaRefTaps is athenaMicTaps), so a sample of the reference and
// a sample of the microphones out of it were recorded together. The channels are read at the
// microphones' full scale and without their boost: the loopback is the digital stream, not a microphone.
func (c *pairedCapture) convertStreamRef(out, mics []byte) {
	frameBytes := Channels * Bits / 8
	frames := len(out) / frameBytes
	width := c.k.bits() / 8
	step := c.k.micChannels * width
	sample := func(b []byte) float32 {
		if width == 2 {
			return float32(int16(binary.LittleEndian.Uint16(b))) / c.k.micFull
		}
		return float32(int32(binary.LittleEndian.Uint32(b))) / c.k.micFull
	}
	f := 0
	for at := 0; at+step <= len(mics) && f < frames; at += step {
		var ys [athenaRefChannels]float32
		var ready bool
		for i := range athenaRefChannels {
			ch := c.k.streamRef[min(i, len(c.k.streamRef)-1)]
			x := sample(mics[at+width*ch:])
			if d := c.refDec[i]; d != nil {
				ys[i], ready = d.Push(x)
			} else {
				ys[i], ready = x, true
			}
		}
		if ready {
			putRef(out[f*frameBytes:], ys[0], ys[1], &c.meter.ref)
			f++
		}
	}
}

// putRef writes one frame's playback reference: the first channel, the one the echo canceller reads
// (referenceInto), is the mix of the two, and the second is the second as it was played. In mono the
// two are the same and the mix is the first exactly; with the speakers in stereo, a sound mostly on
// one of them is in the reference either way.
func putRef(frame []byte, a, b float32, meter *[athenaRefChannels]float64) {
	meter[0] += float64(a) * float64(a)
	meter[1] += float64(b) * float64(b)
	putS24(frame[3*RefFirst:], (a+b)/2)
	putS24(frame[3*(RefFirst+1):], b)
}

// readFull reads until buf is full: a read the runtime's signals cut short is carried on.
func readFull(pcm interface{ Read([]byte) (int, error) }, buf []byte) error {
	for got := 0; got < len(buf); {
		n, err := pcm.Read(buf[got:])
		if err != nil {
			return err
		}
		if n == 0 {
			return errors.New("mic: the capture device returned nothing")
		}
		got += n
	}
	return nil
}

// Close lets both devices go.
func (c *pairedCapture) Close() error {
	if c.k.amazon {
		athenaPmicMic(false)
	}
	var err error
	if c.ref != nil {
		err = c.ref.Close()
	}
	if merr := c.mics.Close(); merr != nil {
		err = merr
	}
	return err
}

// athenaMeter is what the microphones and the reference measure, said in the log every
// athenaMeterEvery of capture: per microphone the RMS and the peak, and the reference's RMS, in dBFS
// after the boost, as the rest of the daemon hears them. For bring-up: it is how a wake word that
// did not fire is told apart from microphones that heard nothing.
//
// Only the first of a capture is said at info, which answers whether the microphones hear anything;
// the rest are debug. At info every ten seconds they were most of the log, and pushed out of the
// rotated file everything else a report would need (#653).
type athenaMeter struct {
	mic     [maxMics]float64
	micPeak [maxMics]float32
	ref     [athenaRefChannels]float64
	frames  int
	told    bool
}

const athenaMeterEvery = 10 * Rate

func (m *athenaMeter) report() {
	if m.frames < athenaMeterEvery {
		return
	}
	n := float64(m.frames)
	db := func(v float64) float64 {
		if v <= 1e-15 {
			return -150
		}
		return math.Round(10*math.Log10(v)*10) / 10
	}
	var rms, peak [maxMics]float64
	for i := range rms {
		rms[i] = db(m.mic[i] / n)
		peak[i] = db(float64(m.micPeak[i]) * float64(m.micPeak[i]))
	}
	var ref [athenaRefChannels]float64
	for i := range ref {
		ref[i] = db(m.ref[i] / n)
	}
	level := slog.LevelDebug
	if !m.told {
		level = slog.LevelInfo
	}
	slog.Log(context.Background(), level, "athena: capture levels", "mic_rms_dbfs", rms, "mic_peak_dbfs", peak,
		"ref_rms_dbfs", ref, "seconds", m.frames/Rate)
	*m = athenaMeter{told: true}
}

func abs32(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}
