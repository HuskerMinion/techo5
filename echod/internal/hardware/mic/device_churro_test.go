//go:build dot && cannoli && churro

package mic

import (
	"slices"
	"testing"
)

// UL9 of the speaker's card at 48 kHz, six wide: the three microphones, the converter's unwired fourth
// slot (never read into the frame), and the playback on channels 4 and 5.
func TestThePopReadsThreeMicrophonesAndTheLoopback(t *testing.T) {
	k := athenaRunning()
	if k != &churroKernel {
		t.Fatal("the paired capture is not the Pop's")
	}
	if k.micDevice != 9 || k.micChannels != 6 || k.mics() != 3 || !slices.Equal(k.micRates, []int{48000}) {
		t.Errorf("not UL9 at 48 kHz, six channels, three microphones: %d %d %d %v", k.micDevice, k.micChannels, k.mics(), k.micRates)
	}
	if Mics != 3 || maxMics != 3 || Refs != 2 || RefFirst != Mics || Channels != Mics+Refs {
		t.Errorf("frame: %d mics, %d channels, references from %d", Mics, Channels, RefFirst)
	}
	if k.micFull != 1<<31 || k.refDevice != -1 {
		t.Errorf("micFull %v, refDevice %d", k.micFull, k.refDevice)
	}
	if !slices.Equal(k.streamRef, []int{4, 5}) {
		t.Errorf("the playback is not read from UL9's channels 4 and 5: %v", k.streamRef)
	}
	ref := map[string]uint32{"O30 I40 Switch": 1, "O31 I41 Switch": 1}
	for _, c := range k.refControls {
		if ref[c.name] != c.value {
			t.Errorf("reference control %s = %d", c.name, c.value)
		}
		delete(ref, c.name)
	}
	if len(ref) != 0 {
		t.Errorf("reference controls not written: %v", ref)
	}
}

// Both converters are set up for single-ended inputs, the P mux before the M mux, and the routes are the
// board's, O28 and O29 crossed.
func TestThePopSetsUpBothConverters(t *testing.T) {
	k := athenaRunning()
	index := map[string]int{}
	value := map[string]uint32{}
	for i, c := range k.controls {
		if _, dup := index[c.name]; dup {
			t.Errorf("control %s written twice", c.name)
		}
		index[c.name], value[c.name] = i, c.value
	}
	want := map[string]uint32{
		"O26 I42 Switch": 1, "O27 I43 Switch": 1, "O28 I45 Switch": 1, "O29 I44 Switch": 1,
	}
	for _, adc := range []string{"ADC0", "ADC1"} {
		for _, in := range []string{"1", "2"} {
			want[adc+" CH"+in+"_ASI_EN Switch"] = 1
			want[adc+" Digital CH"+in+" Out Volume"] = 201
			want[adc+" MIC"+in+"P Input Mux"] = 1
			want[adc+" MIC"+in+"M Input Mux"] = 1
			want[adc+" IN"+in+" Analog Mic Resistor"] = 1
			if index[adc+" MIC"+in+"P Input Mux"] > index[adc+" MIC"+in+"M Input Mux"] {
				t.Errorf("%s input %s: M is set before P", adc, in)
			}
		}
	}
	for name, v := range want {
		if got, ok := value[name]; !ok || got != v {
			t.Errorf("control %q = %d (written %v), want %d", name, got, ok, v)
		}
	}
	if len(k.controls) != len(want) {
		t.Errorf("%d controls, want %d: the analog muxes are left alone", len(k.controls), len(want))
	}
	for name := range value {
		if _, ok := want[name]; !ok {
			t.Errorf("unexpected control %q", name)
		}
	}
}

// The software mute cuts every channel enable, with either converter's prefix, and nothing else.
func TestThePopsSoftwareMuteHoldsAllFourChannelEnables(t *testing.T) {
	var n int
	for _, c := range churroControls {
		if athenaChannelEnable(c.name) {
			n++
		}
	}
	if n != 4 {
		t.Errorf("%d channel enables are the mute's, want 4", n)
	}
}

func TestThePopsGainControls(t *testing.T) {
	want := []string{
		"ADC0 Analog CH1 Mic Gain Volume", "ADC0 Analog CH2 Mic Gain Volume",
		"ADC1 Analog CH1 Mic Gain Volume", "ADC1 Analog CH2 Mic Gain Volume",
	}
	if got := churroGainControls(); !slices.Equal(got, want) {
		t.Errorf("gain controls %v, want %v", got, want)
	}
}

// At 48 kHz the stream is decimated three to one: the microphones come out at their own level, the
// unwired fourth slot goes nowhere, and the loopback is the frame's reference.
func TestThePopDecimatesItsStreamFrom48kHz(t *testing.T) {
	c := newPairedCaptureFor(&churroKernel, 48000)
	c.inStream = true
	if len(c.micDec) != 3 {
		t.Fatalf("%d microphone decimators, want 3", len(c.micDec))
	}
	const in = 900 // 48 kHz frames, 300 out
	mics := make([]byte, in*6*4)
	put := func(f, ch int, v int32) {
		at := (f*6 + ch) * 4
		mics[at], mics[at+1], mics[at+2], mics[at+3] = byte(v), byte(v>>8), byte(v>>16), byte(v>>24)
	}
	for f := range in {
		put(f, 0, 1<<27)
		put(f, 1, 1<<26)
		put(f, 2, -(1 << 26))
		put(f, 3, 1<<30) // unwired
		put(f, 4, 1<<28)
		put(f, 5, 1<<28)
	}
	out := make([]byte, in/3*Channels*3)
	c.convert(out, mics, nil)
	last := (in/3 - 1) * Channels * 3
	s24 := func(ch int) int32 {
		at := last + ch*3
		return int32(uint32(out[at])<<8|uint32(out[at+1])<<16|uint32(out[at+2])<<24) >> 8
	}
	near := func(got, want int32) bool { return got >= want-(1<<12) && got <= want+(1<<12) }
	for ch, want := range []int32{1 << 19, 1 << 18, -(1 << 18), 1 << 20, 1 << 20} {
		if got := s24(ch); !near(got, want) {
			t.Errorf("channel %d = %d, want %d", ch, got, want)
		}
	}
}
