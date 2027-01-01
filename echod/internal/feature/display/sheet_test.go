//go:build !dot && !spot

package display

import (
	"bytes"
	"fmt"
	"image"
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addonhost"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/touch"
	"github.com/HuskerMinion/techo5/echod/internal/lib/skinpack"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
)

func testRenderer() *renderer { return newRenderer(image.NewRGBA(image.Rect(0, 0, 960, 480))) }

// A tap takes the topmost thing under it; a near miss takes what it nearly hit; and with a list open,
// nothing under the list can be reached, only its choices or the tap that puts it away.
func TestZoneAt(t *testing.T) {
	r := testRenderer()
	r.zones = []zone{
		{r: image.Rect(0, 0, 100, 100), kind: zoneRow, id: "under"},
		{r: image.Rect(40, 40, 60, 60), kind: zoneRow, id: "over"},
		{r: image.Rect(300, 300, 340, 340), kind: zoneRow, id: "small"},
	}
	for _, c := range []struct {
		x, y int
		want string
	}{{10, 10, "under"}, {50, 50, "over"}, {320, 320, "small"}, {345, 320, "small"}, {400, 400, ""}} {
		z, ok := r.zoneAt(c.x, c.y)
		if got := map[bool]string{true: z.id, false: ""}[ok]; got != c.want {
			t.Errorf("tap at %d,%d = %q, want %q", c.x, c.y, got, c.want)
		}
	}

	r.zones = append(r.zones,
		zone{r: r.dst.Rect, kind: zoneDismiss},
		zone{r: image.Rect(500, 100, 700, 150), kind: zoneOption, opt: 3})
	if z, _ := r.zoneAt(50, 50); z.kind != zoneDismiss {
		t.Errorf("with a list open, a tap on the row under it reached %v", z.kind)
	}
	if z, _ := r.zoneAt(600, 155); z.kind != zoneOption || z.opt != 3 {
		t.Errorf("a near miss on a choice = %+v, want choice 3", z)
	}
}

// sheetScene is a settings screen on a category, with enough in it to draw every kind of row.
func sheetScene(cat category) scene {
	now := time.Date(2026, 9, 18, 15, 0, 0, 0, time.Local)
	s := scene{now: now, snooze: 9}
	s.sheet = settings{cat: cat, now: now, brightness: 75, volume: 5, name: "Kitchen", version: "v0.0.0",
		slot: "a", address: "192.168.1.50", wifiName: "HomeWiFi", wifiOK: true, weather: "Home"}
	s.bt.Available, s.bt.Remembered = true, "Speaker"
	s.security.SSHAvailable, s.security.Encrypted = true, true
	s.alarms.Local = []config.Alarm{{ID: "a", Hour: 6, Minute: 30, Days: config.DaysWeekdays, On: true}}
	return s
}

// Every category, and each editor, draws its rows with somewhere to tap for every row that does
// something, and all of it on the screen.
func TestEveryCardDraws(t *testing.T) {
	cases := map[string]scene{}
	for c := category(0); c < categories; c++ {
		cases[categoryNames[c]] = sheetScene(c)
	}
	editor := sheetScene(catAlarms)
	editor.draft = &alarmDraft{alarm: editor.alarms.Local[0]}
	cases["alarm editor"] = editor
	colors := sheetScene(catDisplay)
	colors.sheet.colors = true
	cases["custom colors"] = colors

	for name, s := range cases {
		r := testRenderer()
		r.settingsScreen(s)
		v := categoryCard(s.view())
		if len(v.rows) == 0 {
			t.Errorf("%s: no rows", name)
			continue
		}
		ids := map[string]bool{}
		cats, done := 0, 0
		for _, z := range r.zones {
			if !z.r.In(r.dst.Rect) || z.r.Empty() {
				t.Errorf("%s: zone %+v is off the screen or empty", name, z)
			}
			switch z.kind {
			case zoneRow:
				ids[z.id] = true
			case zoneCat:
				cats++
			case zoneDone:
				done++
			}
		}
		if cats != int(categories) || done != 1 {
			t.Errorf("%s: %d categories and %d Done on the rail, want %d and 1", name, cats, done, categories)
		}
		// The rows in view: every one with an id can be tapped.
		shown := (r.h - 2*r.cardIn() - r.headerH() - 8) / r.rowH()
		for i, row := range v.rows {
			if i < shown && row.id != "" && !ids[row.id] {
				t.Errorf("%s: row %q has nowhere to tap", name, row.label)
			}
		}
	}
}

