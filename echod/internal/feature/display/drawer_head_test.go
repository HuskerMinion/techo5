//go:build !dot && !spot

package display

import (
	"bytes"
	"image"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
)

// The drawer's frame before its rows, kept from frame to frame over the page kept under it, gives the
// very pixels and zones drawing it afresh gives: as its rows scroll, over the clock and the dashboard,
// for its tabs, a tab with none, and past underFor; and nothing of it is kept with the drawer away.
func TestTheDrawerKeptOverItsPageIsTheSame(t *testing.T) {
	keepPalette(t)
	oldPreview := skinPreview
	t.Cleanup(func() { skinPreview = oldPreview })
	var stations []string
	for i := range 30 {
		stations = append(stations, "Station "+strconv.Itoa(i))
	}
	at := time.Date(2026, 10, 4, 14, 7, 0, 0, time.Local)
	for _, skin := range []string{"", skinFieldNotes} {
		skinPreview = skin
		applyTheme(current())
		for _, dash := range []bool{false, true} {
			sceneAt := func(now time.Time, tab, scroll int, radio bool) scene {
				s := scene{now: now, phase: "idle", showDrawer: true, drawerTab: tab, drawerScroll: scroll}
				if dash {
					s.showDash, s.dashMode, s.drawn = true, config.DashboardDrawn, skinCardsPreviewDashboard()
				}
				if radio {
					s.radio = home.Radio{Configured: true, Source: config.RadioOwn, Sources: 3, Playing: true, Now: stations[2], Stations: stations}
				}
				return s
			}
			draw := func(r *renderer, s scene) ([]byte, []zone) {
				r.draw(s)
				r.zmu.Lock()
				z := append([]zone(nil), r.zones...)
				r.zmu.Unlock()
				return append([]byte(nil), r.dst.Pix...), z
			}
			r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
			steps := []struct {
				after       time.Duration
				tab, scroll int
				radio       bool
			}{
				{0, drawerRadio, 0, true}, {0, drawerRadio, 40, true}, {0, drawerRadio, 333, true},
				{0, drawerCameras, 0, true}, {0, drawerRadio, 12, false}, {0, drawerRadio, 90, true},
				{underFor + 100*time.Millisecond, drawerRadio, 90, true}, {underFor + 200*time.Millisecond, drawerRadio, 7, true},
			}
			for i, st := range steps {
				s := sceneAt(at.Add(st.after), st.tab, st.scroll, st.radio)
				got, gotZones := draw(r, s)
				want, wantZones := draw(newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh))), s)
				if !bytes.Equal(got, want) {
					t.Fatalf("skin %q dashboard %v step %d: the drawer kept over its page is not the drawer drawn", skin, dash, i)
				}
				if !reflect.DeepEqual(gotZones, wantZones) {
					t.Fatalf("skin %q dashboard %v step %d: the kept drawer's zones are not the drawn one's", skin, dash, i)
				}
			}
			if r.drawerHead.pix == nil {
				t.Fatal("nothing of the drawer was kept")
			}
			r.draw(scene{now: at, phase: "idle"})
			if r.drawerHead.pix != nil {
				t.Fatal("the drawer's frame stayed kept with the drawer away")
			}
		}
	}
}
