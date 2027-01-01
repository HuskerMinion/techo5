//go:build !dot

package dashboard

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
)

// A vacuum tile sets no default tap action so a stray tap opens the vacuum sheet instead of starting
// or docking the robot directly.
func TestAVacuumTileHasNoDefaultTap(t *testing.T) {
	const (
		returnHome = 16
		start      = 8192
	)
	attrs := map[string]any{"supported_features": float64(start | returnHome)}
	for _, c := range []struct {
		state  string
		wantOn bool
	}{
		{"docked", false},
		{"cleaning", true},
		{"paused", false},
		{"returning", false},
		{"error", false},
		{"unavailable", false},
	} {
		tile := describe(hass.LiveEntity{ID: "vacuum.robot", State: c.state, Attrs: attrs}, "Robot", nil)
		if tile.On != c.wantOn {
			t.Errorf("%s: On = %v, want %v", c.state, tile.On, c.wantOn)
		}
		if tile.Tap != nil {
			t.Errorf("%s: Tap = %+v, want nil", c.state, tile.Tap)
		}
	}
}
