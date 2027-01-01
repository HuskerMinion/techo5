package assistant

import "testing"

// Which tools only look something up decides when a cut-short answer is the last one said again (#1336).
func TestLooksUp(t *testing.T) {
	g := NewTurnGate()
	for name, want := range map[string]bool{"stop": false, "start_timer": false, "list_timers": true, "weather": true,
		"addon_cam_look": true, "no_such_tool": true} {
		if got := g.LooksUp(name); got != want {
			t.Errorf("%s: %v, want %v", name, got, want)
		}
	}
}
