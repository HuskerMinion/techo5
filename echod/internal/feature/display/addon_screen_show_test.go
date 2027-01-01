//go:build !dot && !spot

package display

import (
	"bytes"
	"cmp"
	"fmt"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/notify"
	"github.com/HuskerMinion/techo5/echod/internal/feature/security"
	"github.com/HuskerMinion/techo5/echod/internal/feature/timer"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/touch"
	"github.com/HuskerMinion/techo5/echod/internal/lib/fonts"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
	"github.com/HuskerMinion/techo5/echod/internal/lib/palette"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

var addonNow = time.Date(2026, 11, 27, 18, 7, 0, 0, time.Local)

// addonFrame draws s on a panel, as a frame would, and writes it to dir when dir is set.
func addonFrame(t *testing.T, dir, name string, wide, high int, s scene) (*image.RGBA, *renderer) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, wide, high))
	r := newRenderer(img)
	r.draw(s)
	if dir != "" {
		writePNG(t, dir, name+".png", img)
	}
	return img, r
}

// With SHOW_PREVIEW set, an add-on's page (Meals cooking, every block, a list), the drawer's Add-ons tab,
// the card over the clock by day and over the night clock, and a ring over a page that is up, are written
// there on the Show 5 and the Show 8, the page in the light Paper theme too, and the tab, the page and
// the card with an icon from the catalog.
func TestAddonPreviews(t *testing.T) {
	dir := os.Getenv("SHOW_PREVIEW")
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	keepPalette(t)
	h := sampleHost(t, cookingPage())
	useHost(t, h)
	// The line by the compact clock sets these for its frames; a test that stops early leaves neither set.
	was := show8Clock
	t.Cleanup(func() {
		show8Clock = was
		_ = config.Set().Screen().ClockPosition("")
	})
	for _, panel := range showPanels()[:2] {
		frame := func(name string, s scene) (*image.RGBA, *renderer) {
			s.now, s.phase = addonNow, "idle"
			if s.timers == nil {
				s.timers = sampleTimers()
			}
			return addonFrame(t, dir, name+"-"+panel.name, panel.wide, panel.high, s)
		}
		h.set("meals", addonapi.OnPage, cookingPage(), addonNow)
		frame("addon-page", scene{addonPage: addonPageOf(h, "meals")})
		h.set("meals", addonapi.OnPage, blocksPage(), addonNow)
		frame("addon-blocks", scene{addonPage: addonPageOf(h, "meals")})
		h.set("meals", addonapi.OnPage, cardsPage(), addonNow)
		frame("addon-cards", scene{addonPage: addonPageOf(h, "meals")})
		h.set("meals", addonapi.OnPage, listPage(), addonNow)
		frame("addon-list", scene{addonPage: addonPageOf(h, "meals")})
		v := addonPageOf(h, "meals")
		v.scrolls[0] = 10000 // as far as it goes: drawn at its end
		_, r := frame("addon-list-scrolled", scene{addonPage: v})
		r.zmu.Lock()
		lay := r.addon.pageAt.lay
		r.zmu.Unlock()
		if lay == nil || lay.maxScroll(0) <= 0 {
			t.Errorf("%s: the list does not scroll", panel.name)
		}
		h.set("meals", addonapi.OnPage, controlsPage(), addonNow)
		frame("addon-controls", scene{addonPage: addonPageOf(h, "meals")})
		// Buttons and chips wider than what they hold: their icon and label in their middle.
		h.set("meals", addonapi.OnPage, widePage(), addonNow)
		frame("addon-wide", scene{addonPage: addonPageOf(h, "meals")})
		h.set("meals", addonapi.OnPage, dotsPage(), addonNow)
		frame("addon-dots", scene{addonPage: addonPageOf(h, "meals")})
		// The view chips in the name bar after the name; with a name too long for them beside it, a row
		// at the top of the page, as the add-on would have drawn them.
		h.set("meals", addonapi.OnPage, barCookingPage(), addonNow)
		frame("addon-bar-chips", scene{addonPage: addonPageOf(h, "meals")})
		frame("addon-bar-chips-muted", scene{muted: true, addonPage: addonPageOf(h, "meals")})
		long := addonPageOf(h, "meals")
		long.name = "Meals from the Family Recipe Box"
		frame("addon-bar-chips-long", scene{addonPage: long})
		h.set("meals", addonapi.OnPage, smallControlsPage(), addonNow)
		frame("addon-controls-small", scene{addonPage: addonPageOf(h, "meals")})
		// More than a column or a card has room for: what does not fit whole is left out, never drawn
		// over its neighbors or cut through.
		h.set("meals", addonapi.OnPage, overflowPage(), addonNow)
		frame("addon-overflow", scene{addonPage: addonPageOf(h, "meals")})
		// The column scrolled to its end: its toggle and stepper, which a Show 5 has no room for at once.
		over := addonPageOf(h, "meals")
		over.scrolls[0] = 10000
		frame("addon-overflow-scrolled", scene{addonPage: over})
		h.set("meals", addonapi.OnCard, crowdedCard(), addonNow)
		frame("addon-card-crowded", scene{weather: hassSunny(), addonCard: addonCardOf(h, "meals")})
		h.set("meals", addonapi.OnCard, cardScene(), addonNow)
		frame("addon-waiting", scene{addonPage: &addonPageView{id: "plex", name: "Plex Remote"}})
		frame("addon-tab", scene{showDrawer: true, drawerTab: drawerAddons, weather: hassSunny()})
		frame("addon-card", scene{weather: hassSunny(), addonCard: addonCardOf(h, "meals")})
		frame("addon-card-night", scene{redClock: true, nightDim: true, addonCard: addonCardOf(h, "meals")})

		// The icon a catalog reviewer chose for Meals, on its tile, its page's name bar and its card.
		withIcon(h, "mdi:chef-hat")
		frame("addon-icon-tab", scene{showDrawer: true, drawerTab: drawerAddons, weather: hassSunny()})
		h.set("meals", addonapi.OnPage, cookingPage(), addonNow)
		frame("addon-icon-page", scene{addonPage: addonPageOf(h, "meals")})
		frame("addon-icon-card", scene{weather: hassSunny(), addonCard: addonCardOf(h, "meals")})

		// The card as one line (FormLine), its mark the icon a catalog reviewer chose: along the foot under a
		// clock across the middle, the same over a bright photo, over the night clock, and just above the
		// compact clock in the bottom-left corner, which keeps its place.
		h.setLine("meals", lineScene(), addonNow)
		frame("addon-line", scene{weather: hassSunny(), addonCard: addonCardOf(h, "meals")})
		frame("addon-line-photo", scene{weather: hassSunny(), slideshow: testPhoto("snow", panel.wide, panel.high), addonCard: addonCardOf(h, "meals")})
		frame("addon-line-night", scene{redClock: true, nightDim: true, addonCard: addonCardOf(h, "meals")})
		if err := config.Set().Screen().ClockPosition("bottom-left"); err != nil {
			t.Fatal(err)
		}
		show8Clock = func() bool { return panel.name == "show8" } // a Show 8's larger corner clock (#873)
		frame("addon-line-bottom-left", scene{weather: hassSunny(), addonCard: addonCardOf(h, "meals")})
		// With news in the glance chips and no timer: the chips keep the foot under the clock.
		frame("addon-line-bottom-left-chips", scene{weather: hassSunny(), timers: []timer.Countdown{}, glance: lineChips(),
			addonCard: addonCardOf(h, "meals")})
		show8Clock = was
		if err := config.Set().Screen().ClockPosition(""); err != nil {
			t.Fatal(err)
		}
		h.set("meals", addonapi.OnCard, cardScene(), addonNow)
		withIcon(h, "")

		// An add-on holding the screen on its page: its mark and name on the bar, with no way out.
		withIcon(h, "mdi:shield-lock-outline")
		h.mu.Lock()
		h.tiles[0].Name = "House Lock"
		h.mu.Unlock()
		forgetTiles()
		h.set("meals", addonapi.OnPage, armedPage(), addonNow)
		h.setHolding("meals")
		frame("addon-held", scene{addonPage: addonPageOf(h, "meals")})
		h.setHolding("")
		h.mu.Lock()
		h.tiles[0].Name = "Meals"
		h.mu.Unlock()
		withIcon(h, "")

		// A page on the whole screen (screen.full): no name bar, the way out a × over the scene's corner.
		h.mu.Lock()
		h.tiles[0].Full = true
		h.mu.Unlock()
		forgetTiles()
		h.set("meals", addonapi.OnPage, cardsPage(), addonNow)
		frame("addon-full", scene{addonPage: addonPageOf(h, "meals")})
		h.mu.Lock()
		h.tiles[0].Full = false
		h.mu.Unlock()
		forgetTiles()

		// Paper, a light theme.
		applyTheme(themes[themeIndex("Paper")])
		h.set("meals", addonapi.OnPage, cookingPage(), addonNow)
		frame("addon-page-Paper", scene{addonPage: addonPageOf(h, "meals")})
		frame("addon-card-Paper", scene{weather: hassSunny(), addonCard: addonCardOf(h, "meals")})
		applyTheme(themes[themeIndex(palette.Presets[0].Name)])
	}
}

// A page that is up is not drawn under a screen the device reserves, nor touched there: a ring, the
// settings, the PIN pad, a call; the add-on is told it is out of view, and in view again once it is gone.
func TestAddonPageUnderReservedScreens(t *testing.T) {
	dir := os.Getenv("SHOW_PREVIEW")
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	h := sampleHost(t, cookingPage())
	useHost(t, h)
	d := &Display{poke: make(chan struct{}, 1)}
	d.openAddon("meals", "Meals")

	frame := func(s scene) scene {
		s.now, s.phase = addonNow, cmp.Or(s.phase, "idle")
		d.addonFrameBegin()
		d.addonScene(&s, addonNow)
		d.addonSettle()
		return s
	}
	if s := frame(scene{}); s.addonPage == nil || !h.said("shown meals page on") {
		t.Fatalf("the page with nothing over it: %+v %v", s.addonPage, h.calls)
	}
	ring := ringState{timer: "Rice"}
	for what, s := range map[string]scene{
		"a ring":     {ring: ring},
		"a turn":     {phase: "listening"},
		"the sheet":  {showSheet: true},
		"the PIN":    {pin: pinView{open: true}},
		"a question": {setupAsking: true},
		"a camera":   {showCamera: true},
		"Cast":       {showCast: true},
	} {
		h.calls = nil
		if got := frame(s); got.addonPage != nil {
			t.Errorf("under %s the page was drawn", what)
		}
		if !h.said("shown meals page off") {
			t.Errorf("under %s the add-on was not told its page went out of view: %v", what, h.calls)
		}
		h.calls = nil
		frame(scene{})
		if !h.said("shown meals page on") {
			t.Errorf("after %s the add-on was not told its page is back: %v", what, h.calls)
		}
	}
	// Drawn under the ring: the ring's page, and nothing of the add-on's to tap.
	s := frame(scene{ring: ring, timers: sampleTimers()})
	img, r := addonFrame(t, dir, "addon-under-ring-show8", show8Wide, show8High, s)
	r.zmu.Lock()
	id := r.addon.pageAt.id
	r.zmu.Unlock()
	if id != "" {
		t.Error("the page under the ring left its parts to tap")
	}
	_ = img
}

