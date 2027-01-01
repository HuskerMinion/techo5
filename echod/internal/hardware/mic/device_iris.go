//go:build dot && iris

package mic

import (
	"encoding/binary"
	"fmt"

	"github.com/HuskerMinion/techo5/echod/internal/lib/alsa"
)

// The Lenovo Smart Clock Essential with Alexa (CD-4N342Y, "Iris"): an Amlogic AXG (A113X) Buildroot
// device with two PDM microphones on hw:0,1. The PDM codec accepts S16_LE, S24_LE or S32_LE, 1–16
// channels, 8–96 kHz. We open it at S32_LE, 4 channels, 16 kHz. ch0 and ch1 are the
// microphones; ch2 and ch3 have none on them, and read as saturated. There is no hardware loopback, and
// ch2 and ch3 are where the rest of the pipeline looks for one, so silence is put there: the echo canceller
// sits idle, rather than work against two empty channels. The 32-bit samples carry 24 bits of data in the lower
// three bytes, repacked into S24_3LE as an Echo Dot's are.
const (
	Channels      = Mics + Refs
	CaptureDevice = 1 // hw:0,1 PDM capture

	Mics    = 2
	maxMics = 2

	// The loopback's place in the frame, silent here (irisRepack).
	RefFirst = 2
	Refs     = 2

	CenterMic   = 0
	CancelOnMix = false

	irisCaptureRate     = 16000
	irisCaptureChannels = 4
	irisCaptureBits     = 32
)

func boardReferenceFollows() bool { return false }

// No ADC routing controls on the AXG PDM — the PDM codec has no TLV320-style mixer.
var adcs []string

// MediaService is the init service that holds the capture device on a fresh boot.
const MediaService = "S48avs"

const VendorBeamformer = false
const vendorBeamformerSkipped = false

func resetsOnMute() bool { return false }

func setBoardGain(*alsa.Mixer, int) bool { return false }

// openDevice opens the PDM capture at S32_LE and wraps it to deliver S24_3LE frames.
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
	return &irisCapture{pcm: pcm}, nil
}

// irisCapture wraps an S32_LE ALSA stream and repacks each read into S24_3LE (irisRepack): of the
// microphones' 4-byte samples, the lower 3 bytes (little-endian: bytes 0, 1, 2) are kept and byte 3 (the sign extension)
// is dropped. The caller's buffer is sized for S24_3LE (Channels * 3 bytes per frame).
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

// irisRepack packs each captured S32_LE frame into out as S24_3LE, the microphones as they are and silence
// for the loopback, and is how many bytes that made.
func irisRepack(out, in []byte) int {
	const frameBytes = irisCaptureChannels * 4
	dst := 0
	for f := range len(in) / frameBytes {
		for ch := range Mics {
			src := f*frameBytes + ch*4
			// AXG PDM: 24-bit data in the lower 3 bytes of a 32-bit LE word,
			// same layout as athena's TLV320ADC5140.
			v := int32(binary.LittleEndian.Uint32(in[src:]))
			// Clamp to 24-bit range and pack as S24_3LE.
			if v > 1<<23-1 {
				v = 1<<23 - 1
			} else if v < -1<<23 {
				v = -1 << 23
			}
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
