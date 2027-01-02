//go:build !dot && !spot

package display

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
)

func TestConfigurableDrawerTabs(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	useHost(t, &fakeHost{})
	base := availableTabIDs(false)
	if got := shownTabIDs(); !slices.Equal(got, base) {
		t.Fatalf("default drawer changed from %v to %v", base, got)
	}
	if err := config.Set().Screen().DrawerTabs([]string{config.DrawerRadio, config.DrawerAnnounce}, []string{config.DrawerCameras, config.DrawerCall}); err != nil {
		t.Fatal(err)
	}
	want := []int{drawerRadio}
	if slices.Contains(base, drawerAnnounce) {
		want = append(want, drawerAnnounce)
	}
	if got := shownTabIDs(); !slices.Equal(got, want) {
		t.Fatalf("custom drawer has %v, want %v", got, want)
	}
	if got := visibleDrawerTab(drawerCameras, shownTabIDs()); got != drawerRadio {
		t.Fatalf("a hidden tab opened %d, want Radio", got)
	}
	if got := visibleDrawerTab(-1, shownTabIDs()); got != drawerRadio {
		t.Fatalf("initial tab is %d, want Radio", got)
	}
	if len(want) > 1 && visibleDrawerTab(drawerAnnounce, shownTabIDs()) != drawerAnnounce {
		t.Error("a still visible tab was not kept")
	}
	if err := config.Set().Screen().DrawerTabs([]string{config.DrawerTodo}, []string{config.DrawerCameras, config.DrawerRadio, config.DrawerAnnounce, config.DrawerCall, config.DrawerAddons}); err != nil {
		t.Fatal(err)
	}
	if got := shownTabIDs(); !slices.Equal(got, []int{drawerRadio}) {
		t.Fatalf("unavailable-only preference leaves %v, want Radio", got)
	}
}

// Draw the reordered drawer through the real renderer and check its actual touch zones on all
// Show sizes. SHOW_PREVIEW can also save the German Show 5 example for visual review.
func TestCustomDrawerRenders(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	useHost(t, &fakeHost{})
	previewFont(t)
	if err := config.Set().Screen().Language("de"); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Screen().DrawerTabs([]string{config.DrawerRadio, config.DrawerAnnounce}, []string{config.DrawerCameras, config.DrawerCall}); err != nil {
		t.Fatal(err)
	}
	wantTabs := []int{drawerRadio}
	if hasMicrophone() {
		wantTabs = append(wantTabs, drawerAnnounce)
	}
	s := scene{now: time.Date(2027, 1, 2, 14, 7, 0, 0, time.Local), phase: "idle", showDrawer: true, drawerTab: drawerRadio,
		weather: home.Weather{Condition: "cloudy", Temp: "3°"},
		radio:   home.Radio{Configured: true, Source: config.RadioLocal, Stations: []string{"104.6 RTL Berlin", "barba radio", "80s80s Radio", "90s90s Hits", "ENERGY Berlin"}}}
	for _, size := range []image.Point{{X: showWide, Y: showHigh}, {X: show8Wide, Y: show8High}, {X: skylightWide, Y: skylightHigh}} {
		r := newRenderer(image.NewRGBA(image.Rectangle{Max: size}))
		r.draw(s)
		var tabs []int
		for _, z := range r.zones {
			if z.kind == zoneTab {
				tabs = append(tabs, z.opt)
				if !z.r.In(r.dst.Rect) {
					t.Errorf("drawer tab %d outside %v", z.opt, size)
				}
			}
		}
		if !slices.Equal(tabs, wantTabs) {
			t.Errorf("on %v, rendered tab touch targets %v, want %v", size, tabs, wantTabs)
		}
		if dir := os.Getenv("SHOW_PREVIEW"); dir != "" && size.X == showWide {
			f, err := os.Create(filepath.Join(dir, "drawer-custom-de.png"))
			if err != nil {
				t.Fatal(err)
			}
			if err := png.Encode(f, r.dst); err != nil {
				f.Close()
				t.Fatal(err)
			}
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
		}
	}
}