// The add-on's page takes every finger: the name bar's way out leaves, a tap on a button goes to the
// add-on, a swipe in from the left is back, another swipe the add-on's, and a swipe up scrolls its list.
func TestAddonPageFingers(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	h := sampleHost(t, listPage())
	useHost(t, h)
	img := image.NewRGBA(image.Rect(0, 0, showWide, showHigh))
	d := &Display{on: true, poke: make(chan struct{}, 1), r: newRenderer(img)}
	d.openAddon("meals", "Meals")
	draw := func() {
		s := scene{now: addonNow, phase: "idle"}
		d.addonScene(&s, addonNow)
		s.addonPage.pics = picturesNow
		d.r.draw(s)
	}
	draw()
	if !d.addonPageShowing() {
		t.Fatal("the page was not drawn")
	}
	d.r.zmu.Lock()
	lay := d.r.addon.pageAt.lay
	closeAt := d.r.addon.pageAt.close
	d.r.zmu.Unlock()
	var soup image.Rectangle
	for i, b := range lay.boxes {
		if b.tap == "stew" {
			_, soup = lay.at(i, nil, image.Point{})
		}
	}
	d.gesture(touch.Gesture{Kind: touch.Tap, X: soup.Min.X + 200, Y: soup.Min.Y + soup.Dy()/2})
	if !h.said("touch meals page stew") {
		t.Errorf("a tap on a list item: %v", h.calls)
	}
	d.gesture(touch.Gesture{Kind: touch.SwipeUp, X: soup.Min.X + 200, Y: soup.Min.Y})
	d.mu.Lock()
	scrolled := d.addon.scrolls[0]
	d.mu.Unlock()
	if scrolled <= 0 {
		t.Error("a swipe up did not scroll the list")
	}
	d.gesture(touch.Gesture{Kind: touch.SwipeRight, X: 20, Y: 300})
	d.gesture(touch.Gesture{Kind: touch.SwipeLeft, X: 600, Y: 300})
	if !h.said("back meals") || !h.said("swipe meals left") {
		t.Errorf("back and a swipe: %v", h.calls)
	}
	d.gesture(touch.Gesture{Kind: touch.Tap, X: closeAt.Min.X + 5, Y: closeAt.Min.Y + 5})
	d.mu.Lock()
	up := d.addon.page
	d.mu.Unlock()
	if up != "" {
		t.Error("the name bar's way out left the page up")
	}
}

// An add-on holding the screen keeps its page up with no way out on the name bar, ignores swipes and the
// idle wait, suppresses non-critical pages and overlays, and yields only to calls, rings, setup let-in,
// network sign-in, critical notifications and voice turns before returning straight to the held page.
func TestAddonHeldPage(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	h := sampleHost(t, listPage())
	h.setHolding("meals")
	useHost(t, h)

	img := image.NewRGBA(image.Rect(0, 0, show8Wide, show8High))
	d := &Display{on: true, ceiling: 60, sheet: true, drawer: true, wifiOpen: true, appsPop: true, poke: make(chan struct{}, 1), r: newRenderer(img)}
	addonSink{d}.Hold("meals")
	d.mu.Lock()
	if d.sheet || d.drawer || d.wifiOpen || d.appsPop || d.addon.page != "meals" {
		t.Fatalf("holdAddon left sheets up: sheet=%v drawer=%v wifi=%v apps=%v page=%q", d.sheet, d.drawer, d.wifiOpen, d.appsPop, d.addon.page)
	}
	d.addon.touched = time.Now().Add(-time.Hour)
	d.mu.Unlock()
	if d.addonPageGone("meals", time.Now().Add(-time.Hour)) {
		t.Fatal("a held page timed out while idle")
	}

	frame := func(s scene) scene {
		s.now, s.phase = addonNow, cmp.Or(s.phase, "idle")
		d.addonFrameBegin()
		d.addonScene(&s, addonNow)
		d.addonCovered(&s)
		d.addonHeldSuppress(&s)
		d.addonSettle()
		return s
	}

	// Non-critical pages and overlays are suppressed while the page is held.
	suppressed := frame(scene{
		showSheet: true, showDrawer: true, showCamera: true, showCast: true,
		showCalendar: true, showWeather: true, showAlert: true, showWifi: true,
		pin: pinView{open: true}, showVideo: true, showVideoAsk: true,
		showReminder: true, showAnnouncement: true, announceRecording: true,
		showNotification: true, muted: true,
	})
	if suppressed.addonPage == nil || !suppressed.addonPage.held {
		t.Fatalf("held page did not stay over non-critical pages: %+v", suppressed.addonPage)
	}
	if suppressed.showReminder || suppressed.showAnnouncement || suppressed.announceRecording || suppressed.showNotification {
		t.Errorf("non-critical overlays stayed over held page: rem=%v ann=%v rec=%v notif=%v",
			suppressed.showReminder, suppressed.showAnnouncement, suppressed.announceRecording, suppressed.showNotification)
	}

	// A critical notification and the setup let-in notice stay visible over the held page, while a
	// spoofed non-Own notification carrying LetInTag is still suppressed.
	crit := frame(scene{showNotification: true, notification: notify.Notification{ID: "fire", Critical: true}})
	if !crit.showNotification || crit.addonPage == nil {
		t.Errorf("critical notification over held page: notif=%v page=%+v", crit.showNotification, crit.addonPage)
	}
	letIn := frame(scene{showNotification: true, notification: notify.Notification{ID: "letin", Tag: notify.LetInTag, Own: true}})
	if !letIn.showNotification || letIn.addonPage == nil {
		t.Errorf("setup let-in notice over held page: notif=%v page=%+v", letIn.showNotification, letIn.addonPage)
	}
	spoofed := frame(scene{showNotification: true, notification: notify.Notification{ID: "spoof", Tag: notify.LetInTag}})
	if spoofed.showNotification {
		t.Errorf("non-Own notification with LetInTag stayed over held page")
	}

	// Reserved device screens still take the display and return straight to the held page afterward.
	for what, s := range map[string]scene{
		"a ring":       {ring: ringState{timer: "Rice"}},
		"a voice turn": {phase: "listening"},
		"setup let-in": {setupAsking: true},
		"portal":       {portal: &portalView{page: portalNotice}},
	} {
		h.calls = nil
		if got := frame(s); got.addonPage != nil {
			t.Errorf("held page drew over %s", what)
		}
		if !h.said("shown meals page off") {
			t.Errorf("under %s the add-on was not told shown off: %v", what, h.calls)
		}
		h.calls = nil
		if back := frame(scene{}); back.addonPage == nil || !back.addonPage.held || !h.said("shown meals page on") {
			t.Errorf("after %s the held page did not return: %+v %v", what, back.addonPage, h.calls)
		}
	}

	// Draw the held page: no close button on the bar, header pill fits at the right, swipes do nothing,
	// and taps on blocks still reach the add-on.
	suppressed.addonPage.pics = picturesNow
	d.r.draw(suppressed)
	bar, closeAt, _ := d.r.addonPageRooms()
	pill := d.r.addonPillAt(suppressed)
	if pill.Empty() || !pill.In(bar) {
		t.Errorf("header pill on held bar: %v in %v", pill, bar)
	}
	d.r.zmu.Lock()
	at := d.r.addon.pageAt
	d.r.zmu.Unlock()
	if !at.held || !at.close.Empty() || !d.addonPageHeld() {
		t.Fatalf("held pageAt: held=%v close=%v pageHeld=%v", at.held, at.close, d.addonPageHeld())
	}

	var soup image.Rectangle
	for i, b := range at.lay.boxes {
		if b.tap == "soup" {
			_, soup = at.lay.at(i, nil, image.Point{})
		}
	}
	h.calls = nil
	d.gesture(touch.Gesture{Kind: touch.Tap, X: closeAt.Min.X + 5, Y: closeAt.Min.Y + 5})
	d.gesture(touch.Gesture{Kind: touch.SwipeUp, X: soup.Min.X + 10, Y: soup.Min.Y + 10})
	d.gesture(touch.Gesture{Kind: touch.SwipeRight, X: 20, Y: 300})
	d.gesture(touch.Gesture{Kind: touch.SwipeLeft, X: 600, Y: 300})
	if d.addon.page != "meals" || d.addon.scrolls[0] != 0 || len(h.calls) != 0 {
		t.Errorf("close tap or swipes acted on a held page: page=%q scroll=%d calls=%v", d.addon.page, d.addon.scrolls[0], h.calls)
	}
	d.gesture(touch.Gesture{Kind: touch.Tap, X: soup.Min.X + 10, Y: soup.Min.Y + 10})
	if !h.said("touch meals page soup") {
		t.Errorf("tap on block of held page did not reach add-on: %v", h.calls)
	}
}

// An add-on that opens its page at night lifts the night light, as a long press does: the server allows
// it only in answer to somebody. Closed by the add-on, the page goes.
func TestAddonOpenAtNight(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	h := sampleHost(t, cookingPage())
	useHost(t, h)
	d := &Display{on: true, ceiling: 60, nightGlow: true, poke: make(chan struct{}, 1)}
	addonSink{d}.Open("meals")
	for end := time.Now().Add(2 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		d.mu.Lock()
		glow, page, name := d.nightGlow, d.addon.page, d.addon.name
		d.mu.Unlock()
		if !glow {
			if page != "meals" || name != "Meals" {
				t.Errorf("the page up is %q %q", page, name)
			}
			break
		}
		if time.Now().After(end) {
			t.Fatal("the night light stayed")
		}
	}
	addonSink{d}.Close("meals")
	if d.addon.page != "" {
		t.Error("screen.close left the page up")
	}
}

// The drawer's Add-ons tab is there while an add-on with a page runs, with a row for each; a tap on one
// opens its page and counts as somebody asking.
func TestAddonTab(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	useHost(t, &fakeHost{})
	for _, id := range shownTabIDs() {
		if id == drawerAddons {
			t.Fatal("an Add-ons tab with no add-on")
		}
	}
	h := sampleHost(t, cookingPage())
	useHost(t, h)
	found := false
	for _, id := range shownTabIDs() {
		found = found || id == drawerAddons
	}
	rows, _ := addonRows()
	if !found || len(rows) != 2 || rows[0].label != "Meals" || !strings.HasPrefix(rows[0].id, "addon:") {
		t.Fatalf("the tab %v, its rows %+v", found, rows)
	}
	d := &Display{poke: make(chan struct{}, 1)}
	d.openDrawer(drawerAddons)
	d.drawerRowTap(rows[0].id)
	if !h.said("asked meals") || d.addon.page != "meals" || d.drawer {
		t.Errorf("a tap on the tile: %v, page %q, drawer %v", h.calls, d.addon.page, d.drawer)
	}
}

