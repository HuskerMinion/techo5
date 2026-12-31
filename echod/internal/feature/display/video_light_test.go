//go:build !dot && !spot

package display

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/screen"
)

func TestVideoLight(t *testing.T) {
	const full = float64(screen.BacklightMax)
	for name, c := range map[string]struct {
		target float64
		on     bool
		pct    int
		want   float64
	}{
		"no video":     {full * 0.3, false, 100, full * 0.3},
		"not set":      {full * 0.3, true, 0, full * 0.3},
		"dark screen":  {full * 0.3, true, 100, full},
		"brighter now": {full * 0.9, true, 50, full * 0.9},
	} {
		if got := videoLight(c.target, c.on, c.pct); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}
