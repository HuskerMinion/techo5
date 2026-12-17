//go:build spot

package display

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
)

// The clock styles whose face reaches up to the alert pill's place carry the badge in the cap of the
// circle instead, clear of the face; the others keep the pill. A tap on either opens the alert face.
func TestAlertBadgeOnCrowdedStyles(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	at := time.Date(2026, 11, 27, 9, 32, 0, 0, time.Local)
	week := []hass.Day{{When: at, Condition: "cloudy", High: 32}, {When: at.AddDate(0, 0, 1), Condition: "sunny", High: 41}}
	facts := styleFacts{rise: at.Add(-3 * time.Hour), set: at.Add(7 * time.Hour), sunOK: true, days: week, places: worldPlaces(nil)}
	a := home.Alert{ID: "a", Event: "Winter Weather Advisory", Color: home.AlertColor("Winter Weather Advisory", ""), Here: true}
	t.Cleanup(func() { _ = config.Set().Screen().ClockStyle(styleClassic) })
	for _, st := range clockStyles {
		if err := config.Set().Screen().ClockStyle(st.value); err != nil {
			t.Fatal(err)
		}
		sc := roundScene{now: at, phase: "idle", style: facts, alerts: home.AlertView{Here: []home.Alert{a}}}
		_, r := spotFrame(t, "", "", sc)
		r.zmu.Lock()
		at := r.alertPillAt
		r.zmu.Unlock()
		if at.Empty() {
			t.Fatalf("%s: no alert drawn to tap", st.label)
		}
		if badge := at.Dy() == at.Dx(); badge != pillCrowded(st.value) {
			t.Errorf("%s: badge %v, want %v (%v)", st.label, badge, pillCrowded(st.value), at)
		}
		if pillCrowded(st.value) && at.Max.Y > 66 {
			t.Errorf("%s: the badge reaches down to y %d, into the face", st.label, at.Max.Y)
		}
	}
}
