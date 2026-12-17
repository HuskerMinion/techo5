//go:build !dot && !spot

package display

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
)

// alarmPanels is a view with an alarm panel's tile, for a tap to land on.
func alarmPanels() dashboard.Drawn { return alarmPanelsIn("disarmed") }

// alarmPanelsIn is the same page with the house's tile showing state, as the panel would.
func alarmPanelsIn(state string) dashboard.Drawn {
	return dashboard.Drawn{Sections: []dashboard.Section{{Blocks: []dashboard.Block{
		{Heading: "Security"},
		{Tiles: []dashboard.Tile{
			{Entity: "alarm_control_panel.house", Name: "House", Icon: "shield-home", Value: alarmWords[""][state]},
			{Entity: "alarm_control_panel.shed", Name: "Shed", Icon: "shield-home", Value: "Disarmed", Tap: &dashboard.Action{}},
		}},
	}}}}
}

const allArms = dashboard.AlarmArmHome | dashboard.AlarmArmAway | dashboard.AlarmArmNight | dashboard.AlarmTrigger |
	dashboard.AlarmArmCustomBypass | dashboard.AlarmArmVacation

func house(state, format string, armRequired bool) dashboard.AlarmNow {
	return dashboard.AlarmNow{Entity: "alarm_control_panel.house", Name: "House", State: state, Features: allArms,
		CodeFormat: format, ArmRequired: armRequired}
}

type alarmCalls struct {
	list [][3]string
	via  []string // "secret" (the device's encrypted action) or "link" (the dashboard's own)
	// reply is how Home Assistant answers the device's own action: nil, an error; silent is no answer
	// until the test gives it (late).
	reply  error
	silent bool
	late   []func(error)
}

// fakeAlarm stands in for Home Assistant: the panel the sheet reads (changed by the test), what it asks
// for, a clock the test moves, and whether the link is encrypted.
func fakeAlarm(t *testing.T, panel *dashboard.AlarmNow, encrypted bool) (*alarmCalls, *time.Time) {
	t.Helper()
	calls, clock := &alarmCalls{}, time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	pn, ps, pl, ph, pe, pk := alarmNow, alarmSecret, alarmLink, alarmHTTPS, alarmEncrypted, alarmClock
	alarmNow = func(entity string) (dashboard.AlarmNow, bool) { return *panel, entity == panel.Entity }
	alarmSecret = func(entity, service, code string, reply func(error)) {
		calls.list, calls.via = append(calls.list, [3]string{entity, service, code}), append(calls.via, "secret")
		if calls.silent {
			calls.late = append(calls.late, reply)
		} else {
			reply(calls.reply)
		}
	}
	alarmLink = func(entity, service, code string) {
		calls.list, calls.via = append(calls.list, [3]string{entity, service, code}), append(calls.via, "link")
	}
	alarmHTTPS = func() bool { return false }
	alarmEncrypted = func() bool { return encrypted }
	alarmClock = func() time.Time { return clock }
	alarmGuard.mu.Lock()
	alarmGuard.fails, alarmGuard.next, alarmGuard.until, alarmGuard.pend = 0, 0, time.Time{}, nil
	alarmGuard.mu.Unlock()
	t.Cleanup(func() {
		alarmNow, alarmSecret, alarmLink, alarmHTTPS, alarmEncrypted, alarmClock = pn, ps, pl, ph, pe, pk
		alarmGuard.mu.Lock()
		alarmGuard.fails, alarmGuard.next, alarmGuard.until, alarmGuard.pend = 0, 0, time.Time{}, nil
		alarmGuard.mu.Unlock()
	})
	return calls, &clock
}

// alarmRig is a display with the drawn dashboard drawn, for taps.
func alarmRig(t *testing.T) (*Display, *renderer) {
	t.Helper()
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	r.draw(scene{now: time.Now(), phase: "idle", showDash: true, dashMode: config.DashboardDrawn, drawn: alarmPanels()})
	return &Display{r: r, on: true, poke: make(chan struct{}, 1)}, r
}

// tapAlarm draws the sheet as it is and taps the part of kind and index.
func tapAlarm(t *testing.T, d *Display, r *renderer, kind, index int) {
	t.Helper()
	r.draw(scene{now: time.Now(), phase: "idle", showDash: true, dashMode: config.DashboardDrawn, drawn: alarmPanels(),
		dashAlarm: d.alarmViewNow()})
	r.zmu.Lock()
	zones := append([]mediaZone(nil), r.alarmZones...)
	r.zmu.Unlock()
	for _, z := range zones {
		if z.kind == kind && z.index == index {
			d.drawnTap((z.r.Min.X+z.r.Max.X)/2, (z.r.Min.Y+z.r.Max.Y)/2)
			return
		}
	}
	t.Fatalf("no part %d/%d", kind, index)
}

func typeCode(t *testing.T, d *Display, r *renderer, code string) {
	t.Helper()
	for _, c := range code {
		tapAlarm(t, d, r, alarmPartKey, strings.Index("123456789c0e", string(c)))
	}
}

// codeOf is what is typed in a sheet, read as the idle timer may be clearing it.
func codeOf(s *alarmSheet) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.code
}

func words(bs []alarmButton) []string {
	var out []string
	for _, b := range bs {
		out = append(out, b.word)
	}
	return out
}

