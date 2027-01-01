//go:build !dot && !spot

package display

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/timer"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
)

// TestSkinCardsPreviews renders the drawn dashboard (in each of the four on styles) and a settings
// sheet under a test skin pack exercising every stage-1 card field (colors.card, colors.on,
// gradient fill, 1.5px outline, radius 6, shadow 0.5). With SHOW_PREVIEW set, each PNG is written
// there for visual review.
func TestSkinCardsPreviews(t *testing.T) {
	dir := os.Getenv("SHOW_PREVIEW")
	t.Cleanup(func() { applyTheme(current()) })

	at := time.Date(2026, 10, 4, 14, 7, 0, 0, time.Local)
	dash := skinCardsPreviewDashboard()

	manifestFor := func(id, style string) string {
		return `{
			"skin": 1,
			"id": "` + id + `",
			"name": "Card Preview",
			"colors": {
				"ground": "#101824",
				"accent": "#f4c45a",
				"text": "#f5f7fa",
				"dim": "#b8c4d4",
				"rules": "#4f6d94",
				"card": "#1e2e44",
				"on": "#52e07c"
			},
			"card": {
				"radius": 6,
				"outline": 1.5,
				"fill": "gradient",
				"gradient": "#131f30",
				"shadow": 0.5
			},
			"on": { "style": "` + style + `" }
		}`
	}

	writePNG := func(name string, img *image.RGBA) {
		if dir == "" {
			return
		}
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, img); err != nil {
			f.Close()
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}

	for _, style := range []string{"fill", "outline", "glow", "brightness"} {
		t.Run("dash-"+style, func(t *testing.T) {
			installTestSkinPack(t, manifestFor("prev"+style, style), nil)
			applyTheme(current())
			img := image.NewRGBA(image.Rect(0, 0, showWide, showHigh))
			r := newRenderer(img)
			r.draw(scene{
				now:      at,
				phase:    "idle",
				showDash: true,
				dashMode: config.DashboardDrawn,
				drawn:    dash,
			})
			writePNG("skin-cards-dash-"+style+".png", img)
		})
	}

	t.Run("settings", func(t *testing.T) {
		installTestSkinPack(t, manifestFor("prevsettings", "fill"), nil)
		applyTheme(current())
		img := image.NewRGBA(image.Rect(0, 0, showWide, showHigh))
		r := newRenderer(img)
		r.settingsPage(catDisplay, cardView{
			title: categoryTitles[catDisplay],
			blurb: categoryBlurbs[catDisplay],
			rows: []settingRow{
				{id: "skin", label: "Screen skin", kind: ctlChoice, value: "Card Preview"},
				{id: "bright", label: "Brightness", kind: ctlStepper, value: "80%"},
				{id: "night", label: "Night clock", sub: "Dim the screen after bedtime", kind: ctlToggle, on: true},
				{id: "font", label: "Font", kind: ctlChoice, value: "Inter"},
				{id: "weather", label: "Weather", kind: ctlToggle, on: false},
			},
		}, nil, 0)
		writePNG("skin-cards-settings.png", img)
	})
}

