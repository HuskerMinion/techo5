//go:build dot && iris

package mic

import (
	"encoding/binary"
	"fmt"
	"log/slog"
	"math"
	"sync/atomic"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/alsa"
	"github.com/HuskerMinion/techo5/echod/internal/lib/echoref"
)

// The Lenovo Smart Clock Essential with Alexa (CD-4N342Y, "Iris"): an Amlogic AXG (A113X) Buildroot
// device with two PDM microphones on hw:0,1. The PDM codec accepts S16_LE, S24_LE or S32_LE, 1–16
// channels, 8–96 kHz. We open it at S32_LE, 4 channels, 16 kHz. ch0 and ch1 are the
// microphones; ch2 and ch3 have none on them, and read as saturated. They are where the rest of the pipeline
// looks for the loopback, and get the software reference (lib/echoref) instead.
//
// The card has a loopback of its own, hw:0,2, which Lenovo's system records: the microphones and what the
// speaker is sent, in step. At 16 kHz that is every third sample of it, unfiltered, so all between 8 and
// 24 kHz folds back under 8 (a 10 kHz tone reads 6 kHz), and at 48 kHz its channels come out mixed up.
// Measured on a unit with noise, a 64 ms filter fitted to the loopback takes 13 dB off the echo, 7 to 10 of it
// from 1.2 to 4 kHz where a wake word is heard; one fitted to the same sound filtered first takes 23 dB off,
// 23 to 25 there. The microphones and the speaker share a clock: the echo stayed on the same sample.
//
// The samples fill all 32 bits (the same capture at S16_LE reads 1/65536 of it), and are brought up (irisGain)
// and repacked into S24_3LE as an Echo Dot's are.
const (
	Channels      = Mics + Refs
	CaptureDevice = 1 // hw:0,1 PDM capture

	Mics    = 2
	maxMics = 2

	// The loopback's place in the frame, silent from the card (irisRepack) and filled by softRefCapture.
	RefFirst = 2
	Refs     = 2

	// CancelOnMix: the canceller runs on the two microphones' average, which the filter fits as well as one,
	// and which is what is heard while nothing plays.
	CenterMic   = 0
	CancelOnMix = true

	irisCaptureRate     = 16000
	irisCaptureChannels = 4
	irisCaptureBits     = 32

	// irisGainDB is how far the samples are brought up at the default microphone gain. The microphones have no
	// converter with a gain of its own, and a quiet room reads -79 dBFS, where the other boards' reads -51 to
	// -65. But the speaker is close: what it plays comes back 4 dB over what it was sent, and music at a middle
	// volume peaks at about -15. 12 dB is what that leaves room for.
	irisGainDB = 12
)

// irisGain is the microphone gain setting, as what a 32-bit sample is multiplied by for a 24-bit one, in
// 1/2^24. The samples have the bits to spare, so nothing is lost by doing it here.
var irisGain atomic.Int64

func init() { setIrisGain(config.DefaultMicGain) }

func setIrisGain(db int) {
	irisGain.Store(int64(math.Round(math.Pow(10, float64(db-config.DefaultMicGain+irisGainDB)/20) * (1 << 16))))
}

func boardReferenceFollows() bool { return false }

// No ADC routing controls on the AXG PDM — the PDM codec has no TLV320-style mixer.
var adcs []string

// MediaService is the init service that holds the capture device on a fresh boot.
const MediaService = "S48avs"

const VendorBeamformer = false
const vendorBeamformerSkipped = false

func resetsOnMute() bool { return false }

func setBoardGain(_ *alsa.Mixer, db int) bool {
	setIrisGain(db)
	slog.Info("microphone gain", "db", db)
	return true
}

// openDevice opens the PDM capture at S32_LE and wraps it to deliver S24_3LE frames, with the software
// reference where the loopback goes.
func openDevice() (capture, error) {
	cfg := alsa.Config{
		Channels:   irisCaptureChannels,
		Rate:       irisCaptureRate,
		Format:     alsa.FormatS32_LE,
		Bits:       irisCaptureBits,
		PeriodSize: FrameSamples,
		Periods:    32,
	}
	pcm, err := alsa.Open(Card, CaptureDevice, cfg)
	if err != nil {
		return nil, fmt.Errorf("iris: opening PDM capture: %w", err)
	}
	echoref.Use(true)
	echoref.Rejoin()
	return &softRefCapture{delayedCapture: &irisCapture{pcm: pcm}, clock: echoref.NewClock(Rate)}, nil
}

// irisCapture wraps an S32_LE ALSA stream and repacks each read into S24_3LE (irisRepack). The caller's buffer is sized for S24_3LE (Channels * 3 bytes per frame).
type irisCapture struct {
	pcm *alsa.Capture
	buf []byte // scratch for the wider S32_LE read
}

func (c *irisCapture) Read(out []byte) (int, error) {
	// out is sized for S24_3LE: Channels * 3 bytes per frame.
	// The card's frame is all its channels at 4 bytes each.
	s24FrameBytes := Channels * 3
	s32FrameBytes := irisCaptureChannels * 4
	frames := len(out) / s24FrameBytes

	need := frames * s32FrameBytes
	if len(c.buf) < need {
		c.buf = make([]byte, need)
	}

	n, err := c.pcm.Read(c.buf[:need])
	if err != nil {
		return 0, err
	}

	return irisRepack(out, c.buf[:n]), nil
}

// irisRepack packs each captured S32_LE frame into out as S24_3LE, the microphones at irisGain and silence
// for the loopback, and is how many bytes that made.
func irisRepack(out, in []byte) int {
	gain := irisGain.Load()
	const frameBytes = irisCaptureChannels * 4
	dst := 0
	for f := range len(in) / frameBytes {
		for ch := range Mics {
			src := f*frameBytes + ch*4
			v := int64(int32(binary.LittleEndian.Uint32(in[src:]))) * gain >> 24
			v = min(max(v, -1<<23), 1<<23-1)
			out[dst] = byte(v)
			out[dst+1] = byte(v >> 8)
			out[dst+2] = byte(v >> 16)
			dst += 3
		}
		clear(out[dst : dst+Refs*3])
		dst += Refs * 3
	}
	return dst
}

// Delay is how many frames the card has captured that have not been read yet.
func (c *irisCapture) Delay() (int, error) { return c.pcm.Delay() }

func (c *irisCapture) Close() error {
	return c.pcm.Close()
}

func (c *irisCapture) Config() alsa.Config {
	return alsa.Config{
		Channels: Channels,
		Rate:     Rate,
		Format:   alsa.FormatS24_3LE,
		Bits:     Bits,
	}
}
