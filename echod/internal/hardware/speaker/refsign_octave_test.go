//go:build octave

package speaker

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/lib/asp"
)

// writeTuning writes a made-up Echo Studio tuning in the vendor layout (as lib/asp's TestOctaveLoad
// does): each crossover a single second-order Butterworth section, whose low and high halves meet in
// opposite phase, flat EQ otherwise. No vendor data.
func writeTuning(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	write := func(name string, v any) {
		b, _ := json.Marshal(v)
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	def := func(ftype string, fc float64) map[string]any {
		return map[string]any{"FilterType": ftype, "Fc": fc, "Q": 0.7071, "GaindB": 0}
	}
	write("GlobalEQ.cfg", map[string]any{"Biquad Definitions": []any{def("HIGH_SHELF", 2000)}})
	xo := map[string][]any{
		"Woofer":   {def("LOW_PASS", 400)},
		"Tweeter":  {def("HIGH_PASS", 2400)},
		"MidRight": {def("HIGH_PASS", 400), def("LOW_PASS", 2400)},
		"MidTop":   {def("HIGH_PASS", 400), def("LOW_PASS", 2400)},
		"MidLeft":  {def("HIGH_PASS", 400), def("LOW_PASS", 2400)},
	}
	// An identity dynamic EQ: a1 and a2 rows zero, b0 one, b1 and b2 rows zero.
	deq := []float64{0, 0, 0, 0, 0, 0, 0, 0, 1, 1, 1, 1, 0, 0, 0, 0, 0, 0, 0, 0}
	for name, defs := range xo {
		write("Crossover_Singleton_"+name+".cfg", map[string]any{"Biquad Definitions": defs})
		write("DEQ_"+name+".cfg", map[string]any{"Phase Compensation Integer Delay": 0, "Coefficients": deq})
	}
	return dir
}

func TestRefSigns(t *testing.T) {
	const block = 1024
	slots := []int{0, 1, 2, 3, 4, -1} // the Studio's card: woofer, tweeter, three mids, unused

	s, _, err := asp.LoadOctaveSplit([]string{writeTuning(t)}, block)
	if err != nil {
		t.Fatal(err)
	}
	signs, plainDip, dip := refSigns(s, slots, block)
	if want := []int32{1, 1, -1, -1, -1, 1}; !slices.Equal(signs, want) {
		t.Errorf("second-order crossover: signs %v, want %v", signs, want)
	}
	if plainDip > -10 || dip < -1.5 {
		t.Errorf("second-order crossover: plain sum dips %.1f dB, signed %.1f dB; want under -10 and over -1.5", plainDip, dip)
	}

	signs, plainDip, dip = refSigns(asp.NewOctaveCrossover(block), slots, block)
	if want := []int32{1, 1, 1, 1, 1, 1}; !slices.Equal(signs, want) {
		t.Errorf("bare crossover: signs %v, want %v (it sums flat as it is)", signs, want)
	}
	if dip != plainDip || dip < -1.5 {
		t.Errorf("bare crossover: plain sum dips %.1f dB, kept %.1f dB", plainDip, dip)
	}
}
