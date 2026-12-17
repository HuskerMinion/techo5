//go:build panel

package display

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/alarm"
	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/phone"
	"github.com/HuskerMinion/techo5/echod/internal/feature/remind"
	"github.com/HuskerMinion/techo5/echod/internal/feature/tessera"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/screen"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/touch"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
	"github.com/HuskerMinion/techo5/echod/internal/lib/panelscreen"
	"github.com/HuskerMinion/techo5/echod/internal/lib/panelscreen/panelfake"
)

// portraitDisplay is a display on dev as Start leaves it: the renderer made for the device's canvas.
// What the portrait code keeps for the process is put back when the test ends.
func portraitDisplay(t *testing.T, dev *screen.Device) *Display {
	t.Helper()
	d := &Display{dev: dev, r: newRenderer(dev.Canvas()), poke: make(chan struct{}, 1), on: true}
	wide, pw := glowWide.Load(), panelWide.Load()
	told := tellScreenSize
	tellScreenSize = func(int, int, int, int, int, int) {}
	t.Cleanup(func() {
		port.mu.Lock()
		port.dev, port.band, port.tall = nil, nil, nil
		port.mu.Unlock()
		port.dropped.Store(false)
		portLook.Store(nil)
		panelscreen.OnDrop(nil)
		touch.SetFrame(0, 0)
		glowWide.Store(wide)
		panelWide.Store(pw)
		tellScreenSize = told
	})
	d.portraitBegin()
	return d
}

// aim is portraitAim until it settles, as the frame loop makes a frame again when the target changed;
// it reports whether it changed.
func aim(t *testing.T, d *Display, s *scene) bool {
	t.Helper()
	changed := d.portraitAim(s)
	if changed && d.portraitAim(s) {
		t.Fatal("portraitAim changed the target twice for one scene")
	}
	return changed
}

func streamedScene(at time.Time) scene {
	return scene{now: at, phase: "idle", showDash: true, dashMode: config.DashboardStreamed, dash: dashboard.View{Ready: true}}
}

// portraitTesseraLayout fills a cols by rows portrait grid with realistic tiles across two pages so
// both top bar, tile rows from top to foot, and page dots are exercised.
func portraitTesseraLayout(cols, rows int) *tessera.Layout {
	slot := func(n int) *int { return &n }
	tiles := []tessera.Tile{
		{I: 0, Slot: slot(0), Entity: "light.living_room", Name: "Living Room", State: "on",
			A: json.RawMessage(`{"brightness":204}`), O: json.RawMessage(`{"size":"wide"}`)},
		{I: 1, Slot: slot(2), Entity: "switch.lamp", Name: "Lamp", State: "off",
			A: json.RawMessage(`{}`), O: json.RawMessage(`{}`)},
		{I: 2, Slot: slot(3), Entity: "climate.hall", Name: "Hallway", State: "heat",
			A: json.RawMessage(`{"temperature":21,"current_temperature":20,"min_temp":15,"max_temp":28,"target_temp_step":0.5,"hvac_modes":["off","heat"]}`),
			O: json.RawMessage(`{"size":"square","controls":"setpoint_mode"}`)},
		{I: 3, Slot: slot(5), Entity: "sensor.outside", Name: "Outside", State: "18",
			A: json.RawMessage(`{"unit_of_measurement":"°C"}`), O: json.RawMessage(`{}`)},
		{I: 4, Slot: slot(8), Entity: "sensor.humidity", Name: "Humidity", State: "46",
			A: json.RawMessage(`{"unit_of_measurement":"%"}`), O: json.RawMessage(`{}`)},
		{I: 5, Slot: slot(9), Entity: "media_player.den", Name: "Den", State: "playing",
			A: json.RawMessage(`{"media_title":"Morning Coffee","media_artist":"Blue Note"}`),
			O: json.RawMessage(`{"size":"wide","controls":"playback"}`)},
		{I: 6, Slot: slot(11), Entity: "light.kitchen", Name: "Kitchen", State: "on",
			A: json.RawMessage(`{"brightness":255}`), O: json.RawMessage(`{}`)},
	}
	if cols*rows >= 15 {
		tiles = append(tiles,
			tessera.Tile{I: 7, Slot: slot(12), Entity: "light.porch", Name: "Porch", State: "off",
				A: json.RawMessage(`{}`), O: json.RawMessage(`{}`)},
			tessera.Tile{I: 8, Slot: slot(13), Entity: "switch.kettle", Name: "Kettle", State: "on",
				A: json.RawMessage(`{}`), O: json.RawMessage(`{}`)},
			tessera.Tile{I: 9, Slot: slot(14), Entity: "lock.front_door", Name: "Front Door", State: "locked",
				A: json.RawMessage(`{}`), O: json.RawMessage(`{}`)},
		)
	}
	tiles = append(tiles, tessera.Tile{
		I: len(tiles), Slot: slot(cols * rows), Entity: "switch.fan", Name: "Bedroom Fan", State: "off",
		A: json.RawMessage(`{}`), O: json.RawMessage(`{}`),
	})
	return &tessera.Layout{
		Rev:   "0123456789abcdef",
		Begin: tessera.Begin{Pages: 2, Tiles: len(tiles), Home: 0},
		Pages: []tessera.Page{
			{P: 0, Title: "Home", Items: json.RawMessage(`[{"k":"date"}]`)},
			{P: 1, Title: "Upstairs", Items: json.RawMessage(`[]`)},
		},
		Tiles: tiles,
	}
}

func tesseraScene(at time.Time, cols, rows int) scene {
	return scene{
		now:      at,
		phase:    "idle",
		showDash: true,
		dashMode: config.DashboardTessera,
		tessera:  tessera.Place(portraitTesseraLayout(cols, rows), cols, rows),
		tessOn:   true,
	}
}