// An add-on whose addon.json says "drawer": false has no tile under the Add-ons tab, and with no other
// add-on with one the tab is not there; its page still opens when it brings it up, under its own name.
func TestAddonOutOfTheDrawer(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	h := sampleHost(t, cookingPage())
	h.tiles[1].NoDrawer = true
	useHost(t, h)
	rows, _ := addonRows()
	if len(rows) != 1 || rows[0].id != "addon:meals" {
		t.Fatalf("rows with Plex out of the drawer: %+v", rows)
	}
	h.tiles[0].NoDrawer = true
	forgetTiles()
	for _, id := range shownTabIDs() {
		if id == drawerAddons {
			t.Fatal("an Add-ons tab with every add-on out of the drawer")
		}
	}
	d := &Display{poke: make(chan struct{}, 1)}
	d.openAddon("plex", addonName("plex"))
	if d.addon.page != "plex" || d.addon.name != "Plex Remote" {
		t.Errorf("an add-on out of the drawer bringing its page up: page %q name %q", d.addon.page, d.addon.name)
	}
}

// A page on the whole screen (screen.full) has no name bar: the × over it in the corner leaves, as does a
// swipe down from the top edge, while a swipe down lower on the page scrolls its list as on any page.
func TestAddonFullPage(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	h := sampleHost(t, listPage())
	h.tiles[0].Full = true
	useHost(t, h)
	img := image.NewRGBA(image.Rect(0, 0, show8Wide, show8High))
	d := &Display{on: true, poke: make(chan struct{}, 1), r: newRenderer(img)}
	draw := func() {
		s := scene{now: addonNow, phase: "idle"}
		d.addonScene(&s, addonNow)
		s.addonPage.pics = picturesNow
		d.r.draw(s)
	}
	up := func() string {
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.addon.page
	}
	d.openAddon("meals", "Meals")
	draw()
	d.r.zmu.Lock()
	at := d.r.addon.pageAt
	d.r.zmu.Unlock()
	wantClose, content := d.r.addonFullRooms()
	if !at.full || at.close != wantClose || at.lay == nil {
		t.Fatalf("full pageAt: full=%v close=%v (want %v)", at.full, at.close, wantClose)
	}
	if bar, _, _ := d.r.addonPageRooms(); content.Min.Y >= bar.Max.Y {
		t.Errorf("the full page's content starts at %d, under where the bar would end (%d)", content.Min.Y, bar.Max.Y)
	}
	// A swipe down lower on the page is the list's, not the way out.
	d.mu.Lock()
	d.addon.scrolls[0] = 40
	d.mu.Unlock()
	d.gesture(touch.Gesture{Kind: touch.SwipeDown, X: 400, Y: d.r.addonTopEdge() + 200})
	if up() != "meals" {
		t.Fatal("a swipe down in the middle of the page left it")
	}
	// In the top edge but on a list scrolled down, a swipe down scrolls it back rather than leaving.
	on := image.Point{-1, -1}
	for y := content.Min.Y; y < d.r.addonTopEdge() && on.X < 0; y++ {
		if i := at.lay.listAt(image.Pt(400, y), image.Point{}); i == 0 {
			on = image.Pt(400, y)
		}
	}
	if on.X < 0 {
		t.Fatal("the sample page has no list under the top edge to try")
	}
	d.mu.Lock()
	d.addon.scrolls[0] = 40
	d.mu.Unlock()
	d.gesture(touch.Gesture{Kind: touch.SwipeDown, X: on.X, Y: on.Y})
	d.mu.Lock()
	back := d.addon.scrolls[0]
	d.addon.scrolls[0] = 0
	d.mu.Unlock()
	if up() != "meals" || back >= 40 {
		t.Fatalf("a swipe down from the top edge on a scrolled list: page %q, scroll %d (was 40)", up(), back)
	}
	d.gesture(touch.Gesture{Kind: touch.SwipeDown, X: 400, Y: d.r.addonTopEdge() / 2})
	if up() != "" {
		t.Error("a swipe down from the top edge left the full page up")
	}
	d.openAddon("meals", "Meals")
	draw()
	d.gesture(touch.Gesture{Kind: touch.Tap, X: wantClose.Min.X + 5, Y: wantClose.Min.Y + 5})
	if up() != "" {
		t.Error("the × over the full page left it up")
	}
	// Held, a full page keeps it: no way out drawn, and the top swipe does nothing.
	h.setHolding("meals")
	d.openAddon("meals", "Meals")
	draw()
	d.r.zmu.Lock()
	at = d.r.addon.pageAt
	d.r.zmu.Unlock()
	if !at.close.Empty() {
		t.Errorf("a held full page drew its way out at %v", at.close)
	}
	d.gesture(touch.Gesture{Kind: touch.SwipeDown, X: 400, Y: 5})
	if up() != "meals" {
		t.Error("a swipe down from the top left a held full page")
	}
}

// A page on the whole screen (screen.full) has no name bar for its bar chips: they are a row at the top
// of the screen, short of the × in the corner and of the pill beside it, every one of them whole, and the
// page starts under it. Where they do not fit whole beside those, the row starts under the corner.
func TestAddonFullPageBarChips(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	for _, panel := range showPanels()[:2] {
		h := sampleHost(t, barCookingPage())
		h.tiles[0].Full = true
		useHost(t, h)
		img := image.NewRGBA(image.Rect(0, 0, panel.wide, panel.high))
		d := &Display{on: true, poke: make(chan struct{}, 1), r: newRenderer(img)}
		d.openAddon("meals", "Meals")
		corner, content := d.r.addonFullRooms()
		sc, _ := h.Scene("meals", addonapi.OnPage)
		l := &sceneLayouter{p: &d.r.paint, m: d.r.sceneMetrics(), k: d.r.faceKey()}
		whole := map[string]int{}
		want := l.m.gap[1] * (len(sc.Root.Bar) - 1)
		for i := range sc.Root.Bar {
			whole[sc.Root.Bar[i].ID] = l.pressWidth(&sc.Root.Bar[i], content.Dx())
			want += whole[sc.Root.Bar[i].ID]
		}
		for _, muted := range []bool{false, true} {
			s := scene{now: addonNow, phase: "idle", muted: muted, timers: sampleTimers()}
			d.addonScene(&s, addonNow)
			s.addonPage.pics = picturesNow
			d.r.draw(s)
			d.r.zmu.Lock()
			at := d.r.addon.pageAt
			d.r.zmu.Unlock()
			if !at.full || at.bar == nil || at.lay == nil {
				t.Fatalf("%s: full=%v, bar chips laid out %v", panel.name, at.full, at.bar != nil)
			}
			pill := d.r.addonPillAt(s)
			if muted && pill.Empty() {
				t.Fatalf("%s: no pill with the microphone off", panel.name)
			}
			n := 0
			for i, b := range at.bar.boxes {
				if b.tap == "" {
					continue
				}
				n++
				_, c := at.bar.at(i, nil, image.Point{})
				if c.Dx() < whole[b.tap] {
					t.Errorf("%s (muted %v): the chip %s is %d wide, cut from %d", panel.name, muted, b.tap, c.Dx(), whole[b.tap])
				}
				if c.Overlaps(at.close) || c.Overlaps(pill) || !c.In(content) {
					t.Errorf("%s (muted %v): the chip %s at %v: under the way out %v or the pill %v, or out of %v",
						panel.name, muted, b.tap, c, at.close, pill, content)
				}
				if top := content.Min.Y; c.Min.Y != top && (!muted || c.Min.Y < corner.Max.Y) {
					// At the top of the screen; with the pill up, under the corner when they don't fit
					// beside it.
					t.Errorf("%s (muted %v): the chip %s at %v, not a row at the top of %v", panel.name, muted, b.tap, c, content)
				}
				if c.Max.Y > at.lay.room.Min.Y {
					t.Errorf("%s (muted %v): the chip %s at %v, over the page's room %v", panel.name, muted, b.tap, c, at.lay.room)
				}
			}
			if n != 3 {
				t.Fatalf("%s (muted %v): %d bar chips to tap", panel.name, muted, n)
			}
		}
		_, plan := func() (image.Rectangle, image.Rectangle) {
			d.r.zmu.Lock()
			defer d.r.zmu.Unlock()
			for i, b := range d.r.addon.pageAt.bar.boxes {
				if b.tap == "plan" {
					return d.r.addon.pageAt.bar.at(i, nil, image.Point{})
				}
			}
			return image.Rectangle{}, image.Rectangle{}
		}()
		d.gesture(touch.Gesture{Kind: touch.Tap, X: plan.Min.X + plan.Dx()/2, Y: plan.Min.Y + plan.Dy()/2})
		if !h.said("touch meals page plan") {
			t.Errorf("%s: a tap on a full page's bar chip: %v", panel.name, h.calls)
		}

		// A pill that leaves too little room beside it: the row starts under the corner, every chip whole.
		var kept addonLaid
		end := content.Min.X + want - 1 + d.r.s(14)
		laid, room := d.r.addonBarChips(&kept, "meals", "Meals", sc, image.Rectangle{}, corner, content, end)
		for i, b := range laid.boxes {
			if b.tap == "" {
				continue
			}
			_, c := laid.at(i, nil, image.Point{})
			if c.Dx() < whole[b.tap] || c.Min.Y < corner.Max.Y || c.Max.Y > room.Min.Y {
				t.Errorf("%s: with the pill at %d the chip %s at %v (whole %d): not a row under the corner %v, over the room %v",
					panel.name, end, b.tap, c, whole[b.tap], corner, room)
			}
		}
	}
}