// TestFieldNotesPreviews renders the Field notes built-in skin across the home clock (classic with
// a timer banner, weather with a next-up calendar card, and dashboard with upcoming events), the
// calendar page, the settings sheet, the drawer, and the drawn dashboard. With SHOW_PREVIEW set,
// each PNG is written there as skin-fieldnotes-*.png.
func TestFieldNotesPreviews(t *testing.T) {
	dir := os.Getenv("SHOW_PREVIEW")
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	oldPreview := skinPreview
	t.Cleanup(func() {
		skinPreview = oldPreview
		_ = config.Set().Screen().TimerStyle(timerLine)
		applyTheme(current())
	})

	skinPreview = skinFieldNotes
	applyTheme(current())

	at := time.Date(2026, 10, 4, 14, 7, 0, 0, time.Local)
	weather := home.Weather{Condition: "partlycloudy", Temp: "72°", Humidity: "48%"}
	forecast := []hass.Day{
		{When: at, Condition: "partlycloudy", High: 75, Low: 54, HasHigh: true, HasLow: true, Rain: 10},
		{When: at.AddDate(0, 0, 1), Condition: "sunny", High: 78, Low: 55, HasHigh: true, HasLow: true, Rain: 0},
		{When: at.AddDate(0, 0, 2), Condition: "cloudy", High: 70, Low: 52, HasHigh: true, HasLow: true, Rain: 20},
		{When: at.AddDate(0, 0, 3), Condition: "rainy", High: 64, Low: 49, HasHigh: true, HasLow: true, Rain: 70},
		{When: at.AddDate(0, 0, 4), Condition: "sunny", High: 72, Low: 51, HasHigh: true, HasLow: true, Rain: 5},
	}
	events := []hass.Event{
		{
			Calendar: "calendar.home",
			Summary:  "Field notes review",
			Start:    at.Add(35 * time.Minute),
			End:      at.Add(95 * time.Minute),
		},
		{
			Calendar: "calendar.work",
			Summary:  "Dinner with friends",
			Start:    at.Add(4 * time.Hour),
			End:      at.Add(6 * time.Hour),
		},
	}
	timers := []timer.Countdown{
		{ID: "t1", Name: "Sourdough", Left: 12*time.Minute + 34*time.Second, Total: 30 * time.Minute, Active: true, Local: true},
		{ID: "t2", Name: "Tea", Left: 2*time.Minute + 15*time.Second, Total: 5 * time.Minute, Active: true, Local: true},
	}

	writePNG := func(name string, img *image.RGBA) {
		if dir == "" {
			return
		}
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, img); err != nil {
			f.Close()
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("clock-classic", func(t *testing.T) {
		_ = config.Set().Screen().TimerStyle(timerBanner)
		img := image.NewRGBA(image.Rect(0, 0, showWide, showHigh))
		r := newRenderer(img)
		r.draw(scene{
			now:     at,
			phase:   "idle",
			weather: weather,
			timers:  timers,
			style:   styleFacts{kind: styleClassic, chosen: true},
		})
		writePNG("skin-fieldnotes-clock-classic.png", img)
	})

	t.Run("clock-weather", func(t *testing.T) {
		_ = config.Set().Screen().TimerStyle(timerCorner)
		img := image.NewRGBA(image.Rect(0, 0, showWide, showHigh))
		r := newRenderer(img)
		r.draw(scene{
			now:     at,
			phase:   "idle",
			weather: weather,
			timers:  timers[:1],
			style:   styleFacts{kind: styleWeather, chosen: true, days: forecast},
			nextUp: &nextUpCard{
				ev:    events[0],
				color: color.RGBA{0x1d, 0x4f, 0x91, 0xff},
				then:  &events[1],
			},
		})
		writePNG("skin-fieldnotes-clock-weather.png", img)
	})

	t.Run("clock-dashboard", func(t *testing.T) {
		_ = config.Set().Screen().TimerStyle(timerBanner)
		img := image.NewRGBA(image.Rect(0, 0, showWide, showHigh))
		r := newRenderer(img)
		r.draw(scene{
			now:     at,
			phase:   "idle",
			weather: weather,
			timers:  timers[:1],
			style: styleFacts{
				kind:     styleDashboard,
				chosen:   true,
				days:     forecast,
				next:     events,
				calOrder: []string{"calendar.home", "calendar.work"},
			},
		})
		writePNG("skin-fieldnotes-clock-dashboard.png", img)
	})

	t.Run("calendar", func(t *testing.T) {
		img := image.NewRGBA(image.Rect(0, 0, showWide, showHigh))
		r := newRenderer(img)
		r.draw(scene{
			now:          at,
			phase:        "idle",
			showCalendar: true,
			cal: calendarView{
				month:    time.Date(at.Year(), at.Month(), 1, 0, 0, 0, 0, at.Location()),
				events:   events,
				loaded:   true,
				names:    map[string]string{"calendar.home": "Home", "calendar.work": "Work"},
				order:    []string{"calendar.home", "calendar.work"},
				now:      at,
				forecast: forecast,
			},
		})
		writePNG("skin-fieldnotes-calendar.png", img)
	})

	t.Run("settings", func(t *testing.T) {
		img := image.NewRGBA(image.Rect(0, 0, showWide, showHigh))
		r := newRenderer(img)
		r.settingsPage(catDisplay, cardView{
			title: categoryTitles[catDisplay],
			blurb: categoryBlurbs[catDisplay],
			rows: []settingRow{
				{id: "skin", label: "Screen skin", kind: ctlChoice, value: "Field notes"},
				{id: "bright", label: "Brightness", kind: ctlStepper, value: "80%"},
				{id: "night", label: "Night clock", sub: "Dim the screen after bedtime", kind: ctlToggle, on: true},
				{id: "font", label: "Font", kind: ctlChoice, value: "Google Sans Flex"},
				{id: "weather", label: "Weather", kind: ctlToggle, on: false},
			},
		}, nil, 0)
		writePNG("skin-fieldnotes-settings.png", img)
	})

	t.Run("drawer", func(t *testing.T) {
		img := image.NewRGBA(image.Rect(0, 0, showWide, showHigh))
		r := newRenderer(img)
		r.draw(scene{
			now:        at,
			phase:      "idle",
			weather:    weather,
			showDrawer: true,
			drawerTab:  drawerRadio,
			radio: home.Radio{
				Configured: true,
				Source:     config.RadioFavorites,
				Stations:   []string{"KEXP 90.3", "SomaFM Groove Salad", "BBC Radio 6 Music"},
				Now:        "KEXP 90.3",
				Playing:    true,
			},
		})
		writePNG("skin-fieldnotes-drawer.png", img)
	})

	t.Run("dash", func(t *testing.T) {
		img := image.NewRGBA(image.Rect(0, 0, showWide, showHigh))
		r := newRenderer(img)
		r.draw(scene{
			now:      at,
			phase:    "idle",
			showDash: true,
			dashMode: config.DashboardDrawn,
			drawn:    skinCardsPreviewDashboard(),
		})
		writePNG("skin-fieldnotes-dash.png", img)
	})
}

func skinCardsPreviewDashboard() dashboard.Drawn {
	return dashboard.Drawn{
		Theme: dashboard.Theme{
			Set:        true,
			Background: color.RGBA{0x1c, 0x1c, 0x1c, 0xff},
			Card:       color.RGBA{0x2c, 0x2c, 0x2c, 0xff},
			Text:       color.RGBA{0xf0, 0xf0, 0xf0, 0xff},
			Sub:        color.RGBA{0xa0, 0xa0, 0xa0, 0xff},
			Accent:     color.RGBA{0x03, 0xa9, 0xf4, 0xff},
			Active:     color.RGBA{0xff, 0xc1, 0x07, 0xff},
			Radius:     12,
		},
		Sections: []dashboard.Section{
			{
				Blocks: []dashboard.Block{
					{Heading: "Living room", Right: "72°"},
					{
						Tiles: []dashboard.Tile{
							{
								Entity: "light.floor_lamp",
								Name:   "Floor lamp",
								Icon:   "floor-lamp",
								Value:  "On · 65%",
								On:     true,
								Adjust: &dashboard.Adjust{Entity: "light.floor_lamp", Kind: "brightness", Value: 65, Min: 0, Max: 100, Step: 5},
							},
							{
								Entity: "light.desk",
								Name:   "Desk lamp",
								Icon:   "desk-lamp",
								Value:  "On · 35%",
								On:     true,
								Color:  color.RGBA{0xf4, 0xc4, 0x5a, 0xff},
								Adjust: &dashboard.Adjust{Entity: "light.desk", Kind: "brightness", Value: 35, Min: 0, Max: 100, Step: 5},
							},
							{
								Entity: "switch.coffee",
								Name:   "Coffee",
								Icon:   "coffee-maker",
								Value:  "On",
								On:     true,
							},
							{
								Entity: "light.porch",
								Name:   "Porch",
								Icon:   "coach-lamp",
								Value:  "Off",
								On:     false,
							},
						},
					},
					{
						Title: "Climate",
						Rows: []dashboard.Tile{
							{Name: "Living room", Icon: "thermometer", Value: "72°"},
							{Name: "Fan", Icon: "fan", Value: "On", On: true, Switch: true},
						},
					},
				},
			},
			{
				Blocks: []dashboard.Block{
					{Heading: "Energy"},
					{
						Graph: &dashboard.Graph{
							Name:   "Power draw",
							Icon:   "flash",
							Value:  "420 W",
							Points: []float64{310, 340, 390, 410, 380, 450, 420},
						},
					},
					{
						Gauge: &dashboard.Gauge{
							Name:     "Solar",
							Value:    "68%",
							Frac:     0.68,
							Severity: "green",
						},
					},
				},
			},
		},
	}
}