// The streamed dashboard and the Tessera page are the tall pages, and only with nothing over them but
// what was checked there; every page draw puts before them, and every card, strip and dialog over
// them, is a band frame.
func TestOnlyTallDashboardsAreTall(t *testing.T) {
	at := time.Date(2026, 12, 11, 14, 7, 0, 0, time.Local)
	if s := streamedScene(at); !tallClear(&s) {
		t.Fatal("the streamed dashboard alone is not tall")
	}
	if s := tesseraScene(at, 3, 4); !tallClear(&s) {
		t.Fatal("the Tessera page alone is not tall")
	}
	// What is checked over streamed stays tall.
	for name, with := range map[string]func(*scene){
		"the drawer":      func(s *scene) { s.showDrawer, s.drawerTab = true, drawerCall },
		"the volume bar":  func(s *scene) { s.showVolume, s.volume, s.volumeOf = true, 12, 30 },
		"the pill":        func(s *scene) { s.muted = true },
		"a lost stream":   func(s *scene) { s.dash.Problem = "lost" },
		"no picture yet":  func(s *scene) { s.dash = dashboard.View{} },
		"the handle off":  func(s *scene) { s.dashHide = true },
		"the night light": func(s *scene) { s.nightDim = true },
	} {
		s := streamedScene(at)
		with(&s)
		if !tallClear(&s) {
			t.Errorf("the streamed dashboard with %s is not tall", name)
		}
	}
	// What is checked over Tessera stays tall, including the dashboard sheets drawn inside
	// dashboardPage (dashColor, dashClimate, dashAlarm, dashMedia, dashFan, dashLibrary); the
	// device's settings screen (showSheet) is a separate page tested in bandCases below.
	for name, with := range map[string]func(*scene){
		"the drawer":      func(s *scene) { s.showDrawer, s.drawerTab = true, drawerCall },
		"the volume bar":  func(s *scene) { s.showVolume, s.volume, s.volumeOf = true, 12, 30 },
		"the pill":        func(s *scene) { s.muted = true },
		"the handle off":  func(s *scene) { s.dashHide = true },
		"the night light": func(s *scene) { s.nightDim = true },
		"a color sheet":   func(s *scene) { s.dashColor = &dashboard.LightColor{Entity: "light.living_room"} },
		"a climate sheet": func(s *scene) { s.dashClimate = &climateView{} },
		"an alarm sheet":  func(s *scene) { s.dashAlarm = &alarmView{} },
		"a media sheet":   func(s *scene) { s.dashMedia = &mediaView{} },
		"a fan sheet":     func(s *scene) { s.dashFan = &fanView{} },
		"a library sheet": func(s *scene) { s.dashLibrary = &libraryView{} },
	} {
		s := tesseraScene(at, 3, 4)
		with(&s)
		if !tallClear(&s) {
			t.Errorf("the Tessera page with %s is not tall", name)
		}
	}
	// Everything else is the band's.
	bandCases := map[string]func(*scene){
		"no dashboard":       func(s *scene) { s.showDash = false },
		"its keyboard":       func(s *scene) { s.dashKbd = dashKeyboard{up: true, kind: "search"} },
		"a drawn dashboard":  func(s *scene) { s.dashMode = config.DashboardDrawn },
		"a ring":             func(s *scene) { s.ring = ringState{timer: "Pasta"} },
		"a call's page":      func(s *scene) { s.call = phone.State{Phase: phone.Ringing, Peer: "104"} },
		"a call's bar":       func(s *scene) { s.call, s.callBar = phone.State{Phase: phone.Talking, Peer: "104"}, callBarStyle(1) },
		"the PIN pad":        func(s *scene) { s.pin.open = true },
		"a browser asking":   func(s *scene) { s.setupAsking = true },
		"a video asking":     func(s *scene) { s.showVideoAsk = true },
		"the sign-in page":   func(s *scene) { s.portal = &portalView{} },
		"Bluetooth pairing":  func(s *scene) { s.bt.Pairing = true },
		"the QR scan":        func(s *scene) { s.qrscan = &qrScanView{} },
		"the Wi-Fi page":     func(s *scene) { s.showWifi = true },
		"the camera test":    func(s *scene) { s.camtest = &camTestView{} },
		"the settings":       func(s *scene) { s.showSheet = true },
		"a camera":           func(s *scene) { s.showCamera = true },
		"an alert":           func(s *scene) { s.showAlert = true },
		"the calendar":       func(s *scene) { s.showCalendar = true },
		"an add-on's page":   func(s *scene) { s.addonPage = &addonPageView{} },
		"a custom screen":    func(s *scene) { s.custom.name = "x" },
		"Cast":               func(s *scene) { s.showCast = true },
		"the deck":           func(s *scene) { s.showDeck = true },
		"the weather":        func(s *scene) { s.showWeather = true },
		"the rain map":       func(s *scene) { s.showWeather, s.showRadar = true, true },
		"a video":            func(s *scene) { s.showVideo = true },
		"a recording strip":  func(s *scene) { s.announceRecording = true },
		"an announcement":    func(s *scene) { s.showAnnouncement = true },
		"a reminder":         func(s *scene) { s.showReminder = true },
		"a notification":     func(s *scene) { s.showNotification = true },
		"a pop-up":           func(s *scene) { s.popup = &hass.Event{} },
		"the update dialog":  func(s *scene) { s.updateActive = true },
		"the apps list":      func(s *scene) { s.appsPop = true },
		"a turn under a cue": func(s *scene) { s.cue = "replying" },
		"the photo sheet":    func(s *scene) { s.photoHide = &photoHideView{} },
	}
	for name, with := range bandCases {
		for mode, base := range map[string]scene{"streamed": streamedScene(at), "tessera": tesseraScene(at, 3, 4)} {
			s := base
			with(&s)
			if tallClear(&s) {
				t.Errorf("%s with %s is still tall", mode, name)
			}
		}
	}
}

// On a tablet stood on end the display draws on the band, goes to the whole canvas for the streamed
// dashboard and comes back for anything else: the renderer, the device's canvas and the touchscreen's
// frame change together, and a dashboard with something unchecked over it is not drawn on the band.
func TestThePortraitFrameIsAimedAtTheBandOrTheWholeCanvas(t *testing.T) {
	at := time.Date(2026, 12, 11, 14, 7, 0, 0, time.Local)
	dev := screen.Offline(800, 1280)
	d := portraitDisplay(t, dev)
	band := d.r
	if band.w != 800 || band.h != 500 {
		t.Fatalf("pages are drawn at %dx%d, want the 800x500 band", band.w, band.h)
	}
	if w, h := d.streamSize(); w != 800 || h != 1280 {
		t.Fatalf("the stream is asked for at %dx%d from the band, want the whole 800x1280", w, h)
	}
	clock := scene{now: at, phase: "idle"}
	if aim(t, d, &clock) {
		t.Fatal("the clock changed the target")
	}

	dash := streamedScene(at)
	if !aim(t, d, &dash) {
		t.Fatal("the streamed dashboard did not change the target")
	}
	if d.r == band || d.r.w != 800 || d.r.h != 1280 || d.r.dst != dev.Canvas() {
		t.Fatalf("the tall page's renderer is %dx%d, want 800x1280 on the device's canvas", d.r.w, d.r.h)
	}
	if top, h := dev.Frame(); top != 0 || h != 1280 {
		t.Fatalf("the tall page's frame is at %d, %d tall", top, h)
	}
	tall := d.r
	if aim(t, d, &dash) || d.r != tall {
		t.Fatal("a second frame of the dashboard changed the target or made another renderer")
	}
	if w, h := d.streamSize(); w != 800 || h != 1280 {
		t.Fatalf("the stream is asked for at %dx%d from the tall page", w, h)
	}

	// A reminder's card over the dashboard: the frame is the band's, with the clock under the card.
	card := streamedScene(at)
	card.showReminder = true
	if !aim(t, d, &card) {
		t.Fatal("a card over the dashboard did not bring the band back")
	}
	if d.r != band || card.showDash {
		t.Fatalf("a card over the dashboard: band renderer %v, dashboard still drawn %v", d.r == band, card.showDash)
	}
	if top, h := dev.Frame(); top != 390 || h != 500 {
		t.Fatalf("the band's frame is at %d, %d tall; want 390, 500", top, h)
	}
	// And the dashboard again: the same tall renderer, not a new one.
	if !aim(t, d, &dash) || d.r != tall {
		t.Fatal("the dashboard did not come back on its tall renderer")
	}

	// First run is drawn before the frame says what page it is: the next frame's start is the band's.
	// (No first run is pending here, so the tall page stays.)
	d.portraitBegin()
	if d.r != tall {
		t.Fatal("the start of a frame took the tall page away with no first run pending")
	}

	// Tessera uses the same tall renderer on a portrait Panel, is told the whole canvas size, and is
	// put by under an unchecked card just like the streamed dashboard.
	if w, h := tesseraSize(dev, 800, 500); w != 800 || h != 1280 {
		t.Fatalf("tesseraSize on portrait is %dx%d, want 800x1280", w, h)
	}
	tess := tesseraScene(at, 3, 4)
	if aim(t, d, &tess) || d.r != tall {
		t.Fatal("Tessera did not stay on the tall renderer")
	}
	tessCard := tesseraScene(at, 3, 4)
	tessCard.showReminder = true
	if !aim(t, d, &tessCard) || d.r != band || tessCard.showDash {
		t.Fatalf("a card over Tessera: band renderer %v, dashboard still drawn %v", d.r == band, tessCard.showDash)
	}
	if !aim(t, d, &tess) || d.r != tall {
		t.Fatal("Tessera did not come back on its tall renderer")
	}
}

