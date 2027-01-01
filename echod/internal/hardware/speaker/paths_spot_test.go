//go:build spot

package speaker

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// The Spot's jack is its line-out: the headphone path turns it on, the speaker path and headphoneOff off.
func TestTheSpotJackOpensTheLineOut(t *testing.T) {
	lineOut := func(seq []kctl) string {
		v := ""
		for _, k := range seq {
			if k.name == "Audio_LineOut_Setting" {
				v = k.value
			}
		}
		return v
	}
	if got := lineOut(pathSequence[OutputHeadphone]); got != "On" {
		t.Errorf("headphone path: line-out %q, want On", got)
	}
	if got := lineOut(pathSequence[OutputSpeaker]); got != "Off" {
		t.Errorf("speaker path: line-out %q, want Off", got)
	}
	if got := lineOut(headphoneOff); got != "Off" {
		t.Errorf("headphoneOff: line-out %q, want Off", got)
	}
}

func TestTheSpotSpeakerGainRaisesDriverGainOnSpeakerOnly(t *testing.T) {
	if !GainAvailable() || !GainPossible() {
		t.Fatal("Spot codec driver gain should always be available")
	}
	level := func(seq []kctl) int32 {
		t.Helper()
		got := int32(-1)
		for _, k := range seq {
			if k.name == driverGain {
				if got >= 0 {
					t.Fatalf("driverGain written twice in %v", seq)
				}
				got = k.level
			}
		}
		return got
	}
	if got := level(pathSequence[OutputSpeaker]); got != 9 {
		t.Fatalf("stock speaker driverGain = %d, want 9", got)
	}
	p := &Player{out: OutputSpeaker}
	for db := 0; db <= config.SpeakerGainMax; db++ {
		p.gainDB = db
		if got, want := level(p.path(OutputSpeaker)), int32(9+db); got != want {
			t.Errorf("speaker at +%d dB: driverGain = %d, want %d", db, got, want)
		}
		if got := level(p.path(OutputHeadphone)); got != 11 {
			t.Errorf("headphone at +%d dB: driverGain = %d, want 11", db, got)
		}
	}
	for db, want := range map[int]int32{-5: 9, 8: 15, 29: 15} {
		if got := level(withSpeakerGain(pathSequence[OutputSpeaker], OutputSpeaker, db)); got != want {
			t.Errorf("clamped %d dB: driverGain = %d, want %d", db, got, want)
		}
	}
	if got := level(pathSequence[OutputSpeaker]); got != 9 {
		t.Errorf("stock speaker path mutated to %d", got)
	}
	if c := speakerGainControls(4); len(c) != 1 || c[0].name != driverGain || c[0].level != 13 {
		t.Errorf("speakerGainControls(4) = %v, want driverGain=13", c)
	}
}

// pinSpotKernel sets the values that follow the Spot's kernel (DRAMHold, PlaybackDevice) to 4.9's or
// 6.18's for one test. A test host on a non-4.x kernel reads as 6.18, so a test that depends on them
// says which it means.
func pinSpotKernel(t *testing.T, mainline bool) {
	t.Helper()
	hold, dev := DRAMHold, PlaybackDevice
	t.Cleanup(func() { DRAMHold, PlaybackDevice = hold, dev })
	DRAMHold, PlaybackDevice = spotDRAMHold(mainline), spotPlaybackDevice(mainline)
}

// On 4.9 the Spot holds pcmC0D1c and plays on device 23; on 6.18 that node is the microphones'
// capture, so nothing is held, and the playback is device 0.
func TestTheSpotDRAMHoldByKernel(t *testing.T) {
	pinSpotKernel(t, false)
	if DRAMHold != "/dev/snd/pcmC0D1c" || PlaybackDevice != 23 {
		t.Errorf("4.9 Spot: hold %q, device %d; want /dev/snd/pcmC0D1c, 23", DRAMHold, PlaybackDevice)
	}
	pinSpotKernel(t, true)
	if DRAMHold != "" || PlaybackDevice != 0 {
		t.Errorf("6.18 Spot: hold %q, device %d; want none, 0", DRAMHold, PlaybackDevice)
	}
}