// The card on the clock: a tap on its chip goes to the add-on, anywhere else on it opens the page, and a
// swipe across it puts it away. Over the night clock it takes no finger.
func TestAddonCardFingers(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	h := sampleHost(t, cookingPage())
	useHost(t, h)
	img := image.NewRGBA(image.Rect(0, 0, show8Wide, show8High))
	d := &Display{on: true, poke: make(chan struct{}, 1), r: newRenderer(img)}
	s := scene{now: addonNow, phase: "idle", timers: sampleTimers()}
	d.addonCardScene(&s, true)
	if s.addonCard == nil {
		t.Fatal("no card on the clock")
	}
	s.addonCard.pics = picturesNow
	d.r.draw(s)
	d.r.zmu.Lock()
	at := d.r.addon.cardAt
	d.r.zmu.Unlock()
	var chip image.Rectangle
	for i, b := range at.lay.boxes {
		if b.tap == "next" {
			_, chip = at.lay.at(i, nil, at.off)
		}
	}
	if chip.Empty() || !chip.In(at.box) || at.box.Dy() > show8High/3 {
		t.Fatalf("the card %v (a third is %d) and its chip %v", at.box, show8High/3, chip)
	}
	if !d.addonCardGesture(touch.Gesture{Kind: touch.Tap, X: chip.Min.X + 4, Y: chip.Min.Y + 4}) || !h.said("touch meals card next") {
		t.Errorf("a tap on the card's chip: %v", h.calls)
	}
	d.addonCardGesture(touch.Gesture{Kind: touch.Tap, X: at.box.Min.X + 10, Y: at.box.Min.Y + 10})
	if !h.said("asked meals") || d.addon.page != "meals" {
		t.Errorf("a tap on the card: %v, page %q", h.calls, d.addon.page)
	}
	d.addonCardGesture(touch.Gesture{Kind: touch.SwipeLeft, X: at.box.Min.X + 40, Y: at.box.Min.Y + 10})
	if !h.said("dismiss meals") {
		t.Errorf("a swipe across the card: %v", h.calls)
	}

	// At night: drawn in the night's tone, and no finger is its.
	s = scene{now: addonNow, phase: "idle", redClock: true, nightDim: true}
	d.addonCardScene(&s, true)
	if s.addonCard == nil {
		t.Fatal("no card on the night clock")
	}
	s.addonCard.pics = picturesNow
	d.r.draw(s)
	if d.addonCardGesture(touch.Gesture{Kind: touch.Tap, X: at.box.Min.X + 10, Y: at.box.Max.Y - 10}) {
		t.Error("the card over the night clock took a tap")
	}
	// Nothing brighter than the night clock's red.
	for y := 0; y < show8High; y += 3 {
		for x := 0; x < show8Wide; x += 3 {
			c := img.RGBAAt(x, y)
			if c.G > nightRed.R || c.B > nightRed.R || c.R > nightRed.R {
				t.Fatalf("a pixel at %d,%d is %v, brighter or bluer than the night's red", x, y, c)
			}
		}
	}
}

// A page whose add-on stops goes with it; of several add-ons' cards the newest shows, and the next comes
// back when it goes.
func TestAddonGoesWithItsAddon(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	h := sampleHost(t, cookingPage())
	useHost(t, h)
	h.set("plex", addonapi.OnCard, addonapi.Text("Now playing: a film"), addonNow.Add(time.Minute))
	s := scene{now: addonNow, phase: "idle"}
	d := &Display{poke: make(chan struct{}, 1)}
	d.addonCardScene(&s, true)
	if s.addonCard == nil || s.addonCard.id != "plex" {
		t.Fatalf("the newest card: %+v", s.addonCard)
	}
	h.mu.Lock()
	delete(h.scenes, "plex/card")
	h.mu.Unlock()
	s = scene{now: addonNow, phase: "idle"}
	d.addonCardScene(&s, true)
	if s.addonCard == nil || s.addonCard.id != "meals" {
		t.Fatalf("the card behind it: %+v", s.addonCard)
	}

	d.openAddon("meals", "Meals")
	h.mu.Lock()
	h.tiles = h.tiles[1:] // Meals stopped
	h.mu.Unlock()
	forgetTiles()
	s = scene{now: addonNow, phase: "idle"}
	d.addonScene(&s, addonNow)
	if s.addonPage != nil || d.addon.page != "" {
		t.Error("the page of an add-on that stopped stayed up")
	}
}

// A tap on a stepper's + or −, or on a toggle, changes it on the screen at once and sends the add-on
// what it made it, with the revision of the layout the finger was on; − at the min does nothing. The
// add-on's own patch takes over from what the screen showed, and a new scene drops it.
func TestAddonStepperAndToggleFingers(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	h := sampleHost(t, cookingPage())
	h.set("meals", addonapi.OnPage, controlsPage(), addonNow)
	useHost(t, h)
	img := image.NewRGBA(image.Rect(0, 0, showWide, showHigh))
	d := &Display{on: true, poke: make(chan struct{}, 1), r: newRenderer(img)}
	d.openAddon("meals", "Meals")
	draw := func() *sceneLayout {
		s := scene{now: addonNow, phase: "idle"}
		d.addonScene(&s, addonNow)
		s.addonPage.pics = picturesNow
		d.r.draw(s)
		d.r.zmu.Lock()
		defer d.r.zmu.Unlock()
		return d.r.addon.pageAt.lay
	}
	zone := func(lay *sceneLayout, id string, step int) image.Point {
		for i, b := range lay.boxes {
			if b.tap == id && b.step == step {
				_, r := lay.at(i, nil, image.Point{})
				return image.Pt(r.Min.X+r.Dx()/2, r.Min.Y+r.Dy()/2)
			}
		}
		t.Fatalf("no %s %d", id, step)
		return image.Point{}
	}
	value := func(lay *sceneLayout, id string) any {
		for _, b := range lay.boxes {
			if b.b != nil && b.b.ID == id && addonapi.Changes(b.b.Type) {
				return changeValue(b.b)
			}
		}
		return nil
	}
	lay := draw()
	plus := zone(lay, "servings", 1)
	d.gesture(touch.Gesture{Kind: touch.Tap, X: plus.X, Y: plus.Y})
	sc, _ := h.Scene("meals", addonapi.OnPage)
	if !h.said("change meals page servings 5") || h.revs[len(h.revs)-1] != sc.Rev {
		t.Fatalf("a tap on +: %v %v", h.calls, h.revs)
	}
	if lay = draw(); value(lay, "servings") != 5.0 {
		t.Errorf("the stepper shows %v after a tap on +, not 5 at once", value(lay, "servings"))
	}
	toggle := zone(lay, "warm", 0)
	d.gesture(touch.Gesture{Kind: touch.Tap, X: toggle.X, Y: toggle.Y})
	if !h.said("change meals page warm false") {
		t.Errorf("a tap on the toggle: %v", h.calls)
	}
	if lay = draw(); value(lay, "warm") != false {
		t.Error("the toggle did not flip at once")
	}
	// The add-on sets the servings to 8 (a patch): that is what shows.
	page := controlsPage()
	page.Children[1] = addonapi.Stepper("servings", "Servings", 8, 1, 12, 1, "people")
	h.patch("meals", addonapi.OnPage, page, addonNow)
	if lay = draw(); value(lay, "servings") != 8.0 {
		t.Errorf("after the add-on's patch the stepper shows %v", value(lay, "servings"))
	}
	// At its min, − does nothing.
	page.Children[1] = addonapi.Stepper("servings", "Servings", 1, 1, 12, 1, "people")
	h.set("meals", addonapi.OnPage, page, addonNow)
	lay = draw()
	n := len(h.calls)
	minus := zone(lay, "servings", -1)
	d.gesture(touch.Gesture{Kind: touch.Tap, X: minus.X, Y: minus.Y})
	if len(h.calls) != n {
		t.Errorf("− at the min sent %v", h.calls[n:])
	}
	// A new scene: what the screen showed of the toggle is dropped.
	if lay = draw(); value(lay, "warm") != true {
		t.Error("a new scene kept the toggle as a tap left it")
	}
}

// A tap on a page dot lights it on the screen at once and sends the add-on its number, with the revision
// of the layout the finger was on, as a stepper's − and + do; a tap on the dot lit already does nothing.
// The add-on's own patch takes over from what the screen showed, and a new scene drops it.
func TestAddonDotsFingers(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	h := sampleHost(t, dotsPage())
	useHost(t, h)
	img := image.NewRGBA(image.Rect(0, 0, showWide, showHigh))
	d := &Display{on: true, poke: make(chan struct{}, 1), r: newRenderer(img)}
	d.openAddon("meals", "Meals")
	draw := func() *sceneLayout {
		s := scene{now: addonNow, phase: "idle"}
		d.addonScene(&s, addonNow)
		d.r.draw(s)
		d.r.zmu.Lock()
		defer d.r.zmu.Unlock()
		return d.r.addon.pageAt.lay
	}
	tap := func(lay *sceneLayout, n int) {
		t.Helper()
		for i, b := range lay.boxes {
			if b.dot && b.tap == "step_dots" && b.step == n {
				_, r := lay.at(i, nil, image.Point{})
				d.gesture(touch.Gesture{Kind: touch.Tap, X: r.Min.X + r.Dx()/2, Y: r.Min.Y + r.Dy()/2})
				return
			}
		}
		t.Fatalf("no dot %d", n)
	}
	lit := func(lay *sceneLayout) any {
		for _, b := range lay.boxes {
			if b.dot && b.tap == "step_dots" {
				return changeValue(b.b)
			}
		}
		return nil
	}
	lay := draw()
	tap(lay, 5)
	sc, _ := h.Scene("meals", addonapi.OnPage)
	if !h.said("change meals page step_dots 5") || h.revs[len(h.revs)-1] != sc.Rev {
		t.Fatalf("a tap on dot 5: %v %v", h.calls, h.revs)
	}
	if lay = draw(); lit(lay) != 5.0 {
		t.Errorf("dot %v is lit after a tap on 5, not 5 at once", lit(lay))
	}
	// A tap on the dot lit already sends nothing.
	n := len(h.calls)
	tap(lay, 5)
	if len(h.calls) != n {
		t.Errorf("a tap on the lit dot sent %v", h.calls[n:])
	}
	// The add-on lights another (a patch): that is what shows.
	page := dotsPage()
	page.Children[2].Children[1] = addonapi.Dots("step_dots", 8, 6)
	page.Children[2].Children[1].Weight = 1
	h.patch("meals", addonapi.OnPage, page, addonNow)
	if lay = draw(); lit(lay) != 6.0 {
		t.Errorf("after the add-on's patch dot %v is lit", lit(lay))
	}
	// A patch that takes dots away from under a tapped one not yet answered: the held dot would be past
	// the last and light none, so the add-on's own lit dot shows.
	tap(lay, 7)
	if lay = draw(); lit(lay) != 7.0 {
		t.Fatalf("dot %v is lit after a tap on 7", lit(lay))
	}
	page.Children[2].Children[1] = addonapi.Dots("step_dots", 7, 6)
	page.Children[2].Children[1].Weight = 1
	h.patch("meals", addonapi.OnPage, page, addonNow)
	if lay = draw(); lit(lay) != 6.0 {
		t.Errorf("after a patch down to 7 dots, dot %v is lit, not the add-on's 6", lit(lay))
	}
	// A new scene: what the screen showed is dropped.
	tap(lay, 0)
	h.set("meals", addonapi.OnPage, dotsPage(), addonNow)
	if lay = draw(); lit(lay) != 2.0 {
		t.Errorf("a new scene kept dot %v lit as a tap left it", lit(lay))
	}
}

