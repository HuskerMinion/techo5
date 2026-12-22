//go:build dot && cannoli && brownie && !laser

package speaker

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// The speaker opens at eTDM2's 96 kHz with DL2 routed into it on every open, and not into the jack's codec.
func TestTheDot4PlaysAt96kHzAndRoutesDL2OnOpen(t *testing.T) {
	f := brownieFormat49(OutputSpeaker)
	if f.rate != 96000 || f.bits != Bits {
		t.Errorf("speaker: %d Hz, %d bits", f.rate, f.bits)
	}
	brownieRoutes(t, f.open, 1, 0)
}

// The jack's codec stops at 48 kHz, and eTDM2 is fixed at 96, so one is routed without the other.
func TestTheDot4JackPlaysAt48kHz(t *testing.T) {
	f := brownieFormat49(OutputHeadphone)
	if f.rate != 48000 || f.bits != Bits {
		t.Errorf("jack: %d Hz, %d bits", f.rate, f.bits)
	}
	brownieRoutes(t, f.open, 0, 1)
}

func brownieRoutes(t *testing.T, open []kctl, speaker, jack int32) {
	t.Helper()
	got := map[string]int32{}
	for _, c := range open {
		got[c.name] = c.level
	}
	for name, want := range map[string]int32{
		"O04 I40 Switch": speaker, "O05 I41 Switch": speaker, "O20 I40 Switch": jack, "O21 I41 Switch": jack,
	} {
		if v, ok := got[name]; !ok || v != want {
			t.Errorf("%s = %d (written %v), want %d", name, v, ok, want)
		}
	}
}

// Fire OS's headphone path: the line-out amplifier on, then its mute off; leaving it, the mute first.
func TestTheDot4JackPathOrder(t *testing.T) {
	order := func(what string, seq []kctl, want ...kctl) {
		t.Helper()
		if !reflect.DeepEqual(seq, want) {
			t.Errorf("%s: %+v, want %+v", what, seq, want)
		}
	}
	on, mute := "LineOut_Enable", "LineOut_Mute"
	order("jack", browniePaths49[OutputHeadphone],
		kctl{name: "LineOut_Gain_Enable", level: 0}, kctl{name: on, level: 1}, kctl{name: mute, level: 0})
	order("speaker", browniePaths49[OutputSpeaker], kctl{name: mute, level: 1, ifPresent: true}, kctl{name: on, level: 0, ifPresent: true})
	order("off", headphoneOff, kctl{name: mute, level: 1, ifPresent: true}, kctl{name: on, level: 0, ifPresent: true})
}

// brownieInit49 runs after the stream is open, so a route of either output in it would undo the format's:
// started with a plug in, the speaker played and the jack was silent (measured 2026-12-17).
func TestTheDot4InitLeavesTheRoutesToTheFormat(t *testing.T) {
	for _, out := range []Output{OutputSpeaker, OutputHeadphone} {
		for _, r := range brownieFormat49(out).open {
			for _, c := range brownieInit49 {
				if c.name == r.name {
					t.Errorf("brownieInit49 writes %s, which is the %s format's", c.name, out)
				}
			}
		}
	}
}

func TestTheDot4DetectsTheJack(t *testing.T) {
	old, oldDetect := jackState, detectJackSwitch
	t.Cleanup(func() { jackState, detectJackSwitch = old, oldDetect })
	detectJackSwitch = jackSwitch49
	jackState = filepath.Join(t.TempDir(), "accdet_plugged")
	if DetectOutput() != OutputSpeaker {
		t.Error("no switch to read is not the speaker")
	}
	for in, want := range map[string]Output{"0\n": OutputSpeaker, "1\n": OutputHeadphone, "": OutputSpeaker} {
		if err := os.WriteFile(jackState, []byte(in), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := DetectOutput(); got != want {
			t.Errorf("%q: %s, want %s", in, got, want)
		}
	}
}