// A card with more rows than fit scrolls, as far as its last row and no further, and nothing it
// draws while scrolled can be tapped outside the list.
func TestCardScrolls(t *testing.T) {
	s := sheetScene(catAlarms)
	s.alarms.Local = nil
	for i := range 10 {
		s.alarms.Local = append(s.alarms.Local, config.Alarm{ID: fmt.Sprint(i), Hour: i + 5, On: true})
	}
	r := testRenderer()
	r.settingsScreen(s)
	cardMax, _ := r.scrollLimits()
	// However many rows the card has ended up with — alarms, the timers, and the settings under them.
	all := alarmsCard(s.view()).rows
	rows := len(all)
	if want := r.rowsHeight(r.nextCard(r.w, r.h), all) - (r.h - 2*r.cardIn() - r.headerH() - 8); cardMax != want {
		t.Fatalf("%d rows scroll %d, want %d", rows, cardMax, want)
	}

	s.sheet.cardScroll = cardMax + 500 // held to the end
	r.settingsScreen(s)
	list := image.Rect(r.railW(), r.cardIn()+r.headerH(), r.w-r.cardIn(), r.h-r.cardIn()-8)
	var last bool
	for _, z := range r.zones {
		if z.kind == zoneRow && !z.r.In(list) {
			t.Errorf("row zone %+v outside the list %v", z, list)
		}
		last = last || z.id == "alarmwords"
	}
	if !last {
		t.Error("scrolled to the end, the last row cannot be tapped")
	}
}

// Short lists sit in columns with every choice in view; a long one is a single column that scrolls.
func TestPickerLayout(t *testing.T) {
	for _, n := range []int{4, 13, 30} {
		p := pickerView{title: "List", cur: 0}
		for i := range n {
			p.opts = append(p.opts, fmt.Sprintf("Choice %d", i+1))
		}
		r := testRenderer()
		r.pending = r.pending[:0]
		pickMax := r.picker(p, 0)
		var opts []image.Rectangle
		for _, z := range r.pending {
			if z.kind == zoneOption {
				opts = append(opts, z.r)
			}
		}
		switch {
		case n <= pickScrollOver && (pickMax != 0 || len(opts) != n):
			t.Errorf("%d choices: scroll %d, %d in view; want 0 and all", n, pickMax, len(opts))
		case n > pickScrollOver && (pickMax <= 0 || len(opts) > pickRows+1):
			t.Errorf("%d choices: scroll %d, %d in view; want a scroll and at most %d", n, pickMax, len(opts), pickRows+1)
		}
		for i := range opts {
			for j := i + 1; j < len(opts); j++ {
				if opts[i].Inset(8).Overlaps(opts[j].Inset(8)) {
					t.Errorf("%d choices: %d and %d overlap", n, i, j)
				}
			}
		}
	}
}

// Screenshots for publishing hide station names: call letters say where the owner lives.
func TestDemoHidesStations(t *testing.T) {
	s := scene{drawerTab: drawerRadio, demo: true}
	s.radio = home.Radio{Configured: true, Stations: []string{"101.1 WXYZ", "88.5 KABC"}}
	rows, _ := drawerRows(s)
	for _, row := range rows {
		if strings.Contains(row.label, "WXYZ") || strings.Contains(row.label, "KABC") {
			t.Errorf("demo shows %q", row.label)
		}
	}
	s.demo = false
	rows, _ = drawerRows(s)
	if rows[1].label != "101.1 WXYZ" {
		t.Errorf("without demo, first station = %q", rows[1].label)
	}
}