// The buttons follow the panel's supported features and its state, and Trigger is never one.
func TestAlarmButtonsFollowFeaturesAndState(t *testing.T) {
	for _, c := range []struct {
		name  string
		panel dashboard.AlarmNow
		want  string
	}{
		{"disarmed, all", house("disarmed", "", true), "arm_home arm_away arm_night arm_vacation arm_custom_bypass"},
		{"disarmed, home and away", func() dashboard.AlarmNow {
			a := house("disarmed", "", true)
			a.Features = dashboard.AlarmArmHome | dashboard.AlarmArmAway | dashboard.AlarmTrigger
			return a
		}(), "arm_home arm_away"},
		{"armed home", house("armed_home", "", true), "disarm"},
		{"armed away", house("armed_away", "", true), "disarm"},
		{"arming", house("arming", "", true), "disarm"},
		{"pending", house("pending", "", true), "disarm"},
		{"triggered", house("triggered", "", true), "disarm"},
		{"disarming", house("disarming", "", true), ""},
		{"unavailable", house("unavailable", "", true), ""},
		{"text code: nothing that needs it", house("disarmed", "text", true), ""},
		{"text code, arming needs none", house("disarmed", "text", false), "arm_home arm_away arm_night arm_vacation arm_custom_bypass"},
		{"text code, armed", house("armed_away", "text", true), ""},
	} {
		if got := strings.Join(words(alarmButtonsOf(c.panel)), " "); got != c.want {
			t.Errorf("%s: buttons %q, want %q", c.name, got, c.want)
		}
	}
}

// A code is needed to disarm when the panel has a format, and to arm only when code_arm_required is
// true; the keypad is offered only when the link is encrypted, otherwise the sheet says why.
func TestAlarmCodeRulesAndTheEncryptionGate(t *testing.T) {
	for _, c := range []struct {
		name                       string
		panel                      dashboard.AlarmNow
		encrypted                  bool
		keypad, noKey, armCoded, n bool
	}{
		{"no code", house("disarmed", "", true), true, false, false, false, true},
		{"number, arm requires", house("disarmed", "number", true), true, true, false, true, true},
		{"number, arm does not", house("disarmed", "number", false), true, false, false, false, true},
		{"number, armed", house("armed_home", "number", false), true, true, false, true, true},
		{"number, no key", house("disarmed", "number", true), false, false, true, false, false},
		{"number, armed, no key", house("armed_home", "number", true), false, false, true, false, false},
		{"number, arm does not, no key", house("disarmed", "number", false), false, false, false, false, true},
	} {
		calls, _ := fakeAlarm(t, &c.panel, c.encrypted)
		s := &alarmSheet{entity: c.panel.Entity}
		v := s.view(c.panel, alarmClock())
		if v.keypad != c.keypad || v.noKey != c.noKey {
			t.Errorf("%s: keypad %v, no key %v; want %v, %v", c.name, v.keypad, v.noKey, c.keypad, c.noKey)
		}
		if got := len(v.buttons) > 0; got != c.n {
			t.Errorf("%s: buttons %v, want some %v", c.name, words(v.buttons), c.n)
		}
		if len(calls.list) != 0 {
			t.Errorf("%s: a view called %v", c.name, calls.list)
		}
	}
	// The words for the missing key are there in every language.
	for lang, w := range alarmWords {
		if w["no_key"] == "" {
			t.Errorf("language %q has no words for the missing key", lang)
		}
		for k := range alarmWords[""] {
			if w[k] == "" {
				t.Errorf("language %q lacks %q", lang, k)
			}
		}
	}
}

// A button that needs no code is sent at once; one that does is chosen, and Enter sends it with the
// code, which is then gone from the sheet. With no code on the panel, nothing is sent with one.
func TestAlarmSendsTheServiceAndTheCode(t *testing.T) {
	panel := house("disarmed", "number", true)
	calls, _ := fakeAlarm(t, &panel, true)
	d, r := alarmRig(t)
	if !d.openAlarm(panel.Entity) {
		t.Fatal("the sheet did not open")
	}
	// Arm away needs the code: choose, type, Enter.
	tapAlarm(t, d, r, alarmPartAction, 1)
	if len(calls.list) != 0 {
		t.Fatalf("choosing a button called %v", calls.list)
	}
	typeCode(t, d, r, "1234")
	if v := d.alarmViewNow(); v.digits != 4 || v.chosen != "alarm_control_panel.alarm_arm_away" {
		t.Errorf("view %+v", v)
	}
	typeCode(t, d, r, "e")
	want := [3]string{panel.Entity, "alarm_control_panel.alarm_arm_away", "1234"}
	if len(calls.list) != 1 || calls.list[0] != want {
		t.Fatalf("calls %v, want %v", calls.list, want)
	}
	if codeOf(d.dashAlarm) != "" || d.alarmViewNow().digits != 0 {
		t.Error("the code stayed in the sheet after it was sent")
	}
	// Clear empties it; Enter with nothing typed sends nothing.
	typeCode(t, d, r, "99c")
	if d.alarmViewNow().digits != 0 {
		t.Error("Clear left digits")
	}
	typeCode(t, d, r, "e")
	if len(calls.list) != 1 {
		t.Errorf("Enter on nothing called %v", calls.list)
	}

	// A panel that needs no code to arm sends the tap at once, with no code field.
	panel2 := house("disarmed", "number", false)
	panel = panel2
	d.alarmClose(d.dashAlarm)
	d.openAlarm(panel.Entity)
	tapAlarm(t, d, r, alarmPartAction, 0)
	if got := calls.list[len(calls.list)-1]; got != [3]string{panel.Entity, "alarm_control_panel.alarm_arm_home", ""} {
		t.Errorf("call %v", got)
	}
	// Armed with a code: Disarm is the one thing to send, so Enter sends it.
	panel = house("armed_away", "number", true)
	d.alarmClose(d.dashAlarm)
	d.openAlarm(panel.Entity)
	typeCode(t, d, r, "42")
	typeCode(t, d, r, "e")
	if got := calls.list[len(calls.list)-1]; got != [3]string{panel.Entity, "alarm_control_panel.alarm_disarm", "42"} {
		t.Errorf("call %v", got)
	}
	// Trigger is never sent.
	for _, c := range calls.list {
		if strings.Contains(c[1], "trigger") {
			t.Errorf("sent %v", c)
		}
	}
}