// Over the night clock a card shows no stepper or toggle, which would take a finger there.
func TestAddonNightCardHidesControls(t *testing.T) {
	card := addonapi.Column(addonapi.Text("Soup"), addonapi.Stepper("servings", "Servings", 4, 1, 12, 1, ""), addonapi.Toggle("warm", "Warm", true))
	night := withoutPressable(card)
	if len(night.Children) != 1 || night.Children[0].Type != addonapi.BlockText {
		t.Errorf("the night card holds %+v", night.Children)
	}
}

// By day the clock, its date and its timers' line move up clear of an add-on's card, as they do for the
// Next up card, whatever the card's height: nothing of the clock is cut by it.
func TestAddonCardClearsTheClock(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	keepPalette(t)
	h := sampleHost(t, cookingPage())
	useHost(t, h)
	for _, panel := range showPanels()[:2] {
		for name, card := range map[string]addonapi.Block{"short": addonapi.Text("Soup"), "crowded": crowdedCard(), "tall": cardScene()} {
			h.set("meals", addonapi.OnCard, card, addonNow)
			for _, timers := range [][]timer.Countdown{nil, sampleTimers()} {
				s := scene{now: addonNow, phase: "idle", weather: hassSunny(), timers: timers, addonCard: addonCardOf(h, "meals")}
				_, r := addonFrame(t, "", "", panel.wide, panel.high, s)
				top := r.addonCardTop(s)
				r.weatherMu.Lock()
				date := r.dateAt
				r.weatherMu.Unlock()
				// dateAt is the date with a finger's room around it (16 px either way).
				if date.Max.Y-r.s(16) > top {
					t.Errorf("%s, a %s card, timers %v: the date reaches %d, under the card's top %d", panel.name, name, timers != nil, date.Max.Y-r.s(16), top)
				}
			}
		}
	}
}

// With SHOW_PREVIEW set, an add-on's card over the clock by day in every clock style, and the compact
// clock at the foot, on the Show 5 and the Show 8: each makes room for the card, nothing of it under it.
func TestAddonCardOverEveryStyle(t *testing.T) {
	dir := os.Getenv("SHOW_PREVIEW")
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	keepPalette(t)
	h := sampleHost(t, cookingPage())
	useHost(t, h)
	at := addonNow
	var week []hass.Day
	for i, c := range []string{"partlycloudy", "rainy", "sunny", "cloudy", "snowy"} {
		week = append(week, hass.Day{When: at.AddDate(0, 0, i), Condition: c, High: float64(72 - 3*i), Low: float64(51 - 2*i)})
	}
	facts := styleFacts{
		rise: time.Date(2026, 11, 27, 7, 28, 0, 0, time.Local), set: time.Date(2026, 11, 27, 16, 55, 0, 0, time.Local), sunOK: true,
		days: week, places: worldPlaces(nil),
		next: []hass.Event{{Summary: "Dentist", Start: at.Add(83 * time.Minute), End: at.Add(143 * time.Minute)},
			{Summary: "Soccer practice", Start: at.Add(233 * time.Minute), End: at.Add(293 * time.Minute)}},
	}
	t.Cleanup(func() {
		_ = config.Set().Screen().ClockStyle(styleClassic)
		_ = config.Set().Screen().ClockPosition("")
	})
	t.Cleanup(func() { _ = config.Set().Screen().Font("") })
	// Every font the device offers, with a timer's line and without one, the weather up: the preview
	// in the screen's own font with a timer, the check in all of them.
	for _, fam := range fonts.Families() {
		if err := config.Set().Screen().Font(fam.Value); err != nil {
			t.Fatal(err)
		}
		for _, timers := range [][]timer.Countdown{sampleTimers(), nil} {
			preview := fam.Value == "" && timers != nil
			for _, panel := range showPanels()[:2] {
				for _, pos := range []string{"", "bottom-center", "bottom-left"} {
					for _, st := range clockStyles {
						if pos != "" && st.value != styleClassic && st.value != styleAnalog {
							continue // at the foot: the compact clock, and a corner style
						}
						if err := config.Set().Screen().ClockStyle(st.value); err != nil {
							t.Fatal(err)
						}
						if err := config.Set().Screen().ClockPosition(pos); err != nil {
							t.Fatal(err)
						}
						s := scene{now: at, phase: "idle", weather: hassSunny(), style: facts, timers: timers,
							addonCard: addonCardOf(h, "meals")}
						check := []scene{s}
						// And with the footer busy (music playing) and the Call button up, as a device often
						// has them: the card higher and narrower.
						busy := s
						busy.playing, busy.callButton = true, true
						check = append(check, busy)
						name := "addon-card-style-" + strings.ToLower(st.label)
						if pos != "" {
							name += "-" + pos
						}
						if preview {
							addonFrame(t, dir, name+"-"+panel.name, panel.wide, panel.high, s)
						}
						// Nothing of the clock where the card goes: drawn without the card, that room is the ground.
						for k, cs := range check {
							addonCardUnpainted = true
							img, r := addonFrame(t, "", "", panel.wide, panel.high, cs)
							addonCardUnpainted = false
							box, _ := r.addonCardRoom(cs)
							box.Min.Y = r.addonCardTop(cs)
							if st.value == styleGlow { // Glow's ground is its glow
								continue
							}
							// The busy footer's words are the device's, under the card's room: not the clock's.
							if p, ok := inked(img, box, walnut); ok {
								t.Errorf("%s %s at %q, font %q, timers %v, busy %v: the clock draws at %v, under the card %v",
									panel.name, st.label, pos, fam.Value, timers != nil, k == 1, p, box)
							}
						}
					}
				}
			}
		}
	}
}

// A line card (FormLine) over a clock across the middle sits along the foot in the middle, where the card
// goes, the clock's date above it; over a clock at the foot that keeps its place there (the compact clock,
// a style's small version) it sits just above it, on its side, and the clock is drawn exactly as without
// it, in its corner. A tap on it opens the add-on's page and a swipe puts it away; over the night clock
// it is in the night's tone and takes no finger.
func TestAddonLineCard(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	keepPalette(t)
	h := sampleHost(t, cookingPage())
	useHost(t, h)
	h.setLine("meals", lineScene(), addonNow)
	was := show8Clock
	t.Cleanup(func() {
		show8Clock = was
		_ = config.Set().Screen().ClockStyle(styleClassic)
		_ = config.Set().Screen().ClockPosition("")
	})
	cardAt := func(r *renderer) image.Rectangle {
		r.zmu.Lock()
		defer r.zmu.Unlock()
		return r.addon.cardAt.box
	}
	for _, panel := range showPanels()[:2] {
		show8Clock = func() bool { return panel.name == "show8" } // a Show 8's larger corner clock (#873)
		// Across the middle: along the foot in the middle, as tall as its mark and padding, narrower than
		// the card, and under the date.
		for _, timers := range [][]timer.Countdown{nil, sampleTimers()} {
			s := scene{now: addonNow, phase: "idle", weather: hassSunny(), timers: timers, addonCard: addonCardOf(h, "meals")}
			_, r := addonFrame(t, "", "", panel.wide, panel.high, s)
			box := cardAt(r)
			foot, _ := r.addonCardRoom(s)
			m := r.sceneMetrics()
			rad, _ := r.addonLineMark()
			if box.Max.Y != foot.Max.Y || box.Dy() < 2*m.gap[1]+2*rad || box.Dy() >= foot.Dy()/2 || abs(box.Min.X+box.Max.X-panel.wide) > 1 || box.Dx() >= foot.Dx() {
				t.Errorf("%s: a line across the middle at %v, the card's room %v", panel.name, box, foot)
			}
			if top := r.addonCardTop(s); top != box.Min.Y {
				t.Errorf("%s: the clock keeps clear of %d, the line starts at %d", panel.name, top, box.Min.Y)
			}
			r.weatherMu.Lock()
			date := r.dateAt
			r.weatherMu.Unlock()
			if date.Max.Y-r.s(16) > box.Min.Y {
				t.Errorf("%s, timers %v: the date reaches %d, under the line's top %d", panel.name, timers != nil, date.Max.Y-r.s(16), box.Min.Y)
			}
		}

		// At the foot: just above the clock, on its side; the clock as it is without the line.
		for _, pos := range []string{"bottom-left", "bottom-center", "bottom-right"} {
			for _, style := range []string{styleClassic, styleAnalog, styleLED, styleBinary} {
				if err := config.Set().Screen().ClockStyle(style); err != nil {
					t.Fatal(err)
				}
				if err := config.Set().Screen().ClockPosition(pos); err != nil {
					t.Fatal(err)
				}
				for _, busy := range []bool{false, true} {
					s := scene{now: addonNow, phase: "idle", weather: hassSunny(), timers: sampleTimers(), playing: busy, callButton: busy}
					without, _ := addonFrame(t, "", "", panel.wide, panel.high, s)
					s.addonCard = addonCardOf(h, "meals")
					addonCardUnpainted = true
					unpainted, _ := addonFrame(t, "", "", panel.wide, panel.high, s)
					addonCardUnpainted = false
					what := fmt.Sprintf("%s %s at %s, busy %v", panel.name, style, pos, busy)
					if !bytes.Equal(without.Pix, unpainted.Pix) {
						t.Errorf("%s: the clock moved for the line", what)
					}
					_, r := addonFrame(t, "", "", panel.wide, panel.high, s)
					box := cardAt(r)
					if r.footTop <= 0 || box.Max.Y > r.footTop || box.Empty() {
						t.Errorf("%s: the line %v, the clock's top %d", what, box, r.footTop)
					}
					if style != styleClassic && !r.cornered {
						t.Errorf("%s: the style left its corner", what)
					}
					left := r.margin
					if busy {
						left = r.callButtonRect().Max.X + r.s(24)
					}
					switch {
					case pos == "bottom-left" && box.Min.X != left,
						pos == "bottom-right" && box.Max.X != panel.wide-r.margin,
						pos == "bottom-center" && abs(box.Min.X+box.Max.X-panel.wide) > 1:
						t.Errorf("%s: the line at %v", what, box)
					}
					if p, ok := inked(without, box, walnut); ok {
						t.Errorf("%s: the clock draws at %v, under the line %v", what, p, box)
					}
				}
			}
		}
		_ = config.Set().Screen().ClockStyle(styleClassic)
		_ = config.Set().Screen().ClockPosition("")
	}

	// Fingers, by day and at night, on the Show 8.
	img := image.NewRGBA(image.Rect(0, 0, show8Wide, show8High))
	d := &Display{on: true, poke: make(chan struct{}, 1), r: newRenderer(img)}
	s := scene{now: addonNow, phase: "idle"}
	d.addonCardScene(&s, true)
	if s.addonCard == nil || !s.addonCard.line() {
		t.Fatal("no line on the clock")
	}
	s.addonCard.pics = picturesNow
	d.r.draw(s)
	box := cardAt(d.r)
	if !d.addonCardGesture(touch.Gesture{Kind: touch.Tap, X: box.Max.X - 4, Y: box.Min.Y + box.Dy()/2}) || !h.said("asked meals") || d.addon.page != "meals" {
		t.Errorf("a tap on the line: %v, page %q", h.calls, d.addon.page)
	}
	d.addonCardGesture(touch.Gesture{Kind: touch.SwipeLeft, X: box.Min.X + 10, Y: box.Min.Y + box.Dy()/2})
	if !h.said("dismiss meals") {
		t.Errorf("a swipe across the line: %v", h.calls)
	}
	if d.addonCardGesture(touch.Gesture{Kind: touch.Tap, X: box.Min.X + 4, Y: box.Min.Y - 10}) {
		t.Error("a tap above the line was the line's")
	}
	s = scene{now: addonNow, phase: "idle", redClock: true, nightDim: true}
	d.addonCardScene(&s, true)
	if s.addonCard == nil {
		t.Fatal("no line on the night clock")
	}
	s.addonCard.pics = picturesNow
	d.r.draw(s)
	box = cardAt(d.r)
	if d.addonCardGesture(touch.Gesture{Kind: touch.Tap, X: box.Min.X + 10, Y: box.Min.Y + box.Dy()/2}) {
		t.Error("the line over the night clock took a tap")
	}
	if got := d.r.addonCardReserve(s); got != show8High-box.Min.Y+d.r.s(nightInfoGap) {
		t.Errorf("the night clock keeps %d clear for a line from %d", got, box.Min.Y)
	}
	for y := 0; y < show8High; y += 3 {
		for x := 0; x < show8Wide; x += 3 {
			if c := img.RGBAAt(x, y); c.G > nightRed.R || c.B > nightRed.R || c.R > nightRed.R {
				t.Fatalf("a pixel at %d,%d is %v, brighter or bluer than the night's red", x, y, c)
			}
		}
	}
}