// A paused track still has a Stop row: Music Assistant ends its stream when it pauses, so a remote's track
// paused from here is held for the screen with play offered. The page said "Paused" and this list said
// nothing, because playing was the only thing its gate knew about.
func TestAPausedTrackStillHasAStopRow(t *testing.T) {
	s := scene{drawerTab: drawerRadio}
	s.radio = home.Radio{Configured: true, Stations: []string{"101.1 WXYZ"}, Paused: true}

	rows, _ := drawerRows(s)
	if len(rows) < 2 || rows[1].label != "Stop the radio" {
		t.Errorf("rows = %+v with a paused track, want a Stop row first", rows)
	}
}

// A stop in a grouped room stops the group, and the row says so rather than doing something bigger than its
// words. What changes is who else it reaches, so the label stays the row's own.
func TestTheStopRowSaysWhenItStopsTheGroup(t *testing.T) {
	s := scene{drawerTab: drawerRadio}
	s.radio = home.Radio{Configured: true, Stations: []string{"■ Stop", "101.1 WXYZ"}, Playing: true}

	rows, _ := drawerRows(s)
	if len(rows) < 2 || rows[1].label != "Stop the radio" || rows[1].sub != "" {
		t.Fatalf("stop row = %+v, want the radio and nothing more", rows)
	}

	s.radio.Grouped = true
	rows, _ = drawerRows(s)
	if len(rows) < 2 || rows[1].label != "Stop the radio" || rows[1].sub != "all rooms in the group" {
		t.Errorf("stop row = %+v in a grouped room, want the group said", rows)
	}
}

// The swipe that opened the settings keeps reporting notches until its finger lifts; those do not
// scroll. Another swipe does, a notch at a time, and stops at the ends.
func TestSheetSwipe(t *testing.T) {
	d := &Display{r: testRenderer()}
	d.r.cardMax = 100
	d.openedBy = image.Pt(480, 30)
	d.sheetSwipe(touch.Gesture{Kind: touch.SwipeUp, X: 480, Y: 30})
	if d.cardScroll != 0 {
		t.Fatalf("the opening swipe scrolled to %d", d.cardScroll)
	}
	for range 5 {
		d.sheetSwipe(touch.Gesture{Kind: touch.SwipeUp, X: 600, Y: 300})
	}
	if d.cardScroll != 100 {
		t.Errorf("five notches up = %d, want held at 100", d.cardScroll)
	}
	d.sheetSwipe(touch.Gesture{Kind: touch.SwipeDown, X: 600, Y: 300})
	if d.cardScroll != 100-notchPx {
		t.Errorf("a notch back = %d, want %d", d.cardScroll, 100-notchPx)
	}
}

func TestSheetWords(t *testing.T) {
	defer clock24.Store(clock24.Load())
	clock24.Store(false)
	if got := nightText("22-6"); got != "10 PM – 6 AM" {
		t.Errorf("nightText = %q", got)
	}
	if got := nightText(""); got != "Never" {
		t.Errorf("nightText(off) = %q", got)
	}
	clock24.Store(true)
	if got := nightText("22-6"); got != "22:00 – 06:00" {
		t.Errorf("24-hour nightText = %q", got)
	}

	if repeatName(config.DaysWeekdays) != "Weekdays" || repeatName(0x05) != "Custom" {
		t.Error("repeatName")
	}
	now := time.Date(2026, 9, 18, 15, 0, 0, 0, time.Local)
	for at, want := range map[time.Time]string{
		now.Add(time.Hour): "Today", now.Add(20 * time.Hour): "Tomorrow", now.Add(72 * time.Hour): "Monday",
	} {
		if got := dayWord(at, now); got != want {
			t.Errorf("dayWord(%v) = %q, want %q", at, got, want)
		}
	}
}

