//go:build !dot

package display

import (
	"path/filepath"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
)

// The photos' rows offer pairs where the screen has halves, the date for every source (#502), and
// Immich's own rows only for an Immich source.
func TestImmichPhotoRows(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	ids := func() map[string]bool {
		out := map[string]bool{}
		for _, r := range slideshowRows(false) {
			out[r.id] = true
		}
		return out
	}
	if err := config.Set().Home().Slideshow(config.Slideshow{Mode: config.SlideshowScreensaver, Source: home.LocalPhotos}); err != nil {
		t.Fatal(err)
	}
	got := ids()
	if !got["photocaption"] || got["immichfav"] {
		t.Errorf("photos on the device: %v, want the date and none of Immich's rows", got)
	}
	if got["photopairs"] != home.PairsHere() {
		t.Errorf("photo pairs offered %v on a screen where they are %v", got["photopairs"], home.PairsHere())
	}
	if err := config.Set().Home().Slideshow(config.Slideshow{Mode: config.SlideshowScreensaver, Source: home.ImmichAll}); err != nil {
		t.Fatal(err)
	}
	got = ids()
	if !got["photocaption"] || !got["immichfav"] {
		t.Errorf("no Immich rows for an Immich source: %v", got)
	}
}

// Photo countdown is a row with the photos' own, off at first, and a tap turns it on and off (#656).
func TestThePhotoCountdownRow(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	if err := config.Set().Home().Slideshow(config.Slideshow{Mode: config.SlideshowScreensaver, Source: home.LocalPhotos}); err != nil {
		t.Fatal(err)
	}
	row := func() (settingRow, bool) {
		for _, r := range slideshowRows(false) {
			if r.id == "photocountdown" {
				return r, true
			}
		}
		return settingRow{}, false
	}
	r, ok := row()
	if !ok || r.kind != ctlToggle || r.on {
		t.Fatalf("the row is %+v (there: %v), want a switch, off", r, ok)
	}
	d := &Display{}
	d.rowTap("photocountdown", partMain, 0)
	if r, _ := row(); !r.on || !config.Get().Home.Slideshow.Countdown {
		t.Error("a tap did not turn it on")
	}
	d.rowTap("photocountdown", partMain, 0)
	if r, _ := row(); r.on || config.Get().Home.Slideshow.Countdown {
		t.Error("a second tap did not turn it off")
	}
}

// The Time per photo row says the time in force, also one Home Assistant set that is not in its list
// (#1212), and the list then marks none.
func TestTimePerPhotoRowSaysTheRealTime(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	for _, c := range []struct {
		seconds int
		want    string
		cur     int
	}{{15, "15 seconds", 0}, {20, "20 seconds", -1}, {60, "1 minute", 2}, {90, "90 seconds", -1}, {600, "10 minutes", -1}, {3600, "1 hour", 6}} {
		s := config.Get().Home.Slideshow
		s.EverySeconds = c.seconds
		if err := config.Set().Home().Slideshow(s); err != nil {
			t.Fatal(err)
		}
		if got := everyLabel(home.Get().SlideshowEvery()); got != c.want {
			t.Errorf("%d s: %q, want %q", c.seconds, got, c.want)
		}
		if p, ok := pickerFor("photoevery", sheetView{}); !ok || p.cur != c.cur {
			t.Errorf("%d s: the list marks %d, want %d", c.seconds, p.cur, c.cur)
		}
	}
}
