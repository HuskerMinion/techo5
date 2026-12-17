//go:build !dot && !spot

package display

import (
	"image"
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
)

// When a dashboard times out (ReturnAfter), dashScene clears any open Drawn/Tessera popup sheets
// even if an idle dashboard keeps the page up in a sheeted mode.
func TestDashSceneTimeoutClearsPopups(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	if err := config.Set().Dashboard().Mode(config.DashboardDrawn); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Dashboard().Idle(true); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Dashboard().ReturnAfter(30); err != nil {
		t.Fatal(err)
	}
	f := dashboard.Get()
	t.Cleanup(func() {
		f.ClearOverride()
		f.CloseDrawn()
		_ = config.Set().Dashboard().Mode(config.DashboardOff)
		_ = config.Set().Dashboard().Idle(false)
		_ = config.Set().Dashboard().ReturnAfter(0)
	})
	if err := f.Show("other/view", "drawn"); err != nil {
		t.Fatal(err)
	}

	d := &Display{
		r:           newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh))),
		poke:        make(chan struct{}, 1),
		dash:        true,
		dashHeld:    false,
		dashTouched: time.Now().Add(-time.Hour),
		dashFollow:  true,
		dashColor:   &dashboard.LightColor{Entity: "light.desk"},
		dashMedia:   &mediaSheet{entity: "media_player.den"},
		dashClimate: &climateSheet{entity: "climate.hall"},
		dashFan:     &fanSheet{entity: "fan.bedroom"},
		dashLibrary: &librarySheet{},
	}

	s := scene{phase: "idle"}
	d.dashScene(&s, false)

	if d.dash {
		t.Error("timed-out dashboard stayed active")
	}
	if !s.showDash {
		t.Error("expected idle drawn dashboard to remain shown after timeout")
	}
	if got := f.ActivePath(); got != "" {
		t.Errorf("ActivePath after timeout = %q, want empty", got)
	}
	if d.dashColor != nil || d.dashMedia != nil || d.dashClimate != nil || d.dashFan != nil || d.dashLibrary != nil {
		t.Errorf("timeout left popup sheets set on Display: color=%v media=%v climate=%v fan=%v library=%v",
			d.dashColor != nil, d.dashMedia != nil, d.dashClimate != nil, d.dashFan != nil, d.dashLibrary != nil)
	}
	if s.dashColor != nil || s.dashMedia != nil || s.dashClimate != nil || s.dashFan != nil || s.dashLibrary != nil {
		t.Errorf("timeout left popup sheets in scene: color=%v media=%v climate=%v fan=%v library=%v",
			s.dashColor != nil, s.dashMedia != nil, s.dashClimate != nil, s.dashFan != nil, s.dashLibrary != nil)
	}
}
