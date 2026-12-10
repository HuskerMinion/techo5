//go:build !dot && !spot

package display

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/timer"
)

// Behind the clock the ring stays dim enough that the skin's words, quiet ones too, keep 4.5:1 over
// every pixel of it,
// and it is drawn the same all through a minute, so the backdrop costs no frames of its own.
func TestJarvisBackdropKeepsTheClockReadable(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	old := skinPreview
	t.Cleanup(func() { skinPreview = old; applyTheme(current()) })
	skinPreview = skinJarvis
	applyTheme(current())

	at := time.Date(2026, 12, 10, 20, 15, 5, 0, time.Local)
	draw := func(now time.Time) *image.RGBA {
		img := image.NewRGBA(image.Rect(0, 0, show8Wide, show8High))
		r := newRenderer(img)
		fillCanvas(img, walnut)
		r.jarvisBackdrop(scene{now: now, phase: "idle", style: styleFacts{kind: styleClassic, chosen: true}})
		return img
	}
	img := draw(at)
	lit := 0
	// The ring's square, where the clock is: the grid's brackets in the corners are clear of the words.
	high := show8High
	reach := int(float64(high) * 0.36 * jarvisReach)
	for y := show8High/2 - reach; y < show8High/2+reach; y++ {
		for x := show8Wide/2 - reach; x < show8Wide/2+reach; x++ {
			c := img.RGBAAt(x, y)
			if c != walnut {
				lit++
			}
			if got := min(contrast(cream, c), contrast(dim, c)); got < 4.5 {
				t.Fatalf("(%d, %d) is %v: the words on it at %.1f:1", x, y, c, got)
			}
		}
	}
	if lit == 0 {
		t.Fatal("nothing drawn behind the clock")
	}
	if later := draw(at.Add(50 * time.Second)); string(later.Pix) != string(img.Pix) {
		t.Error("the backdrop moved within the minute")
	}
	if next := draw(at.Add(time.Minute)); string(next.Pix) == string(img.Pix) {
		t.Error("the ring stood still from one minute to the next")
	}
}

// TestJarvisSkinPreviews renders the Jarvis skin on the Show 8: the home clock with its ring and a
// timer, the analog clock with the small ring, the drawn dashboard, the settings, the drawer and a
// voice turn in the skin. With SHOW_PREVIEW set, each is written there as skin-jarvis-*.png.
func TestJarvisSkinPreviews(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	old := skinPreview
	t.Cleanup(func() {
		skinPreview = old
		_ = config.Set().Screen().TimerStyle(timerLine)
		applyTheme(current())
	})
	skinPreview = skinJarvis
	applyTheme(current())

	at := time.Date(2026, 12, 10, 20, 15, 0, 0, time.Local)
	weather := home.Weather{Condition: "clear-night", Temp: "38°", Humidity: "71%"}
	timers := []timer.Countdown{
		{ID: "t1", Name: "Pizza", Left: 7*time.Minute + 12*time.Second, Total: 12 * time.Minute, Active: true, Local: true},
	}
	save := func(name string, img *image.RGBA) {
		dir := os.Getenv("SHOW_PREVIEW")
		if dir == "" {
			return
		}
		f, err := os.Create(filepath.Join(dir, "skin-jarvis-"+name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	draw := func(name string, s scene) {
		img := image.NewRGBA(image.Rect(0, 0, show8Wide, show8High))
		jarvisState.set = false
		newRenderer(img).draw(s)
		save(name, img)
	}

	draw("clock", scene{now: at, phase: "idle", weather: weather, style: styleFacts{kind: styleClassic, chosen: true}})
	draw("clock-analog", scene{now: at, phase: "idle", weather: weather, style: styleFacts{kind: styleAnalog, chosen: true}})
	_ = config.Set().Screen().TimerStyle(timerBanner)
	draw("clock-timer", scene{now: at, phase: "idle", weather: weather, timers: timers, style: styleFacts{kind: styleClassic, chosen: true}})
	_ = config.Set().Screen().TimerStyle(timerLine)
	draw("dash", scene{now: at, phase: "idle", showDash: true, dashMode: config.DashboardDrawn, drawn: skinCardsPreviewDashboard()})
	draw("drawer", scene{now: at, phase: "idle", weather: weather, showDrawer: true, drawerTab: drawerRadio,
		radio: home.Radio{Configured: true, Source: config.RadioFavorites, Stations: []string{"Jazz FM", "Classic Rock", "News"}, Now: "Jazz FM", Playing: true}})
	listen, listenPk := eqVoice(0.62, 1)
	draw("turn-listening", scene{now: at, phase: "listening", eq: &eqView{level: listen, peak: listenPk, style: "jarvis", phase: "listening"}})

	img := image.NewRGBA(image.Rect(0, 0, show8Wide, show8High))
	newRenderer(img).settingsPage(catDisplay, cardView{
		title: categoryTitles[catDisplay],
		blurb: categoryBlurbs[catDisplay],
		rows: []settingRow{
			{id: "skin", label: "Screen skin", kind: ctlChoice, value: "Jarvis"},
			{id: "bright", label: "Brightness", kind: ctlStepper, value: "80%"},
			{id: "night", label: "Night clock", sub: "Dim the screen after bedtime", kind: ctlToggle, on: true},
			{id: "font", label: "Font", kind: ctlChoice, value: "Saira"},
			{id: "weather", label: "Weather", kind: ctlToggle, on: false},
		},
	}, nil, 0)
	save("settings", img)
}