// Changing category repaints the parts of the screen that depend on it; the rest is kept. On the
// Show this is what a tap on the rail waits for.
func BenchmarkCategorySwitch(b *testing.B) {
	r := testRenderer()
	scenes := make([]scene, categories)
	for c := range scenes {
		scenes[c] = sheetScene(category(c))
	}
	r.settingsScreen(scenes[0])
	b.ResetTimer()
	for i := range b.N {
		r.settingsScreen(scenes[(i+1)%len(scenes)])
	}
}

// Opening a list over the card: the long Theme list, in columns.
func BenchmarkPickerOpen(b *testing.B) {
	r := testRenderer()
	s := sheetScene(catDisplay)
	s.sheet.picker = "theme"
	b.ResetTimer()
	for range b.N {
		r.settingsScreen(s)
	}
}

// The camera's own sound is what the device plays, so it is a Sound setting and belongs on that card. It
// went under Display first, where the rows are about the screen — brightness, night, the clock, whether a
// camera is up — and a sound setting among them is one nobody looks for.
func TestTheCameraSoundSettingIsUnderSound(t *testing.T) {
	inCard := func(cat category, id string) bool {
		rows, _ := categoryRows(sheetView{st: settings{cat: cat}})
		for _, r := range rows {
			if r.id == id {
				return true
			}
		}
		return false
	}

	if !inCard(catSound, "camerasound") {
		t.Error("the camera's sound is not on the Sound card")
	}
	if inCard(catDisplay, "camerasound") {
		t.Error("the camera's sound is still on the Display card")
	}
	// And what stayed where it was: how long a view stays up is about the screen, not the sound.
	if !inCard(catDisplay, "camtime") {
		t.Error("the camera time row went with it: how long a view stays up is a screen setting")
	}
}

// A row whose line under the label is too long gives up the end of that line, not its value. On the
// Show 5, Screen language showed "Match…" for "Match all" and Turn screen "Cla…" for "Classic": the words
// were kept 16 pixels clear of the control but the value was fitted 24 clear of the words.
func TestACutLineLeavesTheValueWhole(t *testing.T) {
	r := testRenderer()
	fc := r.faces()
	row := settingRow{id: "screenlang", label: "Screen language", sub: "What this screen listens for, not what the assistant speaks",
		kind: ctlChoice, value: "Match all"}
	for w := 520; w <= 760; w += 20 {
		card := image.Rect(0, 0, w, 400)
		_, sub, end := r.rowWords(card, row, fc.label)
		if sub == row.sub {
			t.Fatalf("card %d wide: the line was not cut, so this does not test anything", w)
		}
		right := card.Max.X - r.s(26)
		if room := right - 58 - end - r.s(rowGap); r.fit(fc.value, row.value, room) != row.value {
			t.Errorf("card %d wide: the value is cut to %q", w, r.fit(fc.value, row.value, room))
		}
	}
}

// A screen without a microphone (the Skylight Calendar) offers nothing that needs one: no calls, no
// voice settings, no intercom, no Assist on the clock and no Announce or Call tab in the drawer.
func TestNoMicrophoneRows(t *testing.T) {
	useConfig(t, t.TempDir()+"/state.json")
	restore := hasMicrophone
	t.Cleanup(func() { hasMicrophone = restore })
	ids := func() map[string]bool {
		m := map[string]bool{}
		for _, cat := range []category{catDisplay, catSound} {
			rows, _ := categoryRows(sheetView{st: settings{cat: cat}})
			for _, r := range rows {
				m[r.id] = true
			}
		}
		return m
	}
	needMic := []string{"callbutton", "callscreen", "turnstyle", "mic", "wakeword", "wakesens", "waketone", "dnd"}
	hasMicrophone = func() bool { return true }
	with := ids()
	for _, id := range append(needMic, "clocktap", "hasounds") {
		if !with[id] {
			t.Errorf("with a microphone, no %s row", id)
		}
	}
	if len(shownTabs()) != len(drawerTabs) || clockTapOptions()[0] != "Assist" {
		t.Error("with a microphone, a drawer tab or the Assist tap is missing")
	}
	hasMicrophone = func() bool { return false }
	without := ids()
	for _, id := range needMic {
		if without[id] {
			t.Errorf("without a microphone, the %s row is still there", id)
		}
	}
	if !without["clocktap"] || !without["hasounds"] {
		t.Error("without a microphone, the clock tap or the sounds row went too")
	}
	for _, o := range clockTapOptions() {
		if o == "Assist" {
			t.Error("without a microphone, the clock tap still offers Assist")
		}
	}
	if config.Get().Screen.ClockTap == "" && clockTapOptions()[clockTapIndex()] != "Dashboard" {
		t.Error("a tap kept as Assist does not read as Dashboard without a microphone")
	}
	for _, tab := range shownTabs() {
		if tab == "Announce" || tab == "Call" {
			t.Errorf("without a microphone, the drawer has a %s tab", tab)
		}
	}
}

