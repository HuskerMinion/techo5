//go:build dot && cannoli && laser

package mic

import (
	"fmt"

	"github.com/HuskerMinion/techo5/echod/internal/lib/alsa"
)

// The Echo 4th gen (laser) capture path: six far-field microphones across two TI TLV320ADC5140
// converters on the HiFi DSP's i2c bus (codec A at 2-004c, codec B at 2-004e; the slot-B boot starts the
// DSP so the bus is there). The AFE reads both on eTDM1 as one TDM frame at 96 kHz, 32 bits; each
// converter places its channels on the frame by its "Chn Slot Offset A/B" controls. eTDM1's static tap
// is capture device 8 (UL8) on mt-snd-card, read straight, without the AFE interconnect: unlike the Echo
// Dot 4/5 (device_cannoli.go), whose UL9 the interconnect fills from eTDM1, laser's UL9 is the DSP's
// processed path and errors (TICK_TIME) without the full GASRC/VA pipeline running, so TECHO5 taps
// eTDM1 raw on UL8 instead.
//
// Slot map set in laserControls (read on one unit, 2026-12-20, slot-B Linux): codec A Ch1-3 on slots
// 0,1,2 and codec B Ch1-3 on slots 3,4,5 put the six microphones on UL8 channels 0..5; codec A Ch4 and
// codec B Ch4 are the 3.5 mm aux line-in (left and right), parked on slots 6/7 off the microphone slots
// and left unread. ADC Reset A/B is written 1 first, as Fire OS's mixer_paths.xml does, then the layout.
// UL8 carries no playback loopback, so the reference is the software one (lib/echoref, softRef), not a
// loopback in the stream as on the Dot 5. Fire OS hands eTDM1 to the DSP and scatters the slots
// (A 0,1,2,34 and B 3,32,33,35) for its channel-merge; opening UL8 while that runs is only safe on
// TECHO5's boot, where nothing else holds the converters.
//
// Which slot is which microphone on the sphere is not measured yet (geometry_laser.go, CenterMic).
const (
	Channels      = 8 // the six microphones, then two software-reference channels
	CaptureDevice = laserMicDevice

	Mics     = 6
	RefFirst = 6
	Refs     = 2

	maxMics = 6

	// CenterMic: the sphere rings its top with six microphones and none in the middle; ch0 stands in
	// until the array is measured (geometry_laser.go, `echod tools echo`).
	CenterMic = 0

	// CancelOnMix runs the canceller on the chosen mix, so Microphone mixing decides what the wake word
	// hears over music: Center mic is CenterMic alone, All microphones (config.DefaultMixing) the
	// average of the six.
	CancelOnMix = true

	laserMicDevice = 8 // UL8, eTDM1's static capture tap
	// laserMicChannels is the full eTDM1 frame width, 8. eTDM1-in is a FIXED 8-slot, 32-bit DSP_A frame
	// (the DT pins it), so the capture MUST be opened at 8 channels: asking for 6 does not narrow the
	// DMA, it misaligns it (every other slot lands in the wrong channel -> alternating full-scale
	// garbage, measured 2026-12-20). The stream is therefore 8 wide and micUse (Mics=6) takes the first
	// six -- slots 0..5, the microphones; the two aux slots (6,7) are opened but left out of the frame.
	laserMicChannels = 8
	laserMicRate     = 96000
)

// boardReferenceFollows reports whether a silent reference means a silent speaker (pairedHardRef). On
// laser it is in practice always false: UL8 is eTDM1 alone with no playback loopback, so the reference
// is the software one (openAthena sets softRef) and pairedHardRef never holds. It still reads the flag,
// not a constant, so that if a hardware reference is ever wired it is reflected at once.
func boardReferenceFollows() bool { return pairedHardRef.Load() }

// adcs is empty: the TLV320ADC5140's gain is setBoardGain's, not gain.go's older TLV320ADC3101 routes.
var adcs []string