// A tablet lying on its side has one canvas: nothing is aimed, and the stream is the renderer's size.
func TestALandscapePanelIsLeftAlone(t *testing.T) {
	at := time.Date(2026, 12, 11, 14, 7, 0, 0, time.Local)
	dev := screen.Offline(1280, 800)
	d := portraitDisplay(t, dev)
	r := d.r
	dash := streamedScene(at)
	if d.portraitAim(&dash) || d.r != r || !dash.showDash {
		t.Fatal("a landscape panel's frame was aimed")
	}
	card := streamedScene(at)
	card.showReminder = true
	if d.portraitAim(&card) || !card.showDash {
		t.Fatal("a card over a landscape panel's dashboard put it by")
	}
	if d.dashPutBy(&card, true) {
		t.Fatal("dashPutBy on a landscape panel")
	}
	if w, h := d.streamSize(); w != 1280 || h != 800 {
		t.Fatalf("stream size %dx%d", w, h)
	}
	if w, h := landscapeSize(dev, 1280, 800); w != 1280 || h != 800 {
		t.Fatalf("landscapeSize %dx%d", w, h)
	}
	if w, h := lookSize(1280, 800); w != 1280 || h != 800 {
		t.Fatalf("lookSize %dx%d", w, h)
	}
	if w, h := tesseraSize(dev, 1280, 800); w != 1280 || h != 800 {
		t.Fatalf("tesseraSize %dx%d", w, h)
	}
	tess := tesseraScene(at, 4, 3)
	if d.portraitAim(&tess) || d.r != r || !tess.showDash {
		t.Fatal("a landscape panel's Tessera frame was aimed")
	}
}

// The streamed dashboard of a tablet stood on end is put by while something unchecked is over it, so
// the stream is never drawn on, or asked for at, the band's size.
func TestTheTallDashboardIsPutByUnderWhatIsNotCheckedOnIt(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	at := time.Date(2026, 12, 11, 14, 7, 0, 0, time.Local)
	d := portraitDisplay(t, screen.Offline(800, 1280))
	plain := scene{now: at, phase: "idle"}
	if d.dashPutBy(&plain, true) {
		t.Fatal("the dashboard is put by with nothing over it")
	}
	if d.dashPutBy(&plain, false) {
		t.Fatal("a dashboard that is not streamed is put by")
	}
	for name, s := range map[string]scene{
		"a call":             {now: at, phase: "idle", call: phone.State{Phase: phone.Talking, Peer: "104"}},
		"the update dialog":  {now: at, phase: "idle", updateActive: true},
		"the apps list":      {now: at, phase: "idle", appsPop: true},
		"a turn under a cue": {now: at, phase: "idle", cue: "replying"},
		"the PIN pad":        {now: at, phase: "idle", pin: pinView{open: true}},
		"an alert's page":    {now: at, phase: "idle", showAlert: true},
	} {
		if !d.dashPutBy(&s, true) {
			t.Errorf("with %s over it the dashboard is not put by", name)
		}
	}
}

