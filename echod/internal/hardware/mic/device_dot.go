//go:build dot && !donut && !cannoli && !lidar && !iris && !octave

package mic

import (
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/alsa"
	"github.com/HuskerMinion/techo5/echod/internal/lib/echoref"
)

// The Echo Dot 2 (biscuit) capture codec accepts one format only: 16 kHz, S24_3LE, 9 channels. The
// Echo 2nd gen (radar) has the same converters on the same device, and the same seven microphones
// and two loopback channels (read on a unit 2026-10-16).
const (
	Channels      = 9
	CaptureDevice = 24

	// Mics is how many of the nine channels are microphones. ch7 and ch8 are the playback loopback.
	Mics = 7

	// maxMics is the largest Mics this build has to hold, so the beamformer can size its
	// arrays at compile time. One device per build here, so it is Mics itself.
	maxMics = 7

	// RefFirst is the first loopback channel and Refs how many follow it, left then right.
	RefFirst = 7
	Refs     = 2

	// CenterMic is the middle microphone: no arrival delay relative to the array, and usable with no
	// beamformer at all.
	CenterMic = 6

	// CancelOnMix runs the echo canceller on the mix rather than the center microphone. Measured on a
	// Dot (techo5-dot docs/microphones.md, 2026-09-15): the average of seven with one canceller heard
	// speech over music 5.4 dB better than the canceled center microphone, at the same cost.
	CancelOnMix = true
)

// boardReferenceFollows reports whether a silent reference means a silent speaker here
// (Source.ReferenceFollowsSpeaker). On the Echo Dot 2 it does: ch7 and ch8 are the card's digital
// loopback of what it plays, ahead of the codec's analog gain, in the same frame as the microphones, and
// a call at volume 0 leaves it silent and the canceller idle (the log in #948). Not on the Echo 2nd gen:
// its reference is the software one (softref_radar.go), which carries silence whenever a read cannot be
// placed in time (softRefCapture.Read) or the speaker's stamps have gone stale, playing or not, and its
// own loopback has the room in it and is never silent. Nor wherever else the software reference is in
// use.
func boardReferenceFollows() bool { return !layout.Radar() && !echoref.InUse() }

// adcs are the four converters the seven microphones arrive on.
var adcs = []string{"A", "B", "C", "D"}

// MediaService is the init service that holds the capture device on a fresh boot.
const MediaService = "media"

// VendorBeamformer offers the vendor's own beamformer when its coefficients are on the vendor
// partition. Both boards here have a set lib/subband reads, the Echo 2nd gen under another name
// than the Dot 2's; which set a unit gets is decided by its files.
const VendorBeamformer = true

// vendorBeamformerSkipped is false: neither board here goes without it.
const vendorBeamformerSkipped = false

// resetsOnMute is false: the mute here leaves the converter alone.
func resetsOnMute() bool { return false }

// openDevice is the one capture device, which carries the loopback beside the microphones; on the Echo
// 2nd gen the software reference takes the loopback's place (softref_radar.go).
func openDevice() (capture, error) {
	c, err := openPlain()
	if err != nil {
		return nil, err
	}
	return withSoftRef(c), nil
}

// setBoardGain is false: the gain is the converters' own PGA controls (applyGain).
func setBoardGain(*alsa.Mixer, int) bool { return false }
