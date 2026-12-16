//go:build dot && cannoli && brownie

package mic

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/lib/alsa"
)

// Both Echo Dot 4th gen microphone converter revisions are chosen at runtime from sysfs driver
// bindings: TLV320ADC5140 when no AK5704 is bound, and AK5704 (with MT8512's ascending O26..O29 AFE
// routes) when ak5704/*-0010 is bound.
func TestBrownieBoardSelectsRevisionFromSysfs(t *testing.T) {
	old := cannoliAKMGlob
	t.Cleanup(func() { cannoliAKMGlob = old })

	t.Run("tlv320adc5140", func(t *testing.T) {
		dir := t.TempDir()
		// Unbound driver attributes must not trigger AK5704 detection.
		for _, attr := range []string{"bind", "unbind", "uevent"} {
			if err := os.WriteFile(filepath.Join(dir, attr), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		cannoliAKMGlob = filepath.Join(dir, "*-0010")

		if cannoliAKM() {
			t.Fatal("detected AK5704 with no bound device")
		}
		k := brownieBoard()
		if k != &cannoliKernel {
			t.Fatalf("brownieBoard() = %p, want cannoliKernel (%p)", k, &cannoliKernel)
		}
		if k.micDevice != 9 || k.micChannels != 6 || k.mics() != Mics || k.micRates[0] != 96000 {
			t.Errorf("not UL9 at 96 kHz, 6 channels, 4 mics: %d %d %d %v", k.micDevice, k.micChannels, k.mics(), k.micRates)
		}
		if len(k.streamRef) != 2 || k.streamRef[0] != 4 || k.streamRef[1] != 5 {
			t.Errorf("streamRef = %v, want [4 5]", k.streamRef)
		}
		if k.gainControl != athenaGainControl {
			t.Errorf("gainControl = %q, want %q", k.gainControl, athenaGainControl)
		}
		want := map[string]uint32{
			"ADC Reset A":    1,
			"O26 I42 Switch": 1,
			"O27 I43 Switch": 1,
			"O28 I44 Switch": 1,
			"O29 I45 Switch": 1,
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
	})

	t.Run("ak5704_2_0010", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, "2-0010"), 0o755); err != nil {
			t.Fatal(err)
		}
		cannoliAKMGlob = filepath.Join(dir, "*-0010")

		if !cannoliAKM() {
			t.Fatal("failed to detect bound AK5704 at 2-0010")
		}
		k := brownieBoard()
		if k != &cannoliAKMKernel {
			t.Fatalf("brownieBoard() = %p, want cannoliAKMKernel (%p)", k, &cannoliAKMKernel)
		}
		if k.micDevice != cannoliKernel.micDevice || k.micChannels != cannoliKernel.micChannels ||
			k.mics() != Mics || k.micRates[0] != 96000 || len(k.streamRef) != 2 ||
			len(k.refControls) != len(cannoliKernel.refControls) {
			t.Fatal("the AK5704 capture does not share the TI stream geometry")
		}
		if k.gainControl != "" {
			t.Errorf("AK5704 gainControl = %q, want empty (handled by akmGain)", k.gainControl)
		}
		want := map[string]uint32{
			"AK5704 Pull-down Disable bits PSW0N": 1,
			"AK5704 Pull-down Disable bits PSW1N": 1,
			"AK5704 Pull-down Disable bits PSW2N": 1,
			"AK5704 Clock Mode Select":            2,
			"AK5704 SDTO Data Length":             2,
			"AK5704 TDM Mode Select":              1,
			"AK5704 ADC1A Enable":                 1,
			"AK5704 ADC1B Enable":                 1,
			"AK5704 ADC2A Enable":                 1,
			"AK5704 ADC2B Enable":                 1,
			"AK5704 SDTO1 MUX":                    0,
			"AK5704 SDTO2 MUX":                    0,
			"O26 I42 Switch":                      1,
			"O27 I43 Switch":                      1,
			"O28 I44 Switch":                      1,
			"O29 I45 Switch":                      1,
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
	})
}

// The shared AK5704 gain helpers work identically on the brownie build.
func TestBrownieAK5704GainHelpers(t *testing.T) {
	for _, c := range []struct {
		db           int
		amp, digital uint32
	}{
		{20, 6, 150},
		{0, 0, 145},
		{60, 15, 185},
	} {
		amp, digital := akmSteps(c.db)
		if amp != c.amp || digital != c.digital {
			t.Errorf("%d dB: amp=%d digital=%d, want %d %d", c.db, amp, digital, c.amp, c.digital)
		}
	}
	if got := akmClamp(alsa.Control{Min: 0, Max: 7}, 15); got != 7 {
		t.Errorf("akmClamp(0..7, 15) = %d, want 7", got)
	}
}