// An alarm going off on a portrait Panel in Tessera mode must still show its keypad even while a
// voice cue, call bar, call phase, update dialog, or apps list would otherwise put Tessera by.
func TestAnUrgentAlarmKeypadShowsOnPortraitUnderOverlays(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	if err := config.Set().Dashboard().Mode(config.DashboardTessera); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tessera.Preview(nil, 0, 0); _ = config.Set().Dashboard().Mode(config.DashboardOff) })
	panel := dashboard.AlarmNow{}
	fakeAlarm(t, &panel, true)
	alarmClock = time.Now
	alarmNow = func(entity string) (dashboard.AlarmNow, bool) { return (tessSheets{}).AlarmNow(entity) }
	pc := alarmCallUp
	alarmCallUp = func() bool { return false }
	alarmEpisodes.mu.Lock()
	alarmEpisodes.seen = map[string]bool{}
	alarmEpisodes.mu.Unlock()
	dev := screen.Offline(800, 1280)
	d := portraitDisplay(t, dev)
	t.Cleanup(func() {
		d.alarmDrop()
		alarmCallUp = pc
		alarmEpisodes.mu.Lock()
		alarmEpisodes.seen = map[string]bool{}
		alarmEpisodes.mu.Unlock()
	})

	set := func(state string) {
		tessera.Preview(alarmLayout(map[string]string{house1: state, shed1: "disarmed", gate1: "disarmed"}, nil), 3, 4)
	}
	set("pending")
	d.alarmWakeCheck()
	if up(d) == nil || !d.alarmUrgent() {
		t.Fatal("the urgent alarm sheet did not open")
	}

	at := time.Date(2026, 12, 14, 14, 7, 0, 0, time.Local)
	for name, base := range map[string]scene{
		"a voice cue":       {now: at, phase: "idle", cue: "replying"},
		"a call bar":        {now: at, phase: "idle", call: phone.State{Phase: phone.Talking, Peer: "104"}, callBar: callBarButton},
		"a call phase":      {now: at, phase: "idle", call: phone.State{Phase: phone.Talking, Peer: "104"}},
		"the update dialog": {now: at, phase: "idle", updateActive: true},
		"the apps list":     {now: at, phase: "idle", appsPop: true},
		"a camera and cue":  {now: at, phase: "idle", showCamera: true, cue: "replying"},
	} {
		s := base
		if !d.dashPutBy(&s, true) {
			t.Fatalf("%s: expected dashPutBy to report true on portrait", name)
		}
		d.dashScene(&s, false)
		if !s.showDash || s.dashMode != config.DashboardTessera || s.dashAlarm == nil || !s.dashAlarm.alert || !s.dashAlarm.keypad {
			t.Errorf("%s: dashScene hid the urgent alarm keypad (showDash=%v mode=%v alarm=%+v)", name, s.showDash, s.dashMode, s.dashAlarm)
			continue
		}
		if s.showCamera {
			t.Errorf("%s: dashScene left showCamera set over the urgent alarm", name)
		}
		aim(t, d, &s)
		if !s.showDash || d.dev.Tall() {
			t.Errorf("%s: portraitAim showDash=%v tall=%v, want showDash=true on the band", name, s.showDash, d.dev.Tall())
			continue
		}
		// Unless a full call page owns the screen (matching landscape), drawing the frame must lay
		// down the urgent alarm keypad's tap zones.
		if !s.callPageUp() {
			d.r.setAlarm(nil, image.Rectangle{}, nil)
			d.r.draw(s)
			d.r.zmu.Lock()
			zones := len(d.r.alarmZones)
			d.r.zmu.Unlock()
			if zones == 0 {
				t.Errorf("%s: drawing the frame did not draw the alarm keypad", name)
			}
		}
	}

	// With nothing unchecked over it, the urgent alarm keypad fills the whole portrait canvas.
	clear := scene{now: at, phase: "idle"}
	d.dashScene(&clear, false)
	if !clear.showDash || clear.dashAlarm == nil || !clear.dashAlarm.alert || !clear.dashAlarm.keypad {
		t.Fatalf("clear portrait frame: showDash=%v alarm=%+v", clear.showDash, clear.dashAlarm)
	}
	aim(t, d, &clear)
	if !clear.showDash || !d.dev.Tall() {
		t.Fatalf("clear portrait frame: showDash=%v tall=%v, want tall", clear.showDash, d.dev.Tall())
	}
	d.r.setAlarm(nil, image.Rectangle{}, nil)
	d.r.draw(clear)
	d.r.zmu.Lock()
	tallZones := len(d.r.alarmZones)
	d.r.zmu.Unlock()
	if tallZones == 0 {
		t.Fatal("clear portrait frame did not draw the alarm keypad")
	}

	// Once the alarm is disarmed, a voice cue puts Tessera by on portrait as usual.
	set("disarmed")
	d.alarmWakeCheck()
	if d.alarmUrgent() {
		t.Fatal("alarm is still urgent after disarm")
	}
	after := scene{now: at, phase: "idle", cue: "replying"}
	d.dashScene(&after, false)
	if after.showDash {
		t.Error("disarmed Tessera was not put by under a voice cue")
	}
}

// What goes by the panel's size goes by the tablet's landscape size, so it does not change when the
// tablet is turned: the band's renderer takes the calendar's look of the tablet lying on its side.
func TestThePortraitBandGoesByTheLandscapeSize(t *testing.T) {
	// A 768x1280 canvas: its band is 768x460, which alone would not be a wide screen; 1280x768 is.
	dev := screen.Offline(768, 1280)
	d := portraitDisplay(t, dev)
	if d.r.w != 768 || d.r.h != 460 {
		t.Fatalf("band %dx%d, want 768x460", d.r.w, d.r.h)
	}
	if wideScreen(768, 460) {
		t.Fatal("the test's band is a wide screen by itself")
	}
	if w, h := landscapeSize(dev, d.r.w, d.r.h); w != 1280 || h != 768 {
		t.Fatalf("landscapeSize is %dx%d, want 1280x768", w, h)
	}
	if w, h := lookSize(d.r.w, d.r.h); !wideScreen(w, h) {
		t.Fatalf("the band's look goes by %dx%d, not the tablet's landscape size", w, h)
	}
	// Another renderer of another size keeps its own.
	if w, h := lookSize(960, 480); w != 960 || h != 480 {
		t.Fatalf("lookSize(960, 480) = %dx%d", w, h)
	}
	if w, h := surfaceSize(dev, d.r.w, d.r.h); w != 768 || h != 460 {
		t.Fatalf("home is told %dx%d, want the band's 768x460", w, h)
	}
	if w, h := tesseraSize(dev, d.r.w, d.r.h); w != 768 || h != 1280 {
		t.Fatalf("Tessera is told %dx%d, want the whole 768x1280", w, h)
	}
}

// The bands are the skin's background color: the theme's ground, black around a page that is dark on
// purpose, and under a one-color skin the color its filter gives the page's own background.
func TestTheBandsAreTheSkinsBackground(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	keepPalette(t)
	old := skinPreview
	t.Cleanup(func() { skinPreview = old; applyTheme(current()) })
	at := time.Date(2026, 12, 11, 14, 7, 0, 0, time.Local)
	dev := screen.Offline(800, 1280)
	d := portraitDisplay(t, dev)
	corner := func() color.RGBA { return dev.Shown().RGBAAt(400, 5) }
	foot := func() color.RGBA { return dev.Shown().RGBAAt(400, 1275) }

	skinPreview = skinNone
	for _, name := range []string{"", "Paper"} {
		applyTheme(themes[themeIndex(name)])
		s := scene{now: at, phase: "idle"}
		aim(t, d, &s)
		d.r.draw(s)
		want := walnut
		want.A = 0xff
		if corner() != want || foot() != want {
			t.Errorf("theme %q: the bands are %v and %v, want the ground %v", name, corner(), foot(), want)
		}
	}
	// The red night clock: black around it, whatever the theme.
	night := scene{now: at, phase: "idle", redClock: true}
	aim(t, d, &night)
	d.r.draw(night)
	if black := (color.RGBA{0, 0, 0, 0xff}); corner() != black || foot() != black {
		t.Errorf("the red night clock's bands are %v and %v, want black", corner(), foot())
	}
	// A dark screen, the splash: black, set at the start of the frame.
	d.on = false
	d.portraitBegin()
	if black := (color.RGBA{0, 0, 0, 0xff}); corner() != black {
		t.Errorf("a dark screen's bands are %v, want black", corner())
	}
	d.on = true

	// A one-color skin: the band is the color most of the page's own background comes out as.
	applyTheme(themes[themeIndex("")])
	for _, sk := range monoSkins() {
		skinPreview = sk
		applyTheme(current())
		s := scene{now: at, phase: "idle"}
		aim(t, d, &s)
		w, h := dev.Size()
		applySkin(dev, w, h)
		fillCanvas(dev.Canvas(), walnut)
		shown := dev.Shown()
		counts := map[color.RGBA]int{}
		for y := 390 + 150; y < 390+350; y++ {
			for x := 250; x < 550; x++ {
				counts[shown.RGBAAt(x, y)]++
			}
		}
		var most color.RGBA
		for c, n := range counts {
			if n > counts[most] {
				most = c
			}
		}
		if got := shown.RGBAAt(400, 5); got != most {
			t.Errorf("skin %q: the band is %v, the page's background mostly %v", sk, got, most)
		}
		unskinned(dev, true)
	}
}