// An add-on skin keeps the same skin id when it sends a revised pack. If the five base colors stay
// the same while the card styling changes, the settings base and shell cache keys must still change
// so the card is redrawn instead of showing the old cached shell.
func TestSettingsBaseRedrawsWhenAddonSkinPackChanges(t *testing.T) {
	oldWalnut, oldAmber, oldCream, oldDim, oldEmber := walnut, amber, cream, dim, ember
	t.Cleanup(func() {
		walnut, amber, cream, dim, ember = oldWalnut, oldAmber, oldCream, oldDim, oldEmber
	})
	h, _ := useSkinHost(t)
	h.addons = []addonhost.SkinAddon{{ID: "kit", Name: "Field kit"}}

	parse := func(cardJSON string) *skinpack.Pack {
		t.Helper()
		raw := `{"skin": 1, "id": "paper", "name": "Paper",
			"colors": {"ground": "#f6f1e3", "accent": "#1f4fa8", "text": "#1d2430", "dim": "#4a5260", "rules": "#d9d1c4"},
			"font": "inter", "card": ` + cardJSON + `}`
		p, _, err := skinpack.Parse([]byte(raw), nil, skinpack.Options{KnownFont: skinKnownFont})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}

	h.packs["kit"] = addonhost.SkinPacked{Pack: parse(`{"radius": 0, "fill": "solid"}`), Gen: 1}
	refreshAddonSkins()
	if err := config.Set().Screen().Skin(addonSkinPrefix + "kit"); err != nil {
		t.Fatal(err)
	}
	applyTheme(current())

	r := testRenderer()
	r.settingsBase(catDisplay, "Display", "Look")
	firstBaseKey, firstShellKey := r.baseKey, r.shellKey
	firstBasePix := bytes.Clone(r.base.Pix)
	firstShellPix := bytes.Clone(r.shell.Pix)

	// Refreshing at the same generation keeps the same pack pointer and cache keys.
	refreshAddonSkins()
	r.settingsBase(catDisplay, "Display", "Look")
	if r.baseKey != firstBaseKey || r.shellKey != firstShellKey {
		t.Fatal("refreshing the same add-on pack generation changed the settings cache keys")
	}

	// A new generation with the same five base colors and a different card look changes both keys
	// and redraws the cached shell and base.
	h.packs["kit"] = addonhost.SkinPacked{
		Pack: parse(`{"radius": 28, "outline": 3, "fill": "gradient", "gradient": "#fffaf0"}`),
		Gen:  2,
	}
	refreshAddonSkins()
	applyTheme(current())
	r.settingsBase(catDisplay, "Display", "Look")
	if r.baseKey == firstBaseKey {
		t.Error("settingsBase kept the same cache key after the add-on pack changed")
	}
	if r.shellKey == firstShellKey {
		t.Error("settingsShell kept the same cache key after the add-on pack changed")
	}
	if bytes.Equal(r.shell.Pix, firstShellPix) {
		t.Error("settingsShell pixels did not change after the add-on card look changed")
	}
	if bytes.Equal(r.base.Pix, firstBasePix) {
		t.Error("settingsBase pixels did not change after the add-on card look changed")
	}
}

