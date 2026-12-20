//go:build dot && cannoli && !brownie && !churro && !laser

package mic

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/lib/alsa"
)

// The converter's four channels off eTDM1, on UL9 of the speaker's card, with the converter woken and
// the interconnect set; the three that are microphones go into the frame, in athena's layout: the
// microphones, then the two reference channels.
func TestTheDot5ReadsTheConvertersFourChannels(t *testing.T) {
	empty := filepath.Join(t.TempDir(), "none-*")
	wasAKM, wasTI := cannoliAKMGlob, cannoliTIMainlineGlob
	cannoliAKMGlob, cannoliTIMainlineGlob = empty, empty
	t.Cleanup(func() { cannoliAKMGlob, cannoliTIMainlineGlob = wasAKM, wasTI })

	k := athenaRunning()
	if k != &cannoliKernel {
		t.Fatal("the paired capture is not the Dot 5's")
	}
	if k.micDevice != 9 || k.micChannels != 6 || k.mics() != Mics || k.micRates[0] != 96000 {
		t.Errorf("not UL9 at 96 kHz, six channels: %d %d %d %v", k.micDevice, k.micChannels, k.mics(), k.micRates)
	}
	if len(k.streamRef) != 2 || k.streamRef[0] != 4 || k.streamRef[1] != 5 {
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
	if Channels != Mics+Refs || RefFirst != Mics {
		t.Errorf("frame: %d channels, references from %d", Channels, RefFirst)
	}
	want := map[string]uint32{"ADC Reset A": 1, "O26 I42 Switch": 1, "O27 I43 Switch": 1, "O28 I44 Switch": 1, "O29 I45 Switch": 1}
	for _, c := range k.controls {
		if want[c.name] != c.value {
			t.Errorf("control %s = %d", c.name, c.value)
		}
		delete(want, c.name)
	}
	if len(want) != 0 {
		t.Errorf("controls not written: %v", want)
	}
}

// micUse: seven channels in, three out (a stream wider than its microphones): the first three come out at
// 16 kHz and the rest of the stream is left out of the frame.
func TestTheDot5FrameCarriesOnlyItsMicrophones(t *testing.T) {
	k := &athenaKernel{micChannels: 7, micUse: 3, micFull: 1 << 31, refDevice: -1, refRate: Rate}
	c := &pairedCapture{k: k, micRate: Rate, boost: 1}
	frames := 4
	mics := make([]byte, frames*7*4)
	for f := range frames {
		for ch := range 7 {
			v := int32((ch + 1) << 27)
			at := (f*7 + ch) * 4
			mics[at], mics[at+1], mics[at+2], mics[at+3] = byte(v), byte(v>>8), byte(v>>16), byte(v>>24)
		}
	}
	out := make([]byte, frames*Channels*3)
	c.convert(out, mics, nil)
	for f := range frames {
		for ch := range 3 {
			at := f*Channels*3 + ch*3
			got := int32(uint32(out[at])<<8|uint32(out[at+1])<<16|uint32(out[at+2])<<24) >> 8
			want := int32((ch + 1) << 19)
			if got < want-2 || got > want+2 {
				t.Errorf("frame %d ch%d = %d, want %d", f, ch, got, want)
			}
		}
	}
}

// The playback looped into UL9 comes out as the frame's reference, at the microphones' full scale and
// without their boost, decimated with them; the converter's unwired fourth slot goes nowhere.
func TestTheDot5ReferenceIsTheLoopbackInTheStream(t *testing.T) {
	k := &athenaKernel{micChannels: 6, micUse: 3, micFull: 1 << 31, refDevice: -1, streamRef: []int{4, 5}, refRate: Rate}
	c := newPairedCaptureFor(k, Rate)
	c.inStream = true
	c.boost = 4
	frames := 4
	mics := make([]byte, frames*6*4)
	put := func(f, ch int, v int32) {
		at := (f*6 + ch) * 4
		mics[at], mics[at+1], mics[at+2], mics[at+3] = byte(v), byte(v>>8), byte(v>>16), byte(v>>24)
	}
	for f := range frames {
		put(f, 0, 1<<27)
		put(f, 3, 1<<30) // the unwired slot
		put(f, 4, 1<<29)
		put(f, 5, -(1 << 28))
	}
	out := make([]byte, frames*Channels*3)
	c.convert(out, mics, nil)
	s24 := func(at int) int32 { return int32(uint32(out[at])<<8|uint32(out[at+1])<<16|uint32(out[at+2])<<24) >> 8 }
	near := func(got, want int32) bool { return got >= want-2 && got <= want+2 }
	for f := range frames {
		base := f * Channels * 3
		if got := s24(base); !near(got, 4*(1<<19)) {
			t.Errorf("frame %d mic0 = %d", f, got)
		}
		// The first reference channel is the mix of the two (putRef), the second the second as played.
		if got, want := s24(base+3*RefFirst), int32((1<<21-1<<20)/2); !near(got, want) {
			t.Errorf("frame %d ref mix = %d, want %d", f, got, want)
		}
		if got := s24(base + 3*(RefFirst+1)); !near(got, -(1 << 20)) {
			t.Errorf("frame %d ref R = %d", f, got)
		}
	}
}

// The AK5704 board: the TI's stream, its own controls, slots 3, 2, 1 as ch0..ch2.
func TestTheAK5704BoardReadsTheSameMicrophones(t *testing.T) {
	k, ti := &cannoliAKMKernel, &cannoliKernel
	if k.micDevice != ti.micDevice || k.micChannels != ti.micChannels || k.mics() != ti.mics() ||
		k.micRates[0] != ti.micRates[0] || len(k.streamRef) != 2 || len(k.refControls) != len(ti.refControls) {
		t.Fatal("the AK5704's capture is not the TI's stream")
	}
	want := map[string]uint32{
		"AK5704 Pull-down Disable bits PSW0N": 1, "AK5704 Pull-down Disable bits PSW1N": 1,
		"AK5704 Pull-down Disable bits PSW2N": 1, "AK5704 Clock Mode Select": 2, "AK5704 SDTO Data Length": 2,
		"AK5704 TDM Mode Select": 1, "AK5704 ADC1A Enable": 1, "AK5704 ADC1B Enable": 1,
		"AK5704 ADC2A Enable": 1, "AK5704 ADC2B Enable": 1, "AK5704 SDTO1 MUX": 0, "AK5704 SDTO2 MUX": 0,
		"O26 I45 Switch": 1, "O27 I44 Switch": 1, "O28 I43 Switch": 1, "O29 I42 Switch": 1,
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
	if cannoliAKM() && athenaRunning() != k || !cannoliAKM() && athenaRunning() != ti {
		t.Error("the capture is not the converter's the unit has")
	}
}

// The AK5704's gain: the setting in dB, on its amplifier's 3 dB steps and the rest digital.
func TestTheAK5704GainIsTheSetting(t *testing.T) {
	for _, c := range []struct {
		db           int
		amp, digital uint32
	}{
		{20, 6, 150}, // the default: 18 dB on the amplifier, 1.875 digital
		{14, 4, 150},
		{9, 3, 145},
		{0, 0, 145},
		{60, 15, 185}, // the amplifier's 45 dB, 15 digital
	} {
		amp, digital := akmSteps(c.db)
		if amp != c.amp || digital != c.digital {
			t.Errorf("%d dB: amplifier %d, digital %d; want %d, %d", c.db, amp, digital, c.amp, c.digital)
		}
	}
}

// A value outside a control's range is held to it, so the other inputs are still written.
func TestTheAK5704GainIsHeldToTheControl(t *testing.T) {
	for _, c := range []struct {
		c       alsa.Control
		v, want uint32
	}{
		{alsa.Control{Min: 0, Max: 15}, 6, 6},
		{alsa.Control{Min: 0, Max: 7}, 15, 7},
		{alsa.Control{Min: 100, Max: 200}, 50, 100},
		{alsa.Control{}, 185, 185}, // no range: written as it is
	} {
		if got := akmClamp(c.c, c.v); got != c.want {
			t.Errorf("%d in %d..%d: %d, want %d", c.v, c.c.Min, c.c.Max, got, c.want)
		}
	}
}

// AK5704 detection works regardless of kernel I2C bus numbering (4-0010 on stock 5.4, 3-0010 on 6.12).
func TestAK5704DetectedOnAnyI2CBus(t *testing.T) {
	old := cannoliAKMGlob
	t.Cleanup(func() { cannoliAKMGlob = old })

	dir := t.TempDir()
	cannoliAKMGlob = filepath.Join(dir, "*-0010")
	if cannoliAKM() {
		t.Fatal("detected AK5704 in empty directory")
	}
	for _, dev := range []string{"3-0010", "4-0010"} {
		d := t.TempDir()
		cannoliAKMGlob = filepath.Join(d, "*-0010")
		if err := os.Mkdir(filepath.Join(d, dev), 0o755); err != nil {
			t.Fatal(err)
		}
		if !cannoliAKM() {
			t.Errorf("failed to detect AK5704 at %s", dev)
		}
	}
}

// Mainline Linux's tlv320adcx140 driver uses CH1..4_ASI_EN Switch and Analog CH%d Mic Gain Volume.
func TestMainlineTLV320ADCX140SelectedWhenBound(t *testing.T) {
	oldAKM, oldTI := cannoliAKMGlob, cannoliTIMainlineGlob
	t.Cleanup(func() {
		cannoliAKMGlob = oldAKM
		cannoliTIMainlineGlob = oldTI
	})

	empty := t.TempDir()
	cannoliAKMGlob = filepath.Join(empty, "*-0010")
	tiDir := t.TempDir()
	cannoliTIMainlineGlob = filepath.Join(tiDir, "*-004c")
	if got := cannoliBoard(); got != &cannoliKernel {
		t.Fatalf("empty dir selected %p, want stock cannoliKernel", got)
	}
	if err := os.Mkdir(filepath.Join(tiDir, "3-004c"), 0o755); err != nil {
		t.Fatal(err)
	}
	got := cannoliBoard()
	if got != &cannoliTIMainlineKernel {
		t.Fatalf("bound 3-004c selected %p, want cannoliTIMainlineKernel", got)
	}
	if got.gainControl != "Analog CH%d Mic Gain Volume" {
		t.Errorf("gainControl = %q", got.gainControl)
	}
}