// monoSkins is the skins that lay a one-color filter over the panel.
func monoSkins() []string {
	var out []string
	for _, sk := range skinList() {
		if skinLookOf(sk.value).mono != nil {
			out = append(out, sk.value)
		}
	}
	return out
}

// A tablet turned while the display runs: the app ends the connection, the touchscreen's reader drops
// it and the display is woken; the next frame's start connects again, finds the other shape and sizes
// the display for it, and the frame that follows goes out whole at the new size.
func TestATurnedTabletIsSizedAgainAtTheNextFrame(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	at := time.Date(2026, 12, 11, 14, 7, 0, 0, time.Local)
	app := panelfake.Start(t, 1280, 800)
	dev, err := screen.Open()
	if err != nil {
		t.Fatal(err)
	}
	d := portraitDisplay(t, dev)
	var told [][6]int
	tellScreenSize = func(hw, hh, tw, th, w, h int) { told = append(told, [6]int{hw, hh, tw, th, w, h}) }
	if d.r.w != 1280 || d.r.h != 800 {
		t.Fatalf("landscape renderer %dx%d", d.r.w, d.r.h)
	}
	s := scene{now: at, phase: "idle"}
	d.r.draw(s)
	if err := dev.Present(); err != nil {
		t.Fatal(err)
	}
	if f := app.Next(t); f.W != 1280 || f.H != 800 {
		t.Fatalf("first frame %dx%d", f.W, f.H)
	}
	was := d.r

	app.Turn(800, 1280)
	panelscreen.Drop(panelscreen.Current()) // as the touchscreen's reader does when its read fails
	select {
	case <-d.poke:
	default:
		t.Fatal("the dropped connection did not wake the display")
	}
	d.portraitBegin()
	if d.r == was || d.r.w != 800 || d.r.h != 500 {
		t.Fatalf("after the turn pages are drawn at %dx%d, want a new renderer for the 800x500 band", d.r.w, d.r.h)
	}
	if len(told) != 1 || told[0] != [6]int{800, 500, 800, 1280, 800, 500} {
		t.Fatalf("the daemon was told the screen is %v, want home/add-ons 800x500 and Tessera 800x1280", told)
	}
	if !panelWide.Load() || !d.wide {
		t.Error("turned on end, the tablet stopped being a wide screen: that goes by its landscape size")
	}
	if d.logo == nil {
		t.Error("no splash for the new size")
	}
	aim(t, d, &s)
	d.r.draw(s)
	if err := dev.Present(); err != nil {
		t.Fatal(err)
	}
	f := app.Next(t)
	if f.X != 0 || f.Y != 0 || f.W != 800 || f.H != 1280 {
		t.Fatalf("the frame after the turn is %dx%d at %d,%d; want the whole 800x1280", f.W, f.H, f.X, f.Y)
	}

	// The dashboard, tall, goes out over the whole canvas; then the tablet is turned back.
	streamedPicture(t)
	dash := streamedScene(at)
	aim(t, d, &dash)
	d.r.draw(dash)
	if err := dev.Present(); err != nil {
		t.Fatal(err)
	}
	if f := app.Next(t); f.Y != 0 || f.H != 1280 {
		t.Fatalf("the tall dashboard changed rows %d to %d, want all 1280", f.Y, f.Y+f.H)
	}
	app.Turn(1280, 800)
	panelscreen.Drop(panelscreen.Current())
	d.portraitBegin()
	if d.r.w != 1280 || d.r.h != 800 || dev.Portrait() || dev.Tall() {
		t.Fatalf("turned back: %dx%d, portrait %v, tall %v", d.r.w, d.r.h, dev.Portrait(), dev.Tall())
	}
	if len(told) != 2 || told[1] != [6]int{1280, 800, 1280, 800, 1280, 800} {
		t.Fatalf("after turning back, the daemon was told %v", told)
	}
	if d.portraitAim(&dash) {
		t.Fatal("the landscape dashboard was aimed")
	}
	d.r.draw(dash)
	if err := dev.Present(); err != nil {
		t.Fatal(err)
	}
	if f := app.Next(t); f.W != 1280 || f.H != 800 {
		t.Fatalf("the frame after turning back is %dx%d", f.W, f.H)
	}
}

// A tap that stays in a band lights a dark screen and does nothing on a lit one.
func TestABandTapOnlyWakesADarkScreen(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	d := portraitDisplay(t, screen.Offline(800, 1280))
	d.on = true
	d.bandTapped(struct{}{})
	if !d.touchedAt.IsZero() {
		t.Fatal("a band tap on a lit screen was taken as a touch on the page")
	}
	d.on = false
	d.bandTapped(struct{}{})
	if !d.on {
		t.Fatal("a band tap did not light a dark screen")
	}
}

// portraitPicture stands a picture in for the streamed dashboard's, one that shows how much of the
// canvas it was given: a page of cards in two columns from the top to the foot, as Home Assistant lays
// a dashboard out for a narrow tall window, with a bar along the top and a marked last row.
func portraitPicture(t *testing.T, ready bool) {
	t.Helper()
	was := drawStream
	drawStream = func(dst *image.RGBA) bool {
		if !ready {
			return false
		}
		w, h := dst.Rect.Dx(), dst.Rect.Dy()
		fill := func(r image.Rectangle, c color.RGBA) {
			draw.Draw(dst, r, image.NewUniform(c), image.Point{}, draw.Src)
		}
		fill(dst.Rect, color.RGBA{0x11, 0x19, 0x22, 0xff})
		fill(image.Rect(0, 0, w, h/20), color.RGBA{0x1c, 0x6e, 0x9c, 0xff})
		gap := w / 40
		cols := 2
		if w > h {
			cols = 4
		}
		cw := (w - gap*(cols+1)) / cols
		ch := cw * 3 / 5
		n := 0
		for y := h/20 + gap; y+ch <= h-gap; y += ch + gap {
			for c := 0; c < cols; c++ {
				shade := uint8(0x30 + 0x0c*(n%6))
				fill(image.Rect(gap+c*(cw+gap), y, gap+c*(cw+gap)+cw, y+ch), color.RGBA{shade, shade + 0x10, shade + 0x24, 0xff})
				n++
			}
		}
		fill(image.Rect(0, h-4, w, h), color.RGBA{0xe0, 0x9a, 0x2c, 0xff})
		return true
	}
	t.Cleanup(func() { drawStream = was })
}