// A tap on the tile opens the sheet; a card that sets a tap of its own keeps it.
func TestATapOnAnAlarmTileOpensItsSheet(t *testing.T) {
	panel := house("disarmed", "", true)
	fakeAlarm(t, &panel, true)
	d, r := alarmRig(t)
	tiles, _ := r.dash()
	for _, tl := range tiles {
		pt := image.Pt((tl.r.Min.X+tl.r.Max.X)/2, (tl.r.Min.Y+tl.r.Max.Y)/2)
		d.drawnTap(pt.X, pt.Y)
		open := d.dashAlarm != nil
		if tl.entity == "alarm_control_panel.house" && !open {
			t.Error("a tap on the panel's tile did not open its sheet")
		}
		if tl.entity == "alarm_control_panel.shed" && open {
			t.Error("a card with a tap of its own opened the sheet")
		}
		d.alarmDrop()
	}
}

// Nothing a tap or a call logs carries the code, and nothing is saved.
func TestTheAlarmCodeIsNeverLoggedOrSaved(t *testing.T) {
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	state := filepath.Join(t.TempDir(), "state.json")
	useConfig(t, state)

	panel := house("armed_home", "number", true)
	calls, _ := fakeAlarm(t, &panel, true)
	d, r := alarmRig(t)
	d.openAlarm(panel.Entity)
	typeCode(t, d, r, "7391")
	typeCode(t, d, r, "e")
	if len(calls.list) != 1 || calls.list[0][2] != "7391" {
		t.Fatalf("calls %v", calls.list)
	}
	typeCode(t, d, r, "5528") // typed and left
	d.alarmDrop()
	if !strings.Contains(logs.String(), "alarm_disarm") || !strings.Contains(logs.String(), panel.Entity) {
		t.Errorf("the call was not logged by entity and service: %q", logs.String())
	}
	for _, code := range []string{"7391", "5528"} {
		if strings.Contains(logs.String(), code) {
			t.Errorf("the log has the code %s: %s", code, logs.String())
		}
	}
	if err := config.Set().Dashboard().Idle(false); err != nil { // makes sure the state file is written
		t.Fatal(err)
	}
	if b, err := os.ReadFile(state); err == nil {
		for _, code := range []string{"7391", "5528"} {
			if bytes.Contains(b, []byte(code)) {
				t.Errorf("the state file has the code %s", code)
			}
		}
	}
}

// The code goes when the sheet closes, when it sits 30 s, and when the screen sleeps.
func TestTheAlarmCodeIsClearedWhenTheSheetGoes(t *testing.T) {
	panel := house("armed_home", "number", true)
	fakeAlarm(t, &panel, true)
	prev := alarmIdle
	alarmIdle = 10 * time.Second
	t.Cleanup(func() { alarmIdle = prev })
	d, r := alarmRig(t)

	typed := func() *alarmSheet {
		t.Helper()
		d.openAlarm(panel.Entity)
		s := d.dashAlarm
		typeCode(t, d, r, "246")
		if codeOf(s) != "246" {
			t.Fatalf("code %q", codeOf(s))
		}
		return s
	}
	gone := func(what string, s *alarmSheet) {
		t.Helper()
		if codeOf(s) != "" || d.dashAlarm != nil {
			t.Errorf("%s: code %q, sheet %v", what, codeOf(s), d.dashAlarm)
		}
	}
	s := typed()
	d.alarmClose(s)
	gone("close", s)

	s = typed()
	tapAlarm(t, d, r, alarmPartDone, 0)
	gone("Done", s)

	s = typed()
	d.mu.Lock()
	d.on = false
	d.mu.Unlock()
	if d.alarmViewNow() != nil {
		t.Error("a sheet drew with the screen off")
	}
	gone("sleep", s)
	d.mu.Lock()
	d.on = true
	d.mu.Unlock()

	s = typed()
	d.alarmDrop()
	gone("drop", s)

	alarmIdle = 200 * time.Millisecond
	s = typed()
	time.Sleep(time.Second) // idle
	d.mu.Lock()
	up := d.dashAlarm
	d.mu.Unlock()
	if up != nil || codeOf(s) != "" {
		t.Errorf("idle: sheet %v, code %q", up, codeOf(s))
	}

	// A touch restarts the half minute.
	alarmIdle = 1500 * time.Millisecond
	s = typed()
	for range 4 {
		time.Sleep(500 * time.Millisecond)
		typeCode(t, d, r, "c")
	}
	d.mu.Lock()
	up = d.dashAlarm
	d.mu.Unlock()
	if up == nil || up != s {
		t.Error("touches did not keep the sheet up")
	}
	d.alarmDrop()
}

// A code the panel does not act on within 5 s reads "Not accepted" and clears; three of those lock the
// keypad for 30 s, then 60 s, 2 min, doubling to 5 min; a code it does act on resets it.
func TestTheAlarmKeypadBacksOff(t *testing.T) {
	panel := house("armed_home", "number", true)
	_, clock := fakeAlarm(t, &panel, true)
	d, r := alarmRig(t)
	d.openAlarm(panel.Entity)

	try := func() {
		t.Helper()
		typeCode(t, d, r, "1111")
		typeCode(t, d, r, "e")
		if v := d.alarmViewNow(); v.msg != "" {
			t.Fatalf("judged at once: %q", v.msg)
		}
		*clock = clock.Add(alarmSettle + time.Second)
	}
	lock := func(want time.Duration) {
		t.Helper()
		for range alarmTries {
			if l := alarmLocked(*clock); l != 0 {
				t.Fatalf("locked for %v before the third", l)
			}
			try()
			if v := d.alarmViewNow(); v.msg != "not_accepted" || v.digits != 0 {
				t.Fatalf("view after a code not accepted: %+v", v)
			}
		}
		if l := alarmLocked(*clock); l != want {
			t.Fatalf("locked for %v, want %v", l, want)
		}
		// While locked the keys do nothing.
		typeCode(t, d, r, "9")
		if codeOf(d.dashAlarm) != "" {
			t.Error("a key worked while locked")
		}
		*clock = clock.Add(want)
		if l := alarmLocked(*clock); l != 0 {
			t.Fatalf("still locked %v after it ran out", l)
		}
	}
	for _, want := range []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, 4 * time.Minute, 5 * time.Minute, 5 * time.Minute} {
		lock(want)
	}

	// A code that is acted on forgets the lot.
	try0 := func() {
		typeCode(t, d, r, "1111")
		typeCode(t, d, r, "e")
	}
	try()
	try()
	try0()
	panel.State = "disarmed"
	if v := d.alarmViewNow(); v.msg != "" {
		t.Errorf("an accepted code read %q", v.msg)
	}
	alarmGuard.mu.Lock()
	f, n := alarmGuard.fails, alarmGuard.next
	alarmGuard.mu.Unlock()
	if f != 0 || n != 0 {
		t.Errorf("guard after an accepted code: fails %d next %v", f, n)
	}
}

