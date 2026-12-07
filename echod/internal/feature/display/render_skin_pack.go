//go:build !dot && !spot

package display

import (
	"errors"
	"fmt"
	"image"
	"image/color"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/timer"
	"github.com/HuskerMinion/techo5/echod/internal/lib/skinpack"
)

// renderSkinMu serializes RenderSkinPack so concurrent preview calls cannot race on the temporary
// global skin state.
var renderSkinMu sync.Mutex

// RenderSkinPack draws a skin pack on a Show (show5 or show8) with the device's own layout code,
// returning images keyed by view name: "clock" (classic home clock), "dashboard" (drawn dashboard),
// "settings" (a settings sheet), and "drawer". It is called from the fake daemon (and tests) only,
// never from the running daemon, so temporarily swapping addonSkinsNow, skinPreview, and the
// package palette and restoring them via defer is safe.
func RenderSkinPack(screen string, p *skinpack.Pack) (map[string]*image.RGBA, error) {
	size, ok := AddonScreens[screen]
	if !ok || screen == "spot" {
		return nil, fmt.Errorf("display: a skin is drawn for show5 or show8, not %q", screen)
	}
	if p == nil {
		return nil, errors.New("display: a skin pack is required")
	}

	renderSkinMu.Lock()
	defer renderSkinMu.Unlock()

	const previewID = addonSkinPrefix + "preview"
	cp := *p
	cp.ID = previewID
	all := make([]skinChoice, 0, len(skins)+1)
	all = append(all, skins...)
	all = append(all, skinChoice{label: cp.Name, value: previewID, font: cp.Font})
	t := &addonSkinTable{
		all:   all,
		looks: map[string]skinLook{previewID: packLook(&cp)},
		packs: map[string]*skinpack.Pack{previewID: &cp},
	}

	skinKeptDrop() // another pack's frost and pictures, drawn under this one's cards
	defer skinKeptDrop()
	oldTable := addonSkinsNow.Swap(t)
	oldPreview := skinPreview
	skinPreview = previewID
	defer func() {
		addonSkinsNow.Store(oldTable)
		skinPreview = oldPreview
		applyTheme(current())
	}()
	applyTheme(current())

	at := time.Date(2026, 10, 4, 14, 7, 0, 0, time.Local)
	weather := home.Weather{Condition: "partlycloudy", Temp: "72°", Humidity: "48%"}
	timers := []timer.Countdown{
		{ID: "t1", Name: "Sourdough", Left: 12*time.Minute + 34*time.Second, Total: 30 * time.Minute, Active: true, Local: true},
		{ID: "t2", Name: "Tea", Left: 2*time.Minute + 15*time.Second, Total: 5 * time.Minute, Active: true, Local: true},
	}

	out := map[string]*image.RGBA{
		"clock":     renderSkinClock(size, at, weather, timers),
		"dashboard": renderSkinDashboard(size, at),
		"settings":  renderSkinSettings(size, &cp),
		"drawer":    renderSkinDrawer(size, at, weather),
	}
	if skinFilterFor(size.X, size.Y) != nil {
		for k, img := range out {
			out[k] = skinnedCopy(img, false)
		}
	}
	return out, nil
}

// renderSkinClock draws the classic home clock view for a skin preview.
func renderSkinClock(size image.Point, at time.Time, weather home.Weather, timers []timer.Countdown) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, size.X, size.Y))
	newRenderer(img).draw(scene{
		now:     at,
		phase:   "idle",
		weather: weather,
		timers:  timers,
		style:   styleFacts{kind: styleClassic, chosen: true},
	})
	return img
}

// renderSkinDashboard draws the drawn dashboard view for a skin preview.
func renderSkinDashboard(size image.Point, at time.Time) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, size.X, size.Y))
	newRenderer(img).draw(scene{
		now:      at,
		phase:    "idle",
		showDash: true,
		dashMode: config.DashboardDrawn,
		drawn:    skinPreviewDashboard(),
	})
	return img
}

// renderSkinSettings draws a sample Display settings sheet for a skin preview.
func renderSkinSettings(size image.Point, p *skinpack.Pack) *image.RGBA {
	fontLabel := "Google Sans Flex"
	if p.Font != "" {
		fontLabel = p.Font
	}
	img := image.NewRGBA(image.Rect(0, 0, size.X, size.Y))
	newRenderer(img).settingsPage(catDisplay, cardView{
		title: categoryTitles[catDisplay],
		blurb: categoryBlurbs[catDisplay],
		rows: []settingRow{
			{id: "skin", label: "Screen skin", kind: ctlChoice, value: p.Name},
			{id: "bright", label: "Brightness", kind: ctlStepper, value: "80%"},
			{id: "night", label: "Night clock", sub: "Dim the screen after bedtime", kind: ctlToggle, on: true},
			{id: "font", label: "Font", kind: ctlChoice, value: fontLabel},
			{id: "weather", label: "Weather", kind: ctlToggle, on: false},
		},
	}, nil, 0)
	return img
}

// renderSkinDrawer draws the radio drawer over the idle clock for a skin preview.
func renderSkinDrawer(size image.Point, at time.Time, weather home.Weather) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, size.X, size.Y))
	newRenderer(img).draw(scene{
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
	return img
}

// skinPreviewDashboard returns a sample drawn dashboard with lights, switches, climate rows, a
// power graph, and a solar gauge so a skin preview exercises every card type.
func skinPreviewDashboard() dashboard.Drawn {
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
