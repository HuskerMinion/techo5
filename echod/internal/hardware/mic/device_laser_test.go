//go:build dot && cannoli && brownie && laser

package mic

import (
	"slices"
	"testing"
)

// The Echo 4th gen's capture is UL9 eight wide at 96 kHz: six microphones, then DLM's slots as the
// reference (the left tweeter's and the woofer's, the right tweeter's), with both converters on Fire OS's slots and eTDM1's six slots routed one to one.
func TestLaserCapture(t *testing.T) {
	k := boardKernel
	if k != &laserKernel {
		t.Fatal("the board's capture is not laserKernel")
	}
	if k.micDevice != 9 || k.micChannels != 8 || k.mics() != 6 || k.micRates[0] != 96000 || k.micBits != 0 {
		t.Errorf("not UL9 at 96 kHz, 8 channels, 6 mics, S32: %d %d %d %v %d", k.micDevice, k.micChannels,
			k.mics(), k.micRates, k.micBits)
	}
	if Channels != Mics+Refs || RefFirst != Mics || Mics > maxMics {
		t.Errorf("frame: %d channels, %d mics, refs from %d", Channels, Mics, RefFirst)
	}
	if len(k.streamRef) != 2 || k.streamRef[0] != 6 || k.streamRef[1] != 7 {
		t.Errorf("streamRef = %v, want [6 7]", k.streamRef)
	}
	if !slices.Equal(k.refControls, []athenaControl{
		{"O32 I22 Switch", 1}, {"O32 I24 Switch", 1}, {"O33 I23 Switch", 1}, {"O32 I40 Switch", 0}, {"O33 I41 Switch", 0},
	}) {
		t.Errorf("refControls = %v", k.refControls)
	}

	want := map[string]uint32{
		"ADC Reset A": 1, "ADC Reset B": 1,
		"Ch1 Slot Offset A": 0, "Ch2 Slot Offset A": 1, "Ch3 Slot Offset A": 2, "Ch4 Slot Offset A": 34,
		"Ch1 Slot Offset B": 3, "Ch2 Slot Offset B": 32, "Ch3 Slot Offset B": 33, "Ch4 Slot Offset B": 35,
		"O26 I42 Switch": 1, "O27 I43 Switch": 1, "O28 I44 Switch": 1,
		"O29 I45 Switch": 1, "O30 I46 Switch": 1, "O31 I47 Switch": 1,
	}
	for _, c := range k.controls {
		v, ok := want[c.name]
		if !ok || v != c.value {
			t.Errorf("control %s = %d", c.name, c.value)
		}
		delete(want, c.name)
	}
	if len(want) != 0 {
		t.Errorf("controls not written: %v", want)
	}
}

// The gain goes on the six wired inputs, three on each converter, and never on the unused fourth.
func TestLaserGainControls(t *testing.T) {
	want := []string{"Ch1 Gain A", "Ch2 Gain A", "Ch3 Gain A", "Ch1 Gain B", "Ch2 Gain B", "Ch3 Gain B"}
	if got := laserGainControls(); !slices.Equal(got, want) {
		t.Errorf("gain controls %v, want %v", got, want)
	}
}

// At 96 kHz the stream is decimated six to one: each microphone comes out at its own level, and the
// frame's reference is the mix of channels 6 and 7, then channel 7 (putRef).
func TestTheLaserDecimatesItsStreamFrom96kHz(t *testing.T) {
	c := newPairedCaptureFor(&laserKernel, 96000)
	c.inStream = true
	if len(c.micDec) != 6 {
		t.Fatalf("%d microphone decimators, want 6", len(c.micDec))
	}
	const in = 1800 // 96 kHz frames, 300 out
	mics := make([]byte, in*8*4)
	levels := []int32{1 << 27, 1 << 26, -(1 << 26), 1 << 25, -(1 << 27), 1 << 24, 1 << 28, 1 << 27}
	for f := range in {
		for ch, v := range levels {
			at := (f*8 + ch) * 4
			mics[at], mics[at+1], mics[at+2], mics[at+3] = byte(v), byte(v>>8), byte(v>>16), byte(v>>24)
		}
	}
	out := make([]byte, in/6*Channels*3)
	c.convert(out, mics, nil)
	last := (in/6 - 1) * Channels * 3
	want := append(slices.Clone(levels[:6]), (levels[6]+levels[7])/2, levels[7])
	for ch, v := range want {
		at := last + ch*3
		got := int32(uint32(out[at])<<8|uint32(out[at+1])<<16|uint32(out[at+2])<<24) >> 8
		if want := v >> 8; got < want-(1<<12) || got > want+(1<<12) {
			t.Errorf("channel %d = %d, want %d", ch, got, want)
		}
	}
}