// The sheet draws in every state it has: parts on the sheet and on the panel. With SHOW_PREVIEW set, the
// screens are written there.
func TestTheAlarmSheetPreviews(t *testing.T) {
	dir := os.Getenv("SHOW_PREVIEW")
	at := time.Date(2026, 12, 13, 9, 30, 0, 0, time.Local)
	calls, _ := fakeAlarm(t, &dashboard.AlarmNow{}, true)
	_ = calls
	armed := house("armed_away", "number", true)
	for _, c := range []struct {
		name   string
		view   alarmView
		wide   int
		high   int
		keypad bool
	}{
		{"disarmed", alarmView{now: house("disarmed", "", true), buttons: alarmButtonsOf(house("disarmed", "", true))}, showWide, showHigh, false},
		{"armed", alarmView{now: armed, buttons: alarmButtonsOf(armed), keypad: true, chosen: "alarm_control_panel.alarm_disarm"}, showWide, showHigh, true},
		{"triggered", alarmView{now: house("triggered", "number", true), buttons: alarmButtonsOf(house("triggered", "number", true)), keypad: true,
			chosen: "alarm_control_panel.alarm_disarm"}, showWide, showHigh, true},
		{"keypad", alarmView{now: armed, buttons: alarmButtonsOf(armed), keypad: true, digits: 3, chosen: "alarm_control_panel.alarm_disarm"}, showWide, showHigh, true},
		{"locked", alarmView{now: armed, buttons: alarmButtonsOf(armed), keypad: true, msg: "not_accepted", locked: 30 * time.Second,
			chosen: "alarm_control_panel.alarm_disarm"}, showWide, showHigh, true},
		{"alert-pending", alarmView{now: house("pending", "number", true), buttons: alarmButtonsOf(house("pending", "number", true)), keypad: true, alert: true,
			digits: 2, left: 24 * time.Second, chosen: "alarm_control_panel.alarm_disarm"}, showWide, showHigh, true},
		{"alert-triggered", alarmView{now: house("triggered", "number", true), buttons: alarmButtonsOf(house("triggered", "number", true)), keypad: true, alert: true,
			chosen: "alarm_control_panel.alarm_disarm"}, showWide, showHigh, true},
		{"alert-nocode", alarmView{now: house("pending", "", true), buttons: alarmButtonsOf(house("pending", "", true)), alert: true, left: 12 * time.Second}, showWide, showHigh, false},
		{"open", alarmView{now: house("disarmed", "", true), buttons: alarmButtonsOf(house("disarmed", "", true)), msg: "open", names: "Kitchen window, Back door"}, showWide, showHigh, false},
		{"no-key", alarmView{now: house("armed_home", "number", true), noKey: true}, showWide, showHigh, false},
		{"keypad", alarmView{now: armed, buttons: alarmButtonsOf(armed), keypad: true, digits: 2}, 1280, 800, true},
		{"keypad", alarmView{now: armed, buttons: alarmButtonsOf(armed), keypad: true, digits: 2}, skylightWide, skylightHigh, true},
	} {
		img := image.NewRGBA(image.Rect(0, 0, c.wide, c.high))
		r := newRenderer(img)
		v := c.view
		r.draw(scene{now: at, phase: "idle", showDash: true, dashMode: config.DashboardDrawn, drawn: alarmPanelsIn(c.view.now.State), dashAlarm: &v})
		r.zmu.Lock()
		zones, card := r.alarmZones, r.alarmCard
		r.zmu.Unlock()
		keys := 0
		for _, z := range zones {
			if !z.r.In(card) {
				t.Errorf("%s: part %d at %v outside the sheet %v", c.name, z.kind, z.r, card)
			}
			if z.kind == alarmPartKey {
				keys++
			}
		}
		if !card.In(img.Bounds()) {
			t.Errorf("%s: the sheet %v is bigger than the panel", c.name, card)
		}
		if (keys == len(alarmKeys)) != c.keypad {
			t.Errorf("%s: %d keys, keypad %v", c.name, keys, c.keypad)
		}
		if dir != "" {
			name := "alarm-sheet-" + c.name
			if c.wide != showWide {
				name += "-" + map[int]string{1280: "1280", skylightWide: "skylight"}[c.wide]
			}
			f, err := os.Create(filepath.Join(dir, name+".png"))
			if err != nil {
				t.Fatal(err)
			}
			png.Encode(f, img)
			f.Close()
		}
	}
}

// The dots are one for each digit typed, with no rings for the rest, unless a Tessera tile says how
// long the code is (send_after, 4 to 8).
func TestTheKeypadNeverGuessesTheCodeLength(t *testing.T) {
	panel := house("armed_home", "number", true)
	fakeAlarm(t, &panel, true)
	s := &alarmSheet{entity: panel.Entity}
	if v := s.view(panel, alarmClock()); v.slots != 0 || v.sends {
		t.Errorf("slots %d sends %v with no option", v.slots, v.sends)
	}
	panel.SendAfter = 6
	if v := s.view(panel, alarmClock()); v.slots != 6 || !v.sends {
		t.Errorf("slots %d sends %v with send_after 6", v.slots, v.sends)
	}
}