// lineChips is news for the glance chips beside a line card.
func lineChips() []home.Chip {
	return []home.Chip{{Icon: "mdi:door", Text: "Back door open"}, {Icon: "mdi:thermometer", Text: "Upstairs 74°"}}
}

// A line by a clock at the foot that keeps its place there sits above the clock and leaves the foot as
// it is without one: the glance chips stay there, and the frame is the one without the line, the line
// aside. A line along the foot (a clock across the middle, a style that keeps the whole screen) takes
// the foot as the card does, and the chips wait.
func TestAddonLineKeepsTheChipsByACornerClock(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	keepPalette(t)
	h := sampleHost(t, cookingPage())
	useHost(t, h)
	h.setLine("meals", lineScene(), addonNow)
	t.Cleanup(func() {
		_ = config.Set().Screen().ClockStyle(styleClassic)
		_ = config.Set().Screen().ClockPosition("")
	})
	for _, panel := range showPanels()[:2] {
		for _, pos := range []string{"", "bottom-left", "bottom-center", "bottom-right"} {
			for _, style := range []string{styleClassic, styleAnalog, styleLED, styleDashboard} {
				if err := config.Set().Screen().ClockStyle(style); err != nil {
					t.Fatal(err)
				}
				if err := config.Set().Screen().ClockPosition(pos); err != nil {
					t.Fatal(err)
				}
				what := fmt.Sprintf("%s %s at %q", panel.name, style, pos)
				img := image.NewRGBA(image.Rect(0, 0, panel.wide, panel.high))
				d := &Display{on: true, poke: make(chan struct{}, 1), r: newRenderer(img)}
				s := scene{now: addonNow, phase: "idle", weather: hassSunny(), glance: lineChips()}
				without, _ := addonFrame(t, "", "", panel.wide, panel.high, s)
				d.addonCardScene(&s, true)
				if s.addonCard == nil || !s.addonCard.line() {
					t.Fatalf("%s: no line on the clock", what)
				}
				byClock := pos != "" && style != styleDashboard
				if kept := len(s.glance) > 0; kept != byClock {
					t.Errorf("%s: the chips kept %v, want %v", what, kept, byClock)
					continue
				}
				if !byClock {
					continue
				}
				addonCardUnpainted = true
				unpainted, _ := addonFrame(t, "", "", panel.wide, panel.high, s)
				addonCardUnpainted = false
				if !bytes.Equal(without.Pix, unpainted.Pix) {
					t.Errorf("%s: the clock or the chips moved for the line", what)
				}
				_, r := addonFrame(t, "", "", panel.wide, panel.high, s)
				r.zmu.Lock()
				box := r.addon.cardAt.box
				r.zmu.Unlock()
				if box.Empty() || r.footTop <= 0 || box.Max.Y > r.footTop {
					t.Errorf("%s: the line %v, the clock's top %d", what, box, r.footTop)
				}
				if p, ok := inked(without, box, walnut); ok {
					t.Errorf("%s: the clock or the chips draw at %v, under the line %v", what, p, box)
				}
			}
		}
	}
}

// A line along the foot sits close under the clock's date, whose tap room reaches a few pixels into the
// line's top in some styles. There a tap is the date's, which opens the calendar, as without the line;
// with no calendar shown the date opens nothing, and the tap there is the line's. The rest of the line
// is the line's either way.
func TestAddonLineLeavesTheDateItsTaps(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	keepPalette(t)
	h := sampleHost(t, cookingPage())
	useHost(t, h)
	h.setLine("meals", lineScene(), addonNow)
	t.Cleanup(func() { _ = config.Set().Screen().ClockStyle(styleClassic) })
	met := 0
	for _, panel := range showPanels()[:2] {
		for _, style := range []string{styleClassic, styleFlip, styleLED, styleBinary, styleNixie, styleStack, styleWords, styleOverlap} {
			if err := config.Set().Screen().ClockStyle(style); err != nil {
				t.Fatal(err)
			}
			img := image.NewRGBA(image.Rect(0, 0, panel.wide, panel.high))
			d := &Display{on: true, poke: make(chan struct{}, 1), r: newRenderer(img)}
			s := scene{now: addonNow, phase: "idle", weather: hassSunny()}
			d.addonCardScene(&s, true)
			if s.addonCard == nil || !s.addonCard.line() {
				t.Fatal("no line on the clock")
			}
			d.r.draw(s)
			d.r.zmu.Lock()
			box := d.r.addon.cardAt.box
			d.r.zmu.Unlock()
			d.r.weatherMu.Lock()
			both := box.Intersect(d.r.dateAt)
			d.r.weatherMu.Unlock()
			what := panel.name + " " + style
			if both.Empty() {
				continue
			}
			met++
			at := image.Pt((both.Min.X+both.Max.X)/2, (both.Min.Y+both.Max.Y)/2)
			tap := touch.Gesture{Kind: touch.Tap, X: at.X, Y: at.Y}
			if err := config.Set().Calendar().Sources([]string{"calendar.family"}); err != nil {
				t.Fatal(err)
			}
			h.mu.Lock()
			h.calls = nil
			h.mu.Unlock()
			if d.addonCardGesture(tap) || h.said("asked meals") || !d.r.dateTapped(at) {
				t.Errorf("%s: a tap at %v, where the line %v meets the date's room, was the line's", what, at, box)
			}
			// Under the date's room the line is the line's.
			if !d.addonCardGesture(touch.Gesture{Kind: touch.Tap, X: at.X, Y: box.Max.Y - 2}) || !h.said("asked meals") {
				t.Errorf("%s: a tap on the line under the date's room was not the line's", what)
			}
			if err := config.Set().Calendar().Sources(nil); err != nil {
				t.Fatal(err)
			}
			h.mu.Lock()
			h.calls = nil
			h.mu.Unlock()
			if !d.addonCardGesture(tap) || !h.said("asked meals") {
				t.Errorf("%s: with no calendar, a tap at %v on the line was not the line's", what, at)
			}
		}
	}
	// Flip and LED draw their date at the foot of their box: the case the line has to give way in.
	if met == 0 {
		t.Error("no style put the date's tap room into the line's: the test looked at nothing")
	}
}

// inked is a pixel in box that is not ground, if there is one.
func inked(img *image.RGBA, box image.Rectangle, ground color.RGBA) (image.Point, bool) {
	for y := box.Min.Y; y < box.Max.Y; y++ {
		for x := box.Min.X; x < box.Max.X; x++ {
			if c := img.RGBAAt(x, y); c != ground {
				return image.Pt(x, y), true
			}
		}
	}
	return image.Point{}, false
}

// The screen-demo add-on's page as a device showed it: in Comic Neue and the Ember theme, with the
// microphone off. A toggle and a stepper sharing a row keep to their own shares, the device's pill sits in
// the name bar beside the way out and the add-on's name stays whole, and the list's rows show no sliver
// at its foot. With SHOW_PREVIEW set it is written there, with the page and the card in every font.
func TestAddonDemoPage(t *testing.T) {
	dir := os.Getenv("SHOW_PREVIEW")
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	keepPalette(t)
	h := sampleHost(t, demoPage())
	useHost(t, h)
	applyTheme(themes[themeIndex("Ember")])
	t.Cleanup(func() { _ = config.Set().Screen().Font("") })
	if err := config.Set().Screen().Font("comicneue"); err != nil {
		t.Fatal(err)
	}
	for _, panel := range showPanels()[:2] {
		v := addonPageOf(h, "meals")
		v.name = "Screen demo (TEST)"
		s := scene{now: addonNow, phase: "idle", muted: true, addonPage: v}
		_, r := addonFrame(t, dir, "addon-demo-comicneue-"+panel.name, panel.wide, panel.high, s)
		r.zmu.Lock()
		lay := r.addon.pageAt.lay
		r.zmu.Unlock()
		var toggle, stepper image.Rectangle
		for i, b := range lay.boxes {
			if b.b == nil {
				continue
			}
			rr, _ := lay.at(i, nil, image.Point{})
			switch {
			case b.b.ID == "warm":
				toggle = rr
			case b.b.ID == "servings" && b.step == 0:
				stepper = rr
			}
		}
		if toggle.Empty() || stepper.Empty() || toggle.Overlaps(stepper) || toggle.Dx() > content(r).Dx()/3 {
			t.Errorf("%s: the toggle at %v and the stepper at %v, in a row of %v", panel.name, toggle, stepper, content(r))
		}
		// The pill in the bar beside the way out, clear of the name's room.
		pill := r.addonPillAt(s)
		bar, closeAt, _ := r.addonPageRooms()
		if pill.Empty() || !pill.In(bar) || pill.Max.X > closeAt.Min.X {
			t.Errorf("%s: the pill at %v, the bar %v, the way out %v", panel.name, pill, bar, closeAt)
		}
	}
	// Each font the device offers, the page and the card, to be looked at.
	if dir == "" {
		return
	}
	for _, fam := range fonts.Families() {
		if err := config.Set().Screen().Font(fam.Value); err != nil {
			t.Fatal(err)
		}
		name := fam.Value
		if name == "" {
			name = "go"
		}
		v := addonPageOf(h, "meals")
		v.name = "Screen demo (TEST)"
		addonFrame(t, dir, "font-"+name+"-page", show8Wide, show8High, scene{now: addonNow, phase: "idle", muted: true, addonPage: v})
		addonFrame(t, dir, "font-"+name+"-card", show8Wide, show8High, scene{now: addonNow, phase: "idle", weather: hassSunny(),
			timers: sampleTimers(), addonCard: addonCardOf(h, "meals")})
	}
}