// panelSave writes a portrait preview when PANEL_PREVIEW names a directory (tools/golden/run.sh).
func panelSave(t *testing.T, name string, img *image.RGBA) {
	t.Helper()
	dir := os.Getenv("PANEL_PREVIEW")
	if dir == "" {
		return
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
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

// panelFrame draws s on a tablet w by h as the display does (aimed at the band or the whole canvas)
// and returns the app's whole canvas as it would be sent.
func panelFrame(t *testing.T, d *Display, s scene) *image.RGBA {
	t.Helper()
	aim(t, d, &s)
	d.r.draw(s)
	return d.dev.Shown()
}

// The portrait previews the golden check holds (tools/golden, the panel/ lines): with PANEL_PREVIEW
// set each is written there. They draw either way, and what the pictures are for is checked here too.
//
// Stage 0: the pages that matter most on a band (a voice turn, a ring, the settings, a call, the
// drawer, and the clock), on an 800x1280 and a 768x1280 tablet, and the same pages on those tablets
// lying on their side, to show that the band is the landscape page at the tablet's own shape.
//
// Stage 1: the streamed dashboard on the whole canvas, alone and with each thing that can be over it
// there: the handle, the volume bar, the header's pill, the drawer, and the texts of a stream that is
// connecting, lost, and stale; its keyboard and a card over it, which are the band's.
func TestPanelPortraitPreviews(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	keepPalette(t)
	old := skinPreview
	t.Cleanup(func() { skinPreview = old; applyTheme(current()) })
	skinPreview = skinNone
	applyTheme(themes[themeIndex("")])
	was24 := clock24.Load()
	t.Cleanup(func() { clock24.Store(was24) })
	clock24.Store(false)

	at := time.Date(2026, 9, 16, 14, 7, 0, 0, time.Local)
	since := at.Add(-400 * time.Millisecond)
	sky := home.Weather{Condition: "partlycloudy", Temp: "72°"}
	callees := []phone.Callee{{Name: "a", Device: true}, {Name: "b", Device: true}, {Name: "c", Device: true},
		{Name: "d", Number: "15551234567"}, {Name: "e", Number: "106"}}
	pages := []struct {
		name string
		s    scene
	}{
		{"clock", scene{now: at, phase: "idle", weather: sky}},
		{"turn-replying", scene{now: at, since: since, phase: "replying", heard: "What's the weather tomorrow?",
			reply: "Tomorrow will be sunny, with a high of 74 and a low of 51."}},
		{"ringing-alarm", scene{now: at, phase: "idle", ring: ringState{alarm: &alarm.Ring{Label: "Wake up"}, snoozable: true}, snooze: 9}},
		{"settings-display", scene{now: at, phase: "idle", showSheet: true, sheet: settings{cat: catDisplay, brightness: 70}}},
		{"call-ringing", scene{now: at, phase: "idle", call: phone.State{Phase: phone.Ringing, Peer: "104"}}},
		{"drawer-call", scene{now: at, phase: "idle", weather: sky, showDrawer: true, drawerTab: drawerCall, demo: true, callees: callees}},
	}
	for _, size := range []struct{ w, h int }{{800, 1280}, {768, 1280}} {
		tag := func(w, h int) string { return fmt.Sprintf("-%dx%d", w, h) }
		up := portraitDisplay(t, screen.Offline(size.w, size.h))
		band := screen.Band(size.w, size.h)
		for _, p := range pages {
			got := panelFrame(t, up, p.s)
			panelSave(t, "band-"+p.name+tag(size.w, size.h), got)
			if up.dev.Tall() {
				t.Fatalf("%s was drawn tall", p.name)
			}
			// The band is the page a renderer of the band's size draws, and nothing else is on the canvas.
			alone := image.NewRGBA(image.Rect(0, 0, band.Dx(), band.Dy()))
			newRenderer(alone).draw(p.s)
			ground := walnut
			ground.A = 0xff
			for y := 0; y < size.h; y += 7 {
				for x := 0; x < size.w; x += 5 {
					want := ground
					if y >= band.Min.Y && y < band.Max.Y {
						want = alone.RGBAAt(x, y-band.Min.Y)
					}
					if g := got.RGBAAt(x, y); g != want {
						t.Fatalf("%s on %dx%d: pixel %d,%d is %v, want %v", p.name, size.w, size.h, x, y, g, want)
					}
				}
			}
		}
		if size.w == 800 {
			// The bands in a light theme, around the red night clock in it, and under the one-color skin.
			clock := pages[0].s
			applyTheme(themes[themeIndex("Paper")])
			got := panelFrame(t, up, clock)
			panelSave(t, "band-clock-Paper"+tag(size.w, size.h), got)
			if g, page := got.RGBAAt(5, 5), got.RGBAAt(5, band.Min.Y+5); g != page {
				t.Errorf("Paper: the band is %v beside a page whose ground is %v", g, page)
			}
			night := panelFrame(t, up, scene{now: at, phase: "idle", redClock: true})
			panelSave(t, "band-night-clock-Paper"+tag(size.w, size.h), night)
			if g := night.RGBAAt(5, 5); g != (color.RGBA{0, 0, 0, 0xff}) {
				t.Errorf("Paper: the bands around the red night clock are %v, want black", g)
			}
			applyTheme(themes[themeIndex("")])
			skinPreview = skinEInk
			applyTheme(current())
			s := clock
			aim(t, up, &s)
			bw, bh := up.dev.Size()
			applySkin(up.dev, bw, bh)
			up.r.draw(s)
			got = up.dev.Shown()
			panelSave(t, "band-clock-eink"+tag(size.w, size.h), got)
			if g, page := got.RGBAAt(5, 5), got.RGBAAt(5, band.Min.Y+5); g != page {
				t.Errorf("E-ink: the band is %v beside a page whose ground comes out %v", g, page)
			}
			unskinned(up.dev, true)
			skinPreview = skinNone
			applyTheme(themes[themeIndex("")])
		}
		side := portraitDisplay(t, screen.Offline(size.h, size.w))
		for _, p := range pages {
			panelSave(t, p.name+tag(size.h, size.w), panelFrame(t, side, p.s))
		}

		// Stage 1, on the tablet stood on end.
		up = portraitDisplay(t, screen.Offline(size.w, size.h))
		dash := func(with func(*scene)) scene {
			s := scene{now: at, phase: "idle", weather: sky, showDash: true, dashMode: config.DashboardStreamed, dash: dashboard.View{Ready: true}}
			if with != nil {
				with(&s)
			}
			return s
		}
		portraitPicture(t, true)
		plain := panelFrame(t, up, dash(nil))
		if !up.dev.Tall() || up.r.h != size.h {
			t.Fatalf("the streamed dashboard on %dx%d was not drawn tall", size.w, size.h)
		}
		panelSave(t, "dash-stream"+tag(size.w, size.h), plain)
		// The picture has the canvas from its first row to its last, and the handle is at the middle
		// of the tall page's left edge.
		if c := plain.RGBAAt(size.w/2, 2); c != (color.RGBA{0x1c, 0x6e, 0x9c, 0xff}) {
			t.Errorf("%dx%d: the dashboard's top row is %v, not the picture's", size.w, size.h, c)
		}
		if c := plain.RGBAAt(size.w/2, size.h-2); c != (color.RGBA{0xe0, 0x9a, 0x2c, 0xff}) {
			t.Errorf("%dx%d: the dashboard's last row is %v, not the picture's", size.w, size.h, c)
		}
		if at := image.Pt(up.r.s(dashHandleIn)+up.r.s(dashHandleWide)/2, size.h/2); plain.RGBAAt(at.X, at.Y).R < 0xa0 || !up.r.dashHandleAt(at.X, at.Y) {
			t.Errorf("%dx%d: no handle at the middle of the tall page's left edge", size.w, size.h)
		}
		for _, o := range []struct {
			name  string
			with  func(*scene)
			check func(t *testing.T, got *image.RGBA, r *renderer)
		}{
			{"volume", func(s *scene) { s.showVolume, s.volume, s.volumeOf = true, 12, 30 }, nil},
			{"pill", func(s *scene) { s.muted = true }, nil},
			{"drawer", func(s *scene) {
				s.showDrawer, s.drawerTab, s.demo, s.callees = true, drawerCall, true, callees
			}, func(t *testing.T, got *image.RGBA, r *renderer) {
				// A side sheet that only gains height: it covers the picture down to the foot, and the
				// page, dimmed, still shows beside it below where a landscape page would end.
				sheet := image.Rect(r.w-r.cardIn()-r.drawerW(), r.cardIn(), r.w-r.cardIn(), r.h-r.cardIn())
				low := image.Rect(sheet.Min.X+r.s(20), sheet.Max.Y-r.s(120), sheet.Max.X-r.s(20), sheet.Max.Y-r.s(20))
				if n := changedIn(plain, got, low); n != low.Dx()*low.Dy() {
					t.Errorf("the drawer covers %d of %d pixels near the foot of the tall page", n, low.Dx()*low.Dy())
				}
				beside := image.Rect(0, r.h*3/4-r.s(80), sheet.Min.X-r.s(40), r.h*3/4+r.s(80))
				seen := map[color.RGBA]bool{}
				for y := beside.Min.Y; y < beside.Max.Y; y++ {
					for x := beside.Min.X; x < beside.Max.X; x++ {
						seen[got.RGBAAt(x, y)] = true
					}
				}
				if len(seen) < 2 {
					t.Error("nothing of the page shows beside the drawer in the tall page's lower half")
				}
			}},
			{"lost", func(s *scene) { s.dash.Problem = "The dashboard server is not answering" }, nil},
			{"stale", func(s *scene) { s.dash.Lost = at.Add(-time.Minute) }, nil},
			{"night", func(s *scene) { s.nightDim = true }, nil},
		} {
			got := panelFrame(t, up, dash(o.with))
			if !up.dev.Tall() {
				t.Fatalf("the dashboard with %s over it fell to the band", o.name)
			}
			panelSave(t, "dash-stream-"+o.name+tag(size.w, size.h), got)
			if changedIn(plain, got, got.Rect) == 0 {
				t.Errorf("%dx%d: %s changed nothing on the tall dashboard", size.w, size.h, o.name)
			}
			if o.check != nil {
				o.check(t, got, up.r)
			}
		}
		// No picture yet: the words in the middle of the tall page.
		portraitPicture(t, false)
		got := panelFrame(t, up, dash(func(s *scene) { s.dash = dashboard.View{} }))
		panelSave(t, "dash-stream-connecting"+tag(size.w, size.h), got)
		words := image.Rect(0, size.h/2-up.r.s(60), size.w, size.h/2+up.r.s(30))
		blank := image.NewRGBA(got.Rect)
		fillCanvas(blank, walnut)
		if changedIn(blank, got, words) == 0 {
			t.Errorf("%dx%d: no words in the middle of the tall page while the stream connects", size.w, size.h)
		}
		// The keyboard over a tapped field: the landscape keyboard page on the band, the dashboard
		// still the page, every key where a tap on the band finds it.
		keys := dash(func(s *scene) {
			s.dashKbd = dashKeyboard{up: true, kind: "search", label: "Search music", text: "Abba"}
		})
		got = panelFrame(t, up, keys)
		if up.dev.Tall() || up.r.h != band.Dy() {
			t.Fatal("the dashboard's keyboard was drawn tall")
		}
		panelSave(t, "band-dash-keyboard"+tag(size.w, size.h), got)
		alone := image.NewRGBA(image.Rect(0, 0, band.Dx(), band.Dy()))
		newRenderer(alone).draw(keys)
		n := 0
		for y := 0; y < band.Dy(); y++ {
			for x := 0; x < band.Dx(); x++ {
				if alone.RGBAAt(x, y) != got.RGBAAt(x, y+band.Min.Y) {
					n++
				}
			}
		}
		if n != 0 {
			t.Errorf("%dx%d: the keyboard on the band differs from the landscape keyboard page in %d pixels", size.w, size.h, n)
		}
		if foot := up.r.keyTop() + keyRows*(up.r.keyH()+up.r.keyGap()); foot > band.Dy() {
			t.Errorf("%dx%d: the keyboard ends at row %d of a %d-row band", size.w, size.h, foot, band.Dy())
		}
		// And a card over it: the band, with the clock under the card, between its bands.
		portraitPicture(t, true)
		card := dash(func(s *scene) {
			s.showReminder, s.reminder = true, remind.Reminder{Label: "Take the bins out", From: "Kitchen"}
		})
		got = panelFrame(t, up, card)
		if up.dev.Tall() {
			t.Fatal("a reminder's card was drawn over the tall dashboard")
		}
		panelSave(t, "band-reminder-over-dashboard"+tag(size.w, size.h), got)

		// Tessera on the whole portrait canvas: 3x4 on 800x1280 and 3x5 on 768x1280.
		cols, rows := 3, 4
		if size.w == 768 {
			cols, rows = 3, 5
		}
		got = panelFrame(t, up, tesseraScene(at, cols, rows))
		if !up.dev.Tall() || up.r.h != size.h {
			t.Fatalf("Tessera on %dx%d was not drawn tall", size.w, size.h)
		}
		panelSave(t, "dash-tessera"+tag(size.w, size.h), got)
		zones, _ := up.r.dash()
		var topTile, footTile bool
		for _, z := range zones {
			if !z.r.In(image.Rect(0, 0, size.w, size.h)) {
				t.Errorf("Tessera %dx%d: zone %+v outside canvas", size.w, size.h, z)
			}
			if z.tess > 0 {
				topTile = topTile || z.r.Min.Y < size.h/4
				footTile = footTile || z.r.Max.Y > size.h*3/4
			}
		}
		if !topTile || !footTile {
			t.Errorf("Tessera %dx%d: tiles did not span the portrait canvas (top=%v, foot=%v)", size.w, size.h, topTile, footTile)
		}
		belowBand := image.Rect(0, band.Max.Y+20, size.w, size.h-up.r.s(tessDotsH)-10)
		if changedIn(blank, got, belowBand) == 0 {
			t.Errorf("Tessera %dx%d: nothing drawn below the landscape band (%v)", size.w, size.h, belowBand)
		}
	}
}

// Fingers arriving while the tablet is turned and while the page goes between the band and the whole
// canvas: the touchscreen's goroutine reads the renderer (its size, its places to tap) as the frame's
// goroutine changes it for another, and the two are kept apart (touchHeld). Run with -race.
func TestTouchesDuringATurnAndATargetChangeDoNotRaceTheRenderer(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	at := time.Date(2026, 12, 11, 14, 7, 0, 0, time.Local)
	app := panelfake.Start(t, 800, 1280)
	dev, err := screen.Open()
	if err != nil {
		t.Fatal(err)
	}
	d := portraitDisplay(t, dev)
	defer func(w, h int) { touch.Width, touch.Height = w, h }(touch.Width, touch.Height)

	// The touchscreen as the daemon runs it: started, run, and started again when its read fails.
	ts := &touch.Screen{}
	var seen atomic.Int64
	ts.Gestures.Listen(touchHeld(func(g touch.Gesture) {
		// What d.gesture and dashGesture read of the renderer for a finger, without the rest of the daemon.
		// (A finger that came down on one page and lifts on the other is in the frame it came down
		// on, as the plan has it, so its place is not checked against this page's size.)
		r := d.r
		w, h := r.w, r.h
		_ = r.dashHandleAt(g.X, g.Y)
		if r.w != w || r.h != h {
			t.Error("a renderer's size changed")
		}
		_ = d.r.drawerEdge()
		if d.r != r {
			t.Error("the renderer changed during one event")
		}
		seen.Add(1)
	}))
	ts.Landed.Listen(touchHeld(d.fingerLanded))
	ts.Down.Listen(touchHeld(d.fingerDown))
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		for ctx.Err() == nil {
			if err := ts.Start(ctx); err != nil {
				time.Sleep(time.Millisecond)
				continue
			}
			_ = ts.Run(ctx)
			_ = ts.Close()
		}
	}()
	// The app's fingers: taps all over whatever canvas there is.
	fingers := make(chan struct{})
	go func() {
		defer close(fingers)
		for i := 0; ctx.Err() == nil; i++ {
			x, y := 30+(i*37)%700, 30+(i*91)%700
			_ = app.Touch(panelscreen.Down, 0, x, y)
			_ = app.Touch(panelscreen.Up, 0, x, y)
			time.Sleep(200 * time.Microsecond)
		}
	}()

	streamedPicture(t)
	clock, dash := scene{now: at, phase: "idle"}, streamedScene(at)
	frame := func(s scene) {
		d.portraitBegin()
		if d.portraitAim(&s) {
			d.portraitBegin()
			if d.portraitAim(&s) {
				t.Fatal("the frame was made again twice")
			}
		}
		d.r.draw(s)
		_ = dev.Present()
	}
	for round := 0; round < 6; round++ {
		for i := 0; i < 15; i++ {
			frame(clock)
			frame(dash)
		}
		if round%2 == 0 {
			app.Turn(1280, 800)
		} else {
			app.Turn(800, 1280)
		}
		// The reader finds the connection gone and wakes the display; give it a moment to.
		for end := time.Now().Add(2 * time.Second); time.Now().Before(end) && !port.dropped.Load(); {
			time.Sleep(time.Millisecond)
		}
	}
	frame(clock)
	cancel()
	app.Turn(800, 1280) // ends the read the touchscreen is blocked in
	<-fingers
	<-stopped
	if seen.Load() == 0 {
		t.Fatal("no finger got through: the test exercised nothing")
	}
}

// Making a frame again when its target changed cannot go round: what decides the target is the scene
// alone, never the renderer or the canvas in use, so the frame made again for the new size decides the
// same and is drawn. From either target, for every kind of scene, at most one change.
func TestAFrameMadeAgainIsNotMadeAgainTwice(t *testing.T) {
	at := time.Date(2026, 12, 11, 14, 7, 0, 0, time.Local)
	d := portraitDisplay(t, screen.Offline(800, 1280))
	scenes := map[string]scene{
		"the clock":                 {now: at, phase: "idle"},
		"the dashboard":             streamedScene(at),
		"a Tessera page":            tesseraScene(at, 3, 4),
		"a turn":                    {now: at, phase: "replying", heard: "hi", reply: "hello"},
		"music":                     {now: at, phase: "idle", nowPlaying: true, modernMusic: true},
		"a drawn dashboard":         {now: at, phase: "idle", showDash: true, dashMode: config.DashboardDrawn},
		"the settings over it":      {now: at, phase: "idle", showDash: true, dashMode: config.DashboardStreamed, showSheet: true},
		"a card over it":            {now: at, phase: "idle", showDash: true, dashMode: config.DashboardStreamed, showReminder: true},
		"a card over Tessera":       {now: at, phase: "idle", showDash: true, dashMode: config.DashboardTessera, showReminder: true},
		"an urgent alarm and a cue": {now: at, phase: "idle", showDash: true, dashMode: config.DashboardTessera, cue: "replying", dashAlarm: &alarmView{alert: true, keypad: true}},
		"its keyboard":              {now: at, phase: "idle", showDash: true, dashMode: config.DashboardStreamed, dashKbd: dashKeyboard{up: true}},
		"the drawer over it":        {now: at, phase: "idle", showDash: true, dashMode: config.DashboardStreamed, showDrawer: true},
		"the night clock":           {now: at, phase: "idle", redClock: true},
	}
	for _, from := range []bool{false, true} {
		for name, s := range scenes {
			d.portraitTarget(from)
			first := s
			changed := d.portraitAim(&first)
			if want := tallClear(&s) != from; changed != want {
				t.Errorf("%s from tall=%v: changed %v, want %v", name, from, changed, want)
			}
			// The frame made again: the scene is built anew, for the renderer now in use, whose size
			// the decision does not read.
			for i := 0; i < 3; i++ {
				again := s
				if d.portraitAim(&again) {
					t.Fatalf("%s from tall=%v: the frame made again changed the target once more (pass %d)", name, from, i)
				}
			}
			if d.dev.Tall() != tallClear(&s) {
				t.Errorf("%s from tall=%v: settled tall=%v, the scene says %v", name, from, d.dev.Tall(), tallClear(&s))
			}
		}
	}
}