// A code that sends itself goes on its last digit, with no Enter key, only once an action is chosen.
func TestACodeThatSendsItself(t *testing.T) {
	panel := house("armed_home", "number", true)
	panel.SendAfter = 4
	calls, _ := fakeAlarm(t, &panel, true)
	d, r := alarmRig(t)
	d.openAlarm(panel.Entity)
	typeCode(t, d, r, "123")
	if len(calls.list) != 0 {
		t.Fatalf("sent early: %v", calls.list)
	}
	typeCode(t, d, r, "4")
	if want := [3]string{panel.Entity, "alarm_control_panel.alarm_disarm", "1234"}; len(calls.list) != 1 || calls.list[0] != want {
		t.Fatalf("calls %v", calls.list)
	}
	// No Enter key, and no fifth digit.
	r.zmu.Lock()
	for _, z := range r.alarmZones {
		if z.kind == alarmPartKey && alarmKeys[z.index] == "enter" {
			t.Error("an Enter key with send_after")
		}
	}
	r.zmu.Unlock()
	// Disarmed: the code typed first goes when the arm button is chosen.
	panel = house("disarmed", "number", true)
	panel.SendAfter = 4
	d.alarmDrop()
	d.openAlarm(panel.Entity)
	typeCode(t, d, r, "9876")
	if len(calls.list) != 1 {
		t.Fatalf("no action chosen yet, but %v", calls.list)
	}
	tapAlarm(t, d, r, alarmPartAction, 0)
	if want := [3]string{panel.Entity, "alarm_control_panel.alarm_arm_home", "9876"}; len(calls.list) != 2 || calls.list[1] != want {
		t.Errorf("calls %v", calls.list)
	}
}

// A code saved on Home Assistant's side needs no keypad: the action goes out with no code.
func TestASavedCodeNeedsNoKeypad(t *testing.T) {
	panel := house("armed_home", "number", true)
	panel = dashboard.AlarmOf(panel.Entity, "armed_home", map[string]any{"code_format": "number", "supported_features": 63.0, "techo5_code_saved": true})
	calls, _ := fakeAlarm(t, &panel, true)
	d, r := alarmRig(t)
	d.openAlarm(panel.Entity)
	if v := d.alarmViewNow(); v.keypad || v.noKey {
		t.Errorf("view %+v", v)
	}
	tapAlarm(t, d, r, alarmPartAction, 0)
	if len(calls.list) != 1 || calls.list[0] != [3]string{panel.Entity, "alarm_control_panel.alarm_disarm", ""} {
		t.Errorf("calls %v", calls.list)
	}
}

// A refusal passed on while a code is in flight: a wrong code at once, counted toward the back-off; an
// open zone shown for 6 s and not counted; one already handled, or from before the sheet opened, ignored.
func TestAnAlarmRefusalAnswersTheAttempt(t *testing.T) {
	panel := house("armed_home", "number", true)
	panel.Refusal = dashboard.AlarmRefusal{ID: 1, Kind: "code", Some: true} // old
	_, clock := fakeAlarm(t, &panel, true)
	d, r := alarmRig(t)
	d.openAlarm(panel.Entity)
	send := func() {
		typeCode(t, d, r, "1111")
		typeCode(t, d, r, "e")
	}
	send()
	if v := d.alarmViewNow(); v.msg != "" {
		t.Fatalf("an old refusal answered: %q", v.msg)
	}
	panel.Refusal = dashboard.AlarmRefusal{ID: 2, Kind: "code", Some: true}
	v := d.alarmViewNow()
	if v.msg != "wrong_code" || v.digits != 0 {
		t.Fatalf("view %+v", v)
	}
	alarmGuard.mu.Lock()
	f := alarmGuard.fails
	alarmGuard.mu.Unlock()
	if f != 1 {
		t.Errorf("fails %d after a wrong code", f)
	}
	d.alarmViewNow() // handled once
	alarmGuard.mu.Lock()
	f = alarmGuard.fails
	alarmGuard.mu.Unlock()
	if f != 1 {
		t.Errorf("the same refusal counted twice: %d", f)
	}
	// Open: shown, not counted, gone after 6 s.
	send()
	panel.Refusal = dashboard.AlarmRefusal{ID: 3, Kind: "open", Names: "Kitchen window", Some: true}
	if v := d.alarmViewNow(); v.msg != "open" || v.names != "Kitchen window" {
		t.Fatalf("view %+v", v)
	}
	alarmGuard.mu.Lock()
	f = alarmGuard.fails
	alarmGuard.mu.Unlock()
	if f != 1 {
		t.Errorf("an open zone counted as a wrong code: %d", f)
	}
	*clock = clock.Add(5 * time.Second)
	if v := d.alarmViewNow(); v.msg != "open" {
		t.Errorf("gone early: %q", v.msg)
	}
	*clock = clock.Add(2 * time.Second)
	if v := d.alarmViewNow(); v.msg != "" {
		t.Errorf("still there after 6 s: %q", v.msg)
	}
	// No attempt in flight: a refusal is not this sheet's.
	panel.Refusal = dashboard.AlarmRefusal{ID: 4, Kind: "code", Some: true}
	if v := d.alarmViewNow(); v.msg != "" {
		t.Errorf("a refusal with nothing sent: %q", v.msg)
	}
	for _, w := range []string{"wrong_code", "open"} {
		for lang, m := range alarmWords {
			if m[w] == "" {
				t.Errorf("%q lacks %q", lang, w)
			}
		}
	}
}