// content is the page's room for its scene.
func content(r *renderer) image.Rectangle {
	_, _, c := r.addonPageRooms()
	return c
}

// demoPage is the screen-demo test add-on's page as it sets it: a title, a row of chips, a toggle and a
// stepper sharing a row, a picture and a timer's bar beside a list whose rows have a picture or an icon,
// a status line and the way back and on.
func demoPage() addonapi.Block {
	chips := addonapi.Row(addonapi.Block{Type: addonapi.BlockChip, ID: "chip_one", Label: "Chip one", Selected: true},
		addonapi.Chip("chip_two", "Chip two", ""), addonapi.Chip("chip_three", "Chip three", ""))
	toggle, stepper := addonapi.Toggle("warm", "Keep warm", true), addonapi.Stepper("servings", "Servings", 3, 1, 12, 1, "")
	toggle.Weight, stepper.Weight = 1, 1
	var items []addonapi.Block
	for i := 1; i <= 5; i++ {
		r := addonapi.Row(addonapi.Text(fmt.Sprintf("Item %d", i)))
		r.ID = fmt.Sprintf("item_%d", i)
		if i%2 == 0 {
			r.Icon = "mdi:food-apple"
		} else {
			r.Name = "thumb"
		}
		items = append(items, r)
	}
	left := addonapi.Column(addonapi.ImageNamed("dish"), addonapi.Progress(1))
	left.Weight = 2
	list := addonapi.List(addonapi.Section{Heading: "Tap an item", Items: items})
	list.Weight = 3
	middle := addonapi.Row(left, list)
	middle.Weight = 1
	status := addonapi.Block{Type: addonapi.BlockText, ID: "status", Text: "Last: button back", Size: addonapi.SizeSmall}
	on := addonapi.Spacer()
	on.Weight = 1
	return addonapi.Column(addonapi.Title("Screen demo"), chips, addonapi.Row(toggle, stepper), middle, status,
		addonapi.Row(addonapi.Button("back", "Back", "mdi:arrow-left"), on, addonapi.Button("next", "Next", "mdi:arrow-right")))
}

// The Sun style as a device showed it under a card: a Show 8, Comic Neue and Ember, no timer, the footer
// busy and the Call button up. Its weather and daylight line is left out rather than cut by the card.
// With SHOW_PREVIEW set it is written there.
func TestAddonCardOverTheSun(t *testing.T) {
	dir := os.Getenv("SHOW_PREVIEW")
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	keepPalette(t)
	h := sampleHost(t, cookingPage())
	h.set("meals", addonapi.OnCard, crowdedCard(), addonNow)
	useHost(t, h)
	applyTheme(themes[themeIndex("Ember")])
	t.Cleanup(func() {
		_ = config.Set().Screen().Font("")
		_ = config.Set().Screen().ClockStyle(styleClassic)
	})
	if err := config.Set().Screen().Font("comicneue"); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Screen().ClockStyle(styleSun); err != nil {
		t.Fatal(err)
	}
	facts := styleFacts{rise: time.Date(2026, 11, 27, 6, 57, 0, 0, time.Local), set: time.Date(2026, 11, 27, 16, 37, 0, 0, time.Local), sunOK: true}
	s := scene{now: time.Date(2026, 11, 27, 12, 28, 0, 0, time.Local), phase: "idle", weather: hassSunny(), style: facts,
		playing: true, callButton: true, addonCard: addonCardOf(h, "meals")}
	addonFrame(t, dir, "addon-card-sun-comicneue-show8", show8Wide, show8High, s)
	addonCardUnpainted = true
	img, r := addonFrame(t, "", "", show8Wide, show8High, s)
	addonCardUnpainted = false
	box, _ := r.addonCardRoom(s)
	box.Min.Y = r.addonCardTop(s)
	if p, ok := inked(img, box, walnut); ok {
		t.Errorf("the Sun draws at %v, under the card %v", p, box)
	}
}

// During a screen hold on Show, holdAddon closes any settings PIN and blocks askFirst, while tapping Allow
// on setup let-in with Settings Lock enabled shows and accepts the PIN keypad over the hold.
func TestAddonHeldPINPadAndNightSuppress(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	if err := security.Get().SetPIN("2468"); err != nil {
		t.Fatal(err)
	}
	if err := security.Get().SetLockToOpen(true); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pinPress("cancel")
		_ = security.Get().SetPIN("")
	})

	h := sampleHost(t, listPage())
	useHost(t, h)
	img := image.NewRGBA(image.Rect(0, 0, show8Wide, show8High))
	d := &Display{on: true, ceiling: 60, poke: make(chan struct{}, 1), r: newRenderer(img)}

	// Open a settings PIN before the hold starts; holdAddon closes it and askFirst cannot reopen one.
	openPIN("SSH", func() {})
	if !pinNow(time.Now()).open {
		t.Fatal("settings PIN did not open before hold")
	}
	h.setHolding("meals")
	addonSink{d}.Hold("meals")
	if pinNow(time.Now()).open {
		t.Fatal("holdAddon left a settings PIN open")
	}
	openedSheet := false
	d.askFirst(func() { openedSheet = true })
	if openedSheet || pinNow(time.Now()).open {
		t.Fatalf("askFirst opened settings or PIN during hold: sheet=%v pin=%+v", openedSheet, pinNow(time.Now()))
	}

	// Setup let-in Allow opens a reserved PIN pad (forAsk=true), which stays visible and tappable over the hold.
	answerSetup(true, "tok-1")
	p := pinNow(time.Now())
	if !p.open || !p.forAsk {
		t.Fatalf("answerSetup with Settings Lock: %+v, want open forAsk PIN", p)
	}
	s := scene{now: addonNow, phase: "idle", pin: p}
	d.addonScene(&s, addonNow)
	if s.addonPage != nil || !s.pin.open {
		t.Fatalf("reserved PIN pad was wiped or covered by held page: page=%+v pin=%+v", s.addonPage, s.pin)
	}
	d.r.draw(s)
	keys := d.r.pinKeyRects()
	// Tap digits 2, 4, 6, 8 and OK on the drawn PIN pad.
	for _, idx := range []int{1, 3, 5, 7, 11} {
		k := keys[idx]
		if !d.pinGesture(touch.Gesture{Kind: touch.Tap, X: k.Min.X + k.Dx()/2, Y: k.Min.Y + k.Dy()/2}) {
			t.Fatalf("pinGesture ignored key %d during hold", idx)
		}
	}
	if pinNow(time.Now()).open {
		t.Fatal("PIN pad stayed open after entering valid PIN")
	}

	// Night red clock with reminder/announcement arriving while held: addonHeldSuppress keeps redClockFace
	// intact and never falls through to the unheld clock with reminders exposed.
	nightScene := scene{now: addonNow, phase: "idle", redClock: true}
	d.addonScene(&nightScene, addonNow)
	if nightScene.addonPage != nil {
		t.Fatal("addonScene drew over redClockFace")
	}
	nightScene.showReminder = true
	nightScene.showAnnouncement = true
	d.addonHeldSuppress(&nightScene)
	if nightScene.showReminder || nightScene.showAnnouncement || !nightScene.redClockFace() {
		t.Fatalf("reminder/announcement broke night hold: rem=%v ann=%v redFace=%v",
			nightScene.showReminder, nightScene.showAnnouncement, nightScene.redClockFace())
	}

	// A night dashboard opened earlier does not knock off redClockFace while an add-on holds the screen.
	_ = config.Set().Dashboard().Mode(config.DashboardDrawn)
	d.mu.Lock()
	d.dash, d.dashNight = true, true
	d.mu.Unlock()
	dashNightScene := scene{now: addonNow, phase: "idle", redClock: true}
	d.addonScene(&dashNightScene, addonNow)
	d.dashScene(&dashNightScene, false)
	d.addonHeldSuppress(&dashNightScene)
	if dashNightScene.showDash || dashNightScene.dashAsked || !dashNightScene.redClockFace() || dashNightScene.addonPage != nil {
		t.Fatalf("dashNight bypassed redClockFace during hold: showDash=%v dashAsked=%v redFace=%v addonPage=%+v",
			dashNightScene.showDash, dashNightScene.dashAsked, dashNightScene.redClockFace(), dashNightScene.addonPage)
	}
	addonSink{d}.Hold("meals")
	if d.dashNight {
		t.Fatal("holdAddon left dashNight set")
	}

	// openAddon for another add-on is ignored while meals holds; Release keeps meals' page up even if
	// d.addon.page had been cleared.
	d.openAddon("plex", "Plex Remote")
	if d.addon.page != "meals" {
		t.Fatalf("openAddon replaced held page with %q", d.addon.page)
	}
	d.mu.Lock()
	d.addon.page = ""
	d.mu.Unlock()
	h.setHolding("")
	addonSink{d}.Release("meals")
	if d.addon.page != "meals" {
		t.Fatalf("Release did not leave meals' page up: %q", d.addon.page)
	}
}

// widePage is buttons and chips given weights, so they are wider than what they hold: a row of tabs
// sharing the width, a label alone, an icon alone, and the way on as three equal buttons.
func widePage() addonapi.Block {
	weighted := func(b addonapi.Block) addonapi.Block {
		b.Weight = 1
		return b
	}
	tabs := addonapi.Row(weighted(addonapi.Chip("shopping", "Shopping", "mdi:cart")), weighted(addonapi.Chip("plan", "Plan", "mdi:calendar")),
		weighted(addonapi.Block{Type: addonapi.BlockChip, ID: "cooking", Label: "Cooking", Icon: "mdi:pot-steam", Selected: true}))
	tabs.Spacing = "small"
	more := addonapi.Row(weighted(addonapi.Chip("words", "Words alone", "")), weighted(addonapi.Chip("star", "", "mdi:star")))
	more.Spacing = "small"
	return addonapi.Column(tabs, more, addonapi.Block{Type: addonapi.BlockSpacer, Weight: 1},
		addonapi.Row(weighted(addonapi.Button("back", "Back", "mdi:arrow-left")), weighted(addonapi.Button("timer_start", "Start", "mdi:timer-outline")),
			weighted(addonapi.Button("next", "Next", "mdi:arrow-right"))))
}