// Wake word picker selection resolves by recorded ID/drawn label rather than indexing the current
// AssistantModels() slice, so an add-on registering or unregistering words while the picker is
// open cannot choose a shifted neighbor.
func TestWakeWordPickerResolvesByIDWhenListShifts(t *testing.T) {
	initial := []wake.Model{
		{ID: "addon_a:alexa", Phrase: "Alexa (A)", Kind: wake.KindAddon, Addon: "a"},
		{ID: "hey_jarvis", Phrase: "Hey Jarvis", Kind: wake.KindMicroWakeWord},
		{ID: "okay_nabu", Phrase: "Okay Nabu", Kind: wake.KindMicroWakeWord},
	}
	wakeWordShown.Lock()
	wakeWordShown.ids = []string{"addon_a:alexa", "hey_jarvis", "okay_nabu"}
	wakeWordShown.opts = []string{"Alexa (A)", "Hey Jarvis", "Okay Nabu"}
	wakeWordShown.Unlock()
	t.Cleanup(func() {
		wakeWordShown.Lock()
		wakeWordShown.ids = nil
		wakeWordShown.opts = nil
		wakeWordShown.Unlock()
	})

	// Add-on unregisters before the tap lands, shifting index 1 from hey_jarvis to okay_nabu.
	afterDrop := initial[1:]
	if got := resolveWakeWordChoice(1, "Hey Jarvis", afterDrop); got != "hey_jarvis" {
		t.Fatalf("resolveWakeWordChoice after list shift = %q, want hey_jarvis", got)
	}
	// Tapping the vanished add-on word at index 0 must return "" rather than picking hey_jarvis.
	if got := resolveWakeWordChoice(0, "Alexa (A)", afterDrop); got != "" {
		t.Fatalf("resolveWakeWordChoice on vanished add-on word = %q, want empty", got)
	}
	// Even if a redraw already updated wakeWordShown before the tap ran, drawn matches hey_jarvis.
	wakeWordShown.Lock()
	wakeWordShown.ids = []string{"hey_jarvis", "okay_nabu"}
	wakeWordShown.opts = []string{"Hey Jarvis", "Okay Nabu"}
	wakeWordShown.Unlock()
	if got := resolveWakeWordChoice(1, "Hey Jarvis", afterDrop); got != "hey_jarvis" {
		t.Fatalf("resolveWakeWordChoice after redraw = %q, want hey_jarvis", got)
	}
}

func TestWakeThresholdRowsUseWordDefaults(t *testing.T) {
	useConfig(t, t.TempDir()+"/state.json")
	restore := hasMicrophone
	hasMicrophone = func() bool { return true }
	t.Cleanup(func() { hasMicrophone = restore })

	rowValue := func(id string) string {
		t.Helper()
		rows, _ := categoryRows(sheetView{st: settings{cat: catSound}})
		for _, r := range rows {
			if r.id == id {
				return r.value
			}
		}
		t.Fatalf("row %q not found on Sound card", id)
		return ""
	}

	if err := config.Set().Wake(0).ID("home_assistant"); err != nil {
		t.Fatal(err)
	}
	if got := rowValue("wakesens"); got != "0.75" {
		t.Errorf("wakesens on home_assistant = %q, want 0.75", got)
	}
	if got := rowValue("wakesensplaying"); got != "0.70" {
		t.Errorf("wakesensplaying on home_assistant = %q, want 0.70", got)
	}

	if err := config.Set().Wake(0).ID("computer"); err != nil {
		t.Fatal(err)
	}
	if got := rowValue("wakesens"); got != "0.85" {
		t.Errorf("wakesens on computer = %q, want 0.85", got)
	}
	if got := rowValue("wakesensplaying"); got != "0.75" {
		t.Errorf("wakesensplaying on computer = %q, want 0.75", got)
	}
}