// Locked out, the keys, Enter and a button that needs the code do nothing; one that needs none still
// works.
func TestALockedKeypadDisablesTheButtonsThatNeedTheCode(t *testing.T) {
	panel := house("armed_home", "number", true)
	calls, clock := fakeAlarm(t, &panel, true)
	d, r := alarmRig(t)
	d.openAlarm(panel.Entity)
	for range alarmTries {
		alarmRejected(*clock)
	}
	typeCode(t, d, r, "1")
	tapAlarm(t, d, r, alarmPartAction, 0)
	typeCode(t, d, r, "e")
	if codeOf(d.dashAlarm) != "" || d.dashAlarm.action != "" || len(calls.list) != 0 {
		t.Errorf("locked: code %q action %q calls %v", codeOf(d.dashAlarm), d.dashAlarm.action, calls.list)
	}
}

// Alarmo says code_format only while armed: each tap reads the panel as it is then, so a disarmed panel
// with none needs no code, and the same panel armed does.
func TestTheCodeIsDecidedFromTheAttributesAtTheTap(t *testing.T) {
	panel := house("disarmed", "", true)
	calls, _ := fakeAlarm(t, &panel, true)
	d, r := alarmRig(t)
	d.openAlarm(panel.Entity)
	tapAlarm(t, d, r, alarmPartAction, 0)
	if len(calls.list) != 1 || calls.list[0][2] != "" {
		t.Fatalf("calls %v", calls.list)
	}
	panel = house("armed_home", "number", false)
	if v := d.alarmViewNow(); !v.keypad || !v.buttons[0].coded {
		t.Errorf("armed: %+v", v)
	}
}

// A call that carries a code leaves only over an encrypted link: the device's encrypted action when it
// has a key, the dashboard's own link when that is https; otherwise there is no keypad and nothing goes.
// A call without a code may use the dashboard's link.
func TestACodeLeavesOnlyOverAnEncryptedLink(t *testing.T) {
	panel := house("armed_home", "number", true)
	calls, _ := fakeAlarm(t, &panel, true)
	alarmCall(panel.Entity, "alarm_control_panel.alarm_disarm", "1234", alarmCodeRoute("1234"), func(error) {})
	alarmCall(panel.Entity, "alarm_control_panel.alarm_arm_home", "", alarmCodeRoute(""), func(error) {})
	if len(calls.via) != 2 || calls.via[0] != "secret" || calls.via[1] != "link" {
		t.Errorf("encrypted: %v", calls.via)
	}
	alarmHTTPS = func() bool { return true } // https wins over the device's own action: it needs no option
	alarmCall(panel.Entity, "alarm_control_panel.alarm_disarm", "1234", alarmCodeRoute("1234"), func(error) {})
	if len(calls.via) != 3 || calls.via[2] != "link" {
		t.Errorf("https and a key: %v", calls.via)
	}
	alarmEncrypted = func() bool { return false }
	alarmCall(panel.Entity, "alarm_control_panel.alarm_disarm", "1234", alarmCodeRoute("1234"), func(error) {})
	if len(calls.via) != 4 || calls.via[3] != "link" {
		t.Errorf("https: %v", calls.via)
	}
	if v := (&alarmSheet{entity: panel.Entity}).view(panel, alarmClock()); !v.keypad || v.noKey {
		t.Errorf("https: view %+v", v)
	}
	alarmHTTPS = func() bool { return false }
	alarmCall(panel.Entity, "alarm_control_panel.alarm_disarm", "1234", alarmCodeRoute("1234"), func(error) {}) // a code that got here anyway goes nowhere
	if len(calls.via) != 4 {
		t.Errorf("plain: a code was sent: %v", calls.via)
	}
	alarmCall(panel.Entity, "alarm_control_panel.alarm_arm_home", "", alarmCodeRoute(""), func(error) {})
	if len(calls.via) != 5 {
		t.Errorf("plain: a call with no code was held back: %v", calls.via)
	}
	if v := (&alarmSheet{entity: panel.Entity}).view(panel, alarmClock()); v.keypad || !v.noKey {
		t.Errorf("plain: view %+v", v)
	}
}

func fails() int {
	alarmGuard.mu.Lock()
	defer alarmGuard.mu.Unlock()
	return alarmGuard.fails
}

// While a code is being answered the keys, Enter and a coded button do nothing, so quick sends cannot
// keep the 5 s from running out: three codes not acted on lock the keypad however fast they come.
func TestQuickSendsStillLockTheKeypadOut(t *testing.T) {
	panel := house("armed_home", "number", true)
	calls, clock := fakeAlarm(t, &panel, true)
	d, r := alarmRig(t)
	d.openAlarm(panel.Entity)
	for i := range alarmTries {
		typeCode(t, d, r, "1111")
		typeCode(t, d, r, "e")
		*clock = clock.Add(time.Second)
		typeCode(t, d, r, "2222") // in flight: nothing is taken
		typeCode(t, d, r, "e")
		tapAlarm(t, d, r, alarmPartAction, 0)
		if len(calls.list) != i+1 || codeOf(d.dashAlarm) != "" {
			t.Fatalf("round %d: calls %v, code %q", i, calls.list, codeOf(d.dashAlarm))
		}
		*clock = clock.Add(alarmSettle)
		d.alarmViewNow()
	}
	if alarmLocked(*clock) != alarmFirst {
		t.Errorf("locked for %v", alarmLocked(*clock))
	}
}