// The time is at the end of the name bar, before the way out or the device's own pill. It goes when the name or
// the chips leave no room, and never moves them.
func TestAddonBarTime(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	for _, panel := range showPanels()[:2] {
		h := sampleHost(t, barCookingPage())
		useHost(t, h)
		img := image.NewRGBA(image.Rect(0, 0, panel.wide, panel.high))
		d := &Display{on: true, poke: make(chan struct{}, 1), r: newRenderer(img)}
		d.openAddon("meals", "Meals")
		draw := func(now time.Time, name string, muted bool) (string, int) {
			s := scene{now: now, phase: "idle", muted: muted, timers: sampleTimers()}
			d.addonScene(&s, addonNow)
			s.addonPage.pics, s.addonPage.name = picturesNow, name
			d.r.draw(s)
			return string(img.Pix), d.r.addonPillAt(s).Min.X
		}
		bar, closeAt, _ := d.r.addonPageRooms()
		barChips := func() *sceneLayout { return d.r.addon.pageAt.bar }
		later := addonNow.Add(time.Minute)

		was, _ := draw(addonNow, "Meals", false)
		_, at := d.r.addonBarTime(clockText(addonNow), "Meals", barChips(), bar, closeAt, 0)
		if at.Empty() || at.Max.X >= closeAt.Min.X || at.Min.X < bar.Dx()/2 {
			t.Fatalf("%s: the time at %v, the way out %v", panel.name, at, closeAt)
		}
		for i := range barChips().boxes {
			if _, c := barChips().at(i, nil, image.Point{}); c.Overlaps(at) {
				t.Errorf("%s: the time at %v is over a chip at %v", panel.name, at, c)
			}
		}
		now, _ := draw(later, "Meals", false)
		if now == was {
			t.Errorf("%s: a minute later the page is the same picture", panel.name)
		}
		for y := range panel.high {
			for x := range panel.wide {
				if i := img.PixOffset(x, y); now[i:i+4] != was[i:i+4] && !image.Pt(x, y).In(at.Inset(-2)) {
					t.Fatalf("%s: a minute changed the pixel at %d,%d, outside the time at %v", panel.name, x, y, at)
				}
			}
		}

		// The pill keeps its place; the time is before it, or not there.
		_, pill := draw(addonNow, "Meals", true)
		if pill <= 0 {
			t.Fatalf("%s: no pill with the microphone off", panel.name)
		}
		if _, at := d.r.addonBarTime(clockText(addonNow), "Meals", nil, bar, closeAt, pill); at.Empty() || at.Max.X >= pill {
			t.Errorf("%s: with a pill at %d the time is at %v", panel.name, pill, at)
		}

		// No room: a long name leaves the bar as it was without a time.
		long := strings.Repeat("Meals from the Family Recipe Box ", 4)
		was, _ = draw(addonNow, long, false)
		if now, _ = draw(later, long, false); now != was {
			t.Errorf("%s: the time was drawn beside a name with no room for it", panel.name)
		}
	}
}

// A page's bar chips are drawn in the name bar after the name, short of the way out, and the page keeps
// its whole content; a tap on one is a tap on a chip. With a name too long for them beside it they are a
// row at the top of the content instead, all of them, and the page starts under it. The device's pill
// (the microphone off) takes its room from the chips, not the page, which does not move for it.
func TestAddonBarChips(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	for _, panel := range showPanels()[:2] {
		h := sampleHost(t, barCookingPage())
		useHost(t, h)
		img := image.NewRGBA(image.Rect(0, 0, panel.wide, panel.high))
		d := &Display{on: true, poke: make(chan struct{}, 1), r: newRenderer(img)}
		d.openAddon("meals", "Meals")
		draw := func(name string, muted bool) (scene, *sceneLayout, *sceneLayout, map[string]image.Rectangle) {
			s := scene{now: addonNow, phase: "idle", muted: muted, timers: sampleTimers()}
			d.addonScene(&s, addonNow)
			s.addonPage.pics = picturesNow
			if name != "" {
				s.addonPage.name = name
			}
			d.r.draw(s)
			d.r.zmu.Lock()
			lay, chips := d.r.addon.pageAt.lay, d.r.addon.pageAt.bar
			d.r.zmu.Unlock()
			if chips == nil {
				t.Fatalf("%s: no bar chips laid out", panel.name)
			}
			at := map[string]image.Rectangle{}
			for i, b := range chips.boxes {
				if b.tap != "" {
					_, at[b.tap] = chips.at(i, nil, image.Point{})
				}
			}
			return s, lay, chips, at
		}
		bar, closeAt, content := d.r.addonPageRooms()

		s, lay, _, at := draw("", false)
		if len(at) != 3 {
			t.Fatalf("%s: bar chips drawn %v", panel.name, at)
		}
		if lay.room != content {
			t.Errorf("%s: with the chips in the bar the page's room is %v, not all of %v", panel.name, lay.room, content)
		}
		name := sceneFace(d.r.faceKey(), d.r.sceneMetrics().text[1], true)
		nameEnd := bar.Min.X + d.r.s(cardInBase) + 2*d.r.s(18) + d.r.s(14) + d.r.width(name, "Meals")
		last := 0
		for _, id := range []string{"shopping", "plan", "cooking"} {
			c := at[id]
			if !c.In(bar) || c.Min.X <= nameEnd || c.Max.X > closeAt.Min.X || c.Min.X < last {
				t.Errorf("%s: the bar chip %s at %v: not in the bar %v after the name (%d), in order, short of the way out %v",
					panel.name, id, c, bar, nameEnd, closeAt)
			}
			last = c.Max.X
		}
		plan := at["plan"]
		d.gesture(touch.Gesture{Kind: touch.Tap, X: plan.Min.X + plan.Dx()/2, Y: plan.Min.Y + plan.Dy()/2})
		if !h.said("touch meals page plan") {
			t.Errorf("%s: a tap on a bar chip: %v", panel.name, h.calls)
		}

		// The microphone off: its pill keeps its place at the bar's end. The chips stay in the bar only
		// whole and short of it, the page where it was; otherwise they are the row at the top and the
		// page starts under it. No chip is cut either way.
		sc, _ := h.Scene("meals", addonapi.OnPage)
		l := &sceneLayouter{p: &d.r.paint, m: d.r.sceneMetrics(), k: d.r.faceKey()}
		whole := map[string]int{}
		want := l.m.gap[1] * (len(sc.Root.Bar) - 1)
		for i := range sc.Root.Bar {
			whole[sc.Root.Bar[i].ID] = l.pressWidth(&sc.Root.Bar[i], content.Dx())
			want += whole[sc.Root.Bar[i].ID]
		}
		s, lay, _, at = draw("", true)
		pill := d.r.addonPillAt(s)
		if pill.Empty() {
			t.Fatalf("%s: no pill with the microphone off", panel.name)
		}
		inBar := at["shopping"].In(bar)
		for id, c := range at {
			if c.Dx() < whole[id] {
				t.Errorf("%s: with the pill up the chip %s is %d wide, cut from %d", panel.name, id, c.Dx(), whole[id])
			}
			if c.In(bar) != inBar {
				t.Errorf("%s: with the pill up the chips are split between the bar and the row: %v", panel.name, at)
			}
			if inBar && c.Overlaps(pill) {
				t.Errorf("%s: the bar chip %s at %v is under the pill %v", panel.name, id, c, pill)
			}
			if !inBar && c.Min.Y != content.Min.Y {
				t.Errorf("%s: with the pill up the chip %s at %v, not a row at the top of %v", panel.name, id, c, content)
			}
		}
		if inBar != (lay.room == content) {
			t.Errorf("%s: with the pill up the chips in the bar %v, the page's room %v of %v", panel.name, inBar, lay.room, content)
		}

		// Where the pill begins decides it: room for every chip whole before it keeps them in the bar,
		// a pixel less sends all of them to the row at the top, every one of them there to tap.
		var kept addonLaid
		fits := nameEnd + d.r.s(24) + want + d.r.s(14)
		for _, end := range []int{fits, fits - 1, nameEnd + d.r.s(24) + d.r.s(100)} {
			laid, room := d.r.addonBarChips(&kept, "meals", "Meals", sc, bar, closeAt, content, end)
			n := 0
			for i, b := range laid.boxes {
				if b.tap == "" {
					continue
				}
				n++
				_, c := laid.at(i, nil, image.Point{})
				if c.Dx() < whole[b.tap] {
					t.Errorf("%s: with the pill at %d the chip %s is %d wide, cut from %d", panel.name, end, b.tap, c.Dx(), whole[b.tap])
				}
				switch {
				case end == fits && (!c.In(bar) || c.Max.X > end-d.r.s(14) || room != content):
					t.Errorf("%s: with room for them whole before the pill at %d the chip %s at %v, the page's room %v", panel.name, end, b.tap, c, room)
				case end < fits && (c.Min.Y != content.Min.Y || c.Max.Y > room.Min.Y):
					t.Errorf("%s: with the pill at %d the chip %s at %v, not a row over the page's room %v", panel.name, end, b.tap, c, room)
				}
			}
			if n != 3 {
				t.Errorf("%s: with the pill at %d, %d chips left to tap", panel.name, end, n)
			}
		}

		// A name too long for the chips beside it: all of them a row at the top of the page.
		_, lay, _, at = draw("Meals from the Family Recipe Box and Kitchen", false)
		if len(at) != 3 {
			t.Fatalf("%s: with a long name the chips drawn %v", panel.name, at)
		}
		for id, c := range at {
			if !c.In(content) || c.Min.Y != content.Min.Y {
				t.Errorf("%s: with a long name the chip %s at %v, not at the top of %v", panel.name, id, c, content)
			}
			if c.Max.Y > lay.room.Min.Y {
				t.Errorf("%s: the chip %s at %v reaches into the page's room %v", panel.name, id, c, lay.room)
			}
		}
		h.calls = nil
		cooking := at["cooking"]
		d.gesture(touch.Gesture{Kind: touch.Tap, X: cooking.Min.X + cooking.Dx()/2, Y: cooking.Min.Y + cooking.Dy()/2})
		if !h.said("touch meals page cooking") {
			t.Errorf("%s: a tap on a bar chip in the row: %v", panel.name, h.calls)
		}

		// A page without bar chips leaves nothing of them to tap.
		h.set("meals", addonapi.OnPage, cookingPage(), addonNow)
		s = scene{now: addonNow, phase: "idle"}
		d.addonScene(&s, addonNow)
		d.r.draw(s)
		d.r.zmu.Lock()
		gone := d.r.addon.pageAt.bar
		d.r.zmu.Unlock()
		if gone != nil {
			t.Errorf("%s: a page without bar chips kept some to tap", panel.name)
		}
	}
}

// barCookingPage is the cooking page with its view chips handed to the name bar (addonapi.Block.Bar)
// rather than in a row of their own.
func barCookingPage() addonapi.Block {
	page := cookingPage()
	page.Bar = page.Children[0].Children
	page.Children = page.Children[1:]
	return page
}

// smallControlsPage is controlsPage with its stepper small, a chip's height.
func smallControlsPage() addonapi.Block {
	page := controlsPage()
	page.Children[1].Size = addonapi.SizeSmall
	return page
}