// laserControls wake both converters and lay their channels out contiguously on eTDM1: codec A Ch1-3 on
// slots 0-2 and codec B Ch1-3 on slots 3-5 are the six microphones (UL8 ch0..5); codec A/B Ch4 are the
// aux line-in, parked on slots 6/7 (the register values 34/35 land there) off the microphone slots.
// ADC Reset is written 1 first, as Fire OS does, then the layout. Codec B's analog gain is set here
// because athena's gainControl ("Chn Gain A", athenaGain) reaches only codec A's microphones.
var laserControls = []athenaControl{
	{"ADC Reset A", 1},
	{"ADC Reset B", 1},
	{"Ch1 Slot Offset A", 0},
	{"Ch2 Slot Offset A", 1},
	{"Ch3 Slot Offset A", 2},
	{"Ch4 Slot Offset A", 34}, // aux left, off the microphone slots
	{"Ch1 Slot Offset B", 3},
	{"Ch2 Slot Offset B", 32},
	{"Ch3 Slot Offset B", 33},
	{"Ch4 Slot Offset B", 35}, // aux right, off the microphone slots
	{"Ch1 Gain B", 24},
	{"Ch2 Gain B", 24},
	{"Ch3 Gain B", 24},
	{"Ch1 Digital Capture Vol A", 201},
	{"Ch2 Digital Capture Vol A", 201},
	{"Ch3 Digital Capture Vol A", 201},
	{"Ch1 Digital Capture Vol B", 201},
	{"Ch2 Digital Capture Vol B", 201},
	{"Ch3 Digital Capture Vol B", 201},
}

// laserKernel captures UL8's full 8-slot frame (micChannels) and uses the first Mics of it (micUse);
// the software reference is carried in the two output channels after the microphones (RefFirst, Refs):
// there is no loopback device or in-stream reference to open (refDevice -1, streamRef nil), so softRef
// holds throughout.
var laserKernel = athenaKernel{
	micDevice:   laserMicDevice,
	micChannels: laserMicChannels,
	micUse:      Mics,
	micFull:     1 << 31,
	refDevice:   -1,
	streamRef:   nil,
	refControls: nil,
	softRef:     true,
	controls:    laserControls,
	// The converter's analog gain on Amazon's TLV320ADC5140 driver: "Chn Gain A", codec A's three
	// microphones. Codec B's three are set once in laserControls (athenaGain cannot reach them).
	gainControl: athenaGainControl,
	micRates:    []int{laserMicRate},
	refRate:     Rate,
	// 80 ms rings, as the Dot 3's: the AFE's ring sizes here are not known.
	micPeriods: 8,
	refPeriods: 8,
}

// boardKernel is laser's capture, which athenaRunning hands the paired capture.
var boardKernel = &laserKernel

// MediaService is the init service that holds the capture on Fire OS: Amazon's mixer daemon.
const MediaService = "mixer"

// VendorBeamformer is off: no vendor beamformer coefficients are read for this array.
const VendorBeamformer = false

// vendorBeamformerSkipped is false: this board was never offered it.
const vendorBeamformerSkipped = false

// setBoardGain sets every microphone's analog gain in dB (ak5704_cannoli.go is the Dot 4/5's; laser has
// no AK5704). athenaGain's gainControl ("Chn Gain A") reaches only codec A's three microphones, so codec
// B's three are set here too, to the same value, to keep the six matched for the array.
func setBoardGain(m *alsa.Mixer, db int) bool {
	athenaGain(m, db)
	for ch := 1; ch <= 3; ch++ {
		athenaGainWrite(m, fmt.Sprintf("Ch%d Gain B", ch), db)
	}
	return true
}

// resetsOnMute is false until the mute latch has been tried with the capture open.
func resetsOnMute() bool { return false }

// openDevice is the paired capture on the speaker's card.
func openDevice() (capture, error) { return openAthena() }