// Closing the sheet does not hide a code from the back-off: it is judged by the panel's state later, and
// a refusal that comes after the sheet is opened again still answers it.
func TestClosingTheSheetDoesNotHideACode(t *testing.T) {
	panel := house("armed_home", "number", true)
	_, clock := fakeAlarm(t, &panel, true)
	d, r := alarmRig(t)
	d.openAlarm(panel.Entity)
	typeCode(t, d, r, "1111")
	typeCode(t, d, r, "e")
	d.alarmClose(d.dashAlarm)
	d.alarmSettled() // too soon: nothing yet
	if fails() != 0 || !alarmPending() {
		t.Fatalf("fails %d pending %v", fails(), alarmPending())
	}
	*clock = clock.Add(alarmSettle + time.Second)
	d.alarmSettled()
	if fails() != 1 || alarmPending() {
		t.Errorf("after the window: fails %d pending %v", fails(), alarmPending())
	}
	// A refusal for a call whose sheet was closed and opened again.
	panel.Refusal = dashboard.AlarmRefusal{ID: 5, Kind: "code", Some: true}
	panel.Refusal = dashboard.AlarmRefusal{}
	d.openAlarm(panel.Entity)
	typeCode(t, d, r, "1111")
	typeCode(t, d, r, "e")
	d.alarmDrop()
	d.openAlarm(panel.Entity)
	panel.Refusal = dashboard.AlarmRefusal{ID: 6, Kind: "code", Some: true}
	if v := d.alarmViewNow(); v.msg != "wrong_code" || fails() != 2 {
		t.Errorf("view %+v fails %d", v, fails())
	}
}

// A code is accepted only when the panel reaches the state the service is for: arming or the matching
// armed state for an arm, disarmed for a disarm; any other change is not.
func TestOnlyTheTargetStateIsAcceptance(t *testing.T) {
	for _, c := range []struct {
		service, to string
		accepted    bool
	}{
		{"alarm_disarm", "disarmed", true},
		{"alarm_disarm", "triggered", false},
		{"alarm_disarm", "pending", false},
		{"alarm_arm_away", "arming", true},
		{"alarm_arm_away", "armed_away", true},
		{"alarm_arm_away", "armed_home", false},
		{"alarm_arm_home", "triggered", false},
	} {
		panel := house("armed_home", "number", true)
		if c.service != "alarm_disarm" {
			panel = house("disarmed", "number", true)
		}
		_, clock := fakeAlarm(t, &panel, true)
		alarmRejected(*clock) // one already, to see whether acceptance forgets it
		alarmBegin(panel.Entity, "alarm_control_panel."+c.service, panel.State, true, false, dashboard.AlarmRefusal{}, *clock)
		panel.State = c.to
		alarmJudgeAttempt(panel, clock.Add(time.Second))
		if c.accepted && (fails() != 0 || alarmPending()) {
			t.Errorf("%s to %s: not accepted (fails %d)", c.service, c.to, fails())
		}
		if !c.accepted && (fails() != 1 || !alarmPending()) {
			t.Errorf("%s to %s: taken as accepted (fails %d)", c.service, c.to, fails())
		}
		if !c.accepted {
			alarmJudgeAttempt(panel, clock.Add(alarmSettle+time.Second))
			if fails() != 2 {
				t.Errorf("%s to %s: not counted after the window (%d)", c.service, c.to, fails())
			}
		}
	}
}

// What was chosen does not outlive the panel's state: armed elsewhere after Arm away was chosen, Enter
// sends nothing. A tap lands on the button of the frame it was drawn in, found among the buttons as
// they are now.
func TestAChosenActionDoesNotSurviveAStateFlip(t *testing.T) {
	panel := house("disarmed", "number", true)
	calls, _ := fakeAlarm(t, &panel, true)
	d, r := alarmRig(t)
	d.openAlarm(panel.Entity)
	tapAlarm(t, d, r, alarmPartAction, 1) // Arm away, chosen
	typeCode(t, d, r, "12")
	panel = house("armed_home", "number", true) // armed elsewhere; Disarm is the only button
	if v := d.alarmViewNow(); v.chosen != "alarm_control_panel.alarm_disarm" {
		t.Errorf("chosen %q", v.chosen)
	}
	panel = house("armed_home", "number", true)
	panel.Features = dashboard.AlarmArmHome
	d.alarmDrop()
	d.openAlarm(panel.Entity)
	// A frame drawn with the old buttons, the panel then changed: the tap on the old Arm away is not
	// Disarm.
	panel = house("disarmed", "number", true)
	d.alarmDrop()
	d.openAlarm(panel.Entity)
	r.draw(scene{now: time.Now(), phase: "idle", showDash: true, dashMode: config.DashboardDrawn, drawn: alarmPanels(), dashAlarm: d.alarmViewNow()})
	r.zmu.Lock()
	zones := append([]mediaZone(nil), r.alarmZones...)
	r.zmu.Unlock()
	panel = house("armed_home", "number", true)
	for _, z := range zones {
		if z.kind == alarmPartAction && z.index == 1 {
			d.drawnTap((z.r.Min.X+z.r.Max.X)/2, (z.r.Min.Y+z.r.Max.Y)/2)
		}
	}
	if d.dashAlarm != nil && d.dashAlarm.action != "" {
		t.Errorf("a tap on a button that is gone chose %q", d.dashAlarm.action)
	}
	if len(calls.list) != 0 {
		t.Errorf("calls %v", calls.list)
	}
}

// A sheet whose panel has gone closes, with what was typed.
func TestASheetWhosePanelWentCloses(t *testing.T) {
	panel := house("armed_home", "number", true)
	fakeAlarm(t, &panel, true)
	d, r := alarmRig(t)
	d.openAlarm(panel.Entity)
	s := d.dashAlarm
	typeCode(t, d, r, "123")
	panel.Entity = "alarm_control_panel.gone"
	if d.alarmViewNow() != nil {
		t.Error("a view of a panel that is gone")
	}
	if d.dashAlarm != nil || codeOf(s) != "" {
		t.Errorf("sheet %v code %q", d.dashAlarm, codeOf(s))
	}
}

// With Home Assistant not allowing the device to perform actions the action is never answered: the sheet
// says what to turn on, and the owner who typed the right code is not counted as having typed a wrong one.
// An error answer is a code not accepted; a success with no state change is judged as before.
func TestAnActionNobodyAnswersIsCountedButSaysWhy(t *testing.T) {
	panel := house("armed_home", "number", true)
	calls, clock := fakeAlarm(t, &panel, true)
	calls.silent = true
	d, r := alarmRig(t)
	d.openAlarm(panel.Entity)
	typeCode(t, d, r, "1111")
	typeCode(t, d, r, "e")
	*clock = clock.Add(alarmSettle + time.Second)
	if v := d.alarmViewNow(); v.msg != "" || fails() != 0 || !alarmPending() {
		t.Fatalf("judged before the answer was due: %+v fails %d", v, fails())
	}
	calls.late[0](component.ErrNoAnswer)
	if v := d.alarmViewNow(); v.msg != "no_action" || fails() != 1 || alarmPending() {
		t.Errorf("view %+v fails %d pending %v", v, fails(), alarmPending())
	}

	// An error answer is not accepted, and counted.
	typeCode(t, d, r, "2222")
	typeCode(t, d, r, "e")
	calls.late[1](errors.New("Invalid alarm code"))
	if v := d.alarmViewNow(); v.msg != "not_accepted" || fails() != 2 {
		t.Errorf("view %+v fails %d", v, fails())
	}

	// A success and no state change: judged when the window is up, counted.
	calls.silent, calls.reply = false, nil
	typeCode(t, d, r, "3333")
	typeCode(t, d, r, "e")
	if fails() != 2 {
		t.Fatalf("counted before the window: %d", fails())
	}
	*clock = clock.Add(alarmSettle + time.Second)
	if v := d.alarmViewNow(); v.msg != "not_accepted" || fails() != 0 || alarmLocked(*clock) == 0 { // the third locks it
		t.Errorf("view %+v fails %d", v, fails())
	}
	*clock = clock.Add(alarmFirst + time.Second)
	// Never answered at all, not even by the grace: counted, with the same words.
	calls.silent = true
	typeCode(t, d, r, "4444")
	typeCode(t, d, r, "e")
	*clock = clock.Add(alarmReplyGrace + time.Second)
	if v := d.alarmViewNow(); v.msg != "no_action" || fails() != 1 {
		t.Errorf("view %+v fails %d", v, fails())
	}
	for lang, m := range alarmWords {
		if m["no_action"] == "" {
			t.Errorf("%q lacks no_action", lang)
		}
	}
}

// The timer that judges a call puts its verdict on the sheet that is up, rather than leaving the next
// frame to find nothing pending.
func TestTheSettleTimerSpeaksToTheSheetThatIsUp(t *testing.T) {
	panel := house("armed_home", "number", true)
	_, clock := fakeAlarm(t, &panel, true)
	d, r := alarmRig(t)
	d.openAlarm(panel.Entity)
	typeCode(t, d, r, "1111")
	typeCode(t, d, r, "e")
	*clock = clock.Add(alarmSettle + time.Second)
	d.alarmSettled()
	if v := d.alarmViewNow(); v.msg != "not_accepted" || fails() != 1 {
		t.Errorf("view %+v fails %d", v, fails())
	}
}

// Home Assistant too old to answer, or not there: nothing was sent, so it is free, and the sheet says
// why. The coded call asks for a Home Assistant that answers.
func TestAnOldHomeAssistantIsFreeAndSaysWhy(t *testing.T) {
	panel := house("armed_home", "number", true)
	calls, _ := fakeAlarm(t, &panel, true)
	calls.reply = component.ErrNoHomeAssistant
	d, r := alarmRig(t)
	d.openAlarm(panel.Entity)
	typeCode(t, d, r, "1111")
	typeCode(t, d, r, "e")
	if v := d.alarmViewNow(); v.msg != "no_ha" || fails() != 0 || alarmPending() {
		t.Errorf("view %+v fails %d", v, fails())
	}
	if alarmAnswersSince == "" {
		t.Error("the coded call has no minimum Home Assistant")
	}
	for lang, m := range alarmWords {
		if m["no_ha"] == "" {
			t.Errorf("%q lacks no_ha", lang)
		}
	}
}

// A success that comes late still gets its settle from when it came, so the state has time to follow.
func TestTheSettleRunsFromTheAnswer(t *testing.T) {
	panel := house("armed_home", "number", true)
	calls, clock := fakeAlarm(t, &panel, true)
	calls.silent = true
	d, r := alarmRig(t)
	d.openAlarm(panel.Entity)
	typeCode(t, d, r, "1111")
	typeCode(t, d, r, "e")
	*clock = clock.Add(alarmSettle + 2*time.Second)
	calls.late[0](nil) // the answer, long after the call
	if v := d.alarmViewNow(); v.msg != "" || fails() != 0 {
		t.Fatalf("judged at the answer: %+v fails %d", v, fails())
	}
	panel.State = "disarmed" // the state follows
	if v := d.alarmViewNow(); v.msg != "" || fails() != 0 || alarmPending() {
		t.Errorf("view %+v fails %d pending %v", v, fails(), alarmPending())
	}
}

// A verdict that comes at once is not wiped by the send clearing the sheet, and a code with no route
// out sends nothing and begins nothing.
func TestAFastVerdictSurvivesTheSend(t *testing.T) {
	panel := house("armed_home", "number", true)
	calls, _ := fakeAlarm(t, &panel, true)
	calls.reply = errors.New("Invalid alarm code")
	d, r := alarmRig(t)
	d.openAlarm(panel.Entity)
	typeCode(t, d, r, "1111")
	typeCode(t, d, r, "e")
	if v := d.alarmViewNow(); v.msg != "not_accepted" || v.digits != 0 {
		t.Errorf("view %+v", v)
	}
	alarmEncrypted = func() bool { return false }
	n := len(calls.list)
	s := d.dashAlarm
	d.alarmSend(s, &alarmView{now: panel}, "alarm_control_panel.alarm_disarm", "9999", alarmClock())
	if len(calls.list) != n || alarmPending() {
		t.Errorf("a code went out with no encrypted link: %v pending %v", calls.list, alarmPending())
	}
}
