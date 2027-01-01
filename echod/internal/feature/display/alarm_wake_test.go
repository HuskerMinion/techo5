//go:build !dot && !spot

package display

import (
	"encoding/json"
	"image"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
	"github.com/HuskerMinion/techo5/echod/internal/feature/notify"
	"github.com/HuskerMinion/techo5/echod/internal/feature/phone"
	"github.com/HuskerMinion/techo5/echod/internal/feature/portal"
	"github.com/HuskerMinion/techo5/echod/internal/feature/tessera"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/screen"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// alarmLayout is a Tessera layout with three alarm panels: one on a page, one the add-on sent only so
// that its card can open (no cell), and one told to stay quiet.
func alarmLayout(states map[string]string, extra map[string]string) *tessera.Layout {
	slot := 0
	attrs := `{"supported_features":63,"code_format":"number","code_arm_required":true}`
	tile := func(i int, e string, withSlot bool, o string) tessera.Tile {
		t := tessera.Tile{I: i, Entity: e, Name: "Tile", State: states[e], A: json.RawMessage(attrs), O: json.RawMessage(o)}
		if withSlot {
			t.Slot = &slot
		}
		if x := extra[e]; x != "" {
			t.X = json.RawMessage(x)
		}
		return t
	}
	return &tessera.Layout{
		Rev: "0123456789abcdef", Begin: tessera.Begin{Pages: 1, Tiles: 3},
		Pages: []tessera.Page{{P: 0, Title: "Home", Items: json.RawMessage(`[]`)}},
		Tiles: []tessera.Tile{
			tile(0, "alarm_control_panel.house", true, `{}`),
			tile(1, "alarm_control_panel.shed", false, `{}`),
			tile(2, "alarm_control_panel.gate", false, `{"alarm_wake":"off"}`),
		},
	}
}

// wakeRig is a display with the screen off, in Tessera mode, a panel's state to set and the world quiet.
func wakeRig(t *testing.T, encrypted bool) (*Display, func(states map[string]string, extra map[string]string)) {
	t.Helper()
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	if err := config.Set().Dashboard().Mode(config.DashboardTessera); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tessera.Preview(nil, 0, 0); _ = config.Set().Dashboard().Mode(config.DashboardOff) })
	panel := dashboard.AlarmNow{}
	calls, _ := fakeAlarm(t, &panel, encrypted)
	_ = calls
	alarmClock = time.Now // the delay is in real epoch seconds
	alarmNow = func(entity string) (dashboard.AlarmNow, bool) { return (tessSheets{}).AlarmNow(entity) }
	pc, ph := alarmCallUp, addonHoldingNow
	alarmCallUp = func() bool { return false }
	alarmEpisodes.mu.Lock()
	alarmEpisodes.seen = map[string]bool{}
	alarmEpisodes.mu.Unlock()
	t.Cleanup(func() { alarmCallUp = pc; _ = ph })
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	d := &Display{r: r, poke: make(chan struct{}, 1), ceiling: 80}
	set := func(states, extra map[string]string) { tessera.Preview(alarmLayout(states, extra), 4, 2) }
	set(map[string]string{"alarm_control_panel.house": "disarmed", "alarm_control_panel.shed": "disarmed", "alarm_control_panel.gate": "disarmed"}, nil)
	return d, set
}

func up(d *Display) *alarmSheet {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.dashAlarm
}

var (
	house1 = "alarm_control_panel.house"
	shed1  = "alarm_control_panel.shed"
	gate1  = "alarm_control_panel.gate"
)

// Pending or triggered wakes the screen and opens the sheet on its keypad with Disarm chosen, for a panel
// with no cell too; arming opens nothing; a panel told to stay quiet stays quiet.
func TestAnAlarmGoingOffWakesTheScreen(t *testing.T) {
	d, set := wakeRig(t, true)
	set(map[string]string{house1: "arming", shed1: "disarmed", gate1: "disarmed"}, nil)
	d.alarmWakeCheck()
	if up(d) != nil || d.on {
		t.Fatal("arming woke the screen")
	}
	set(map[string]string{house1: "pending", shed1: "disarmed", gate1: "pending"}, map[string]string{house1: `{"ae":` + itoa(int(time.Now().Unix())+24) + `,"ad":30}`})
	d.alarmWakeCheck()
	s := up(d)
	if s == nil || !s.auto || s.entity != house1 || !d.on || !d.dash {
		t.Fatalf("sheet %+v on %v dash %v", s, d.on, d.dash)
	}
	v := d.alarmViewNow()
	if v == nil || !v.alert || !v.keypad || v.chosen != "alarm_control_panel.alarm_disarm" || v.left <= 0 || v.left > 25*time.Second {
		t.Fatalf("view %+v", v)
	}
	// The gate is told to stay quiet; its tile still opens the card.
	if !d.openAlarm(gate1) {
		t.Error("a quiet panel's card does not open")
	}
	d.alarmDrop()
	// A panel with no cell is followed.
	d.alarmClose(up(d))
	set(map[string]string{house1: "disarmed", shed1: "triggered", gate1: "disarmed"}, nil)
	d.alarmWakeCheck()
	if s := up(d); s == nil || s.entity != shed1 {
		t.Errorf("a panel with no cell did not wake the screen: %+v", s)
	}
	if v := d.alarmViewNow(); v == nil || v.left != 0 || v.now.State != "triggered" {
		t.Errorf("view %+v", v)
	}
}

// Closed by hand, it does not come back for the same episode, and does for a new one; a tap on the tile
// opens it again; and when the alarm is over the sheet goes.
func TestAnAlarmSheetClosedByHandStaysClosedForTheEpisode(t *testing.T) {
	d, set := wakeRig(t, true)
	pending := map[string]string{house1: "pending", shed1: "disarmed", gate1: "disarmed"}
	set(pending, nil)
	d.alarmWakeCheck()
	d.alarmClose(up(d))
	d.alarmWakeCheck()
	if up(d) != nil {
		t.Fatal("reopened for the same episode")
	}
	set(map[string]string{house1: "triggered", shed1: "disarmed", gate1: "disarmed"}, nil)
	d.alarmWakeCheck()
	if up(d) != nil {
		t.Fatal("pending to triggered is the same episode")
	}
	if !d.openAlarm(house1) || up(d) == nil {
		t.Fatal("a tap on the tile does not open it")
	}
	d.alarmClose(up(d))
	set(map[string]string{house1: "disarmed", shed1: "disarmed", gate1: "disarmed"}, nil)
	d.alarmWakeCheck()
	set(pending, nil)
	d.alarmWakeCheck()
	if s := up(d); s == nil || !s.auto {
		t.Fatal("a new episode did not open it")
	}
	set(map[string]string{house1: "disarmed", shed1: "disarmed", gate1: "disarmed"}, nil)
	if d.alarmViewNow() != nil || up(d) != nil {
		t.Error("the sheet stayed after the alarm was over")
	}
}

// What the screen cannot answer does not wake it; a panel that needs no code gets a sheet with its big
// Disarm; one whose code is saved on Home Assistant's side too.
func TestTheWakeFollowsWhatTheScreenCanTake(t *testing.T) {
	pending := map[string]string{house1: "pending", shed1: "disarmed", gate1: "disarmed"}
	// No encrypted link: no keypad, so no wake.
	d, set := wakeRig(t, false)
	set(pending, nil)
	d.alarmWakeCheck()
	if up(d) != nil || d.on {
		t.Error("woke for a code it cannot send")
	}
	// A code saved on Home Assistant's side needs none.
	d, set = wakeRig(t, false)
	set(pending, map[string]string{house1: `{"dc":1}`})
	d.alarmWakeCheck()
	if s := up(d); s == nil {
		t.Fatal("a saved code did not open the sheet")
	}
	if v := d.alarmViewNow(); v == nil || !v.alert || v.keypad || len(v.buttons) != 1 || v.buttons[0].coded {
		t.Errorf("view %+v", v)
	}
	// A text code is not typed here.
	d, set = wakeRig(t, true)
	l := alarmLayout(pending, nil)
	l.Tiles[0].A = json.RawMessage(`{"supported_features":63,"code_format":"text"}`)
	tessera.Preview(l, 4, 2)
	_ = set
	d.alarmWakeCheck()
	if up(d) != nil {
		t.Error("woke for a text code")
	}
}

// A call comes first: the sheet waits for it. The alarm closes the Settings Lock's pad.
func TestTheAlarmWaitsForACallAndClosesThePINPad(t *testing.T) {
	d, set := wakeRig(t, true)
	call := true
	alarmCallUp = func() bool { return call }
	set(map[string]string{house1: "pending", shed1: "disarmed", gate1: "disarmed"}, nil)
	d.alarmWakeCheck()
	if up(d) != nil {
		t.Fatal("over a call")
	}
	call = false
	openPIN("", nil)
	d.alarmWakeCheck()
	if up(d) == nil || pinIsOpen() {
		t.Errorf("sheet %v, pin open %v", up(d), pinIsOpen())
	}
	_ = phone.Idle
}

// The screen sleeping clears the code but keeps the sheet while the alarm goes on, and lights the screen
// again; with no alarm going, sleep closes it as for any sheet.
func TestSleepDoesNotCloseTheAlarmSheetDuringPending(t *testing.T) {
	d, set := wakeRig(t, true)
	set(map[string]string{house1: "pending", shed1: "disarmed", gate1: "disarmed"}, nil)
	d.alarmWakeCheck()
	s := up(d)
	typeCode(t, d, d.r, "123")
	d.apply(false, 80, false) // the screen goes to sleep
	if up(d) != s || codeOf(s) != "" {
		t.Fatalf("sheet %v code %q", up(d), codeOf(s))
	}
	if d.on {
		t.Fatal("the screen did not go off")
	}
	if !d.lightForEvents(time.Now(), false, false, phone.State{}, ringState{}, false) || !d.on {
		t.Error("the screen was not lit again for the alarm")
	}
	set(map[string]string{house1: "armed_away", shed1: "disarmed", gate1: "disarmed"}, nil)
	d.apply(false, 80, false)
	if up(d) != nil {
		t.Error("sleep left a sheet for a panel that is not going off")
	}
}

// The alarm sheet comes before the page that was up, and keeps the screen awake for its keypad.
func TestTheAlarmSheetComesBeforeThePage(t *testing.T) {
	d, set := wakeRig(t, true)
	set(map[string]string{house1: "pending", shed1: "disarmed", gate1: "disarmed"}, nil)
	d.alarmWakeCheck()
	s := scene{phase: "idle", showCamera: true, showWeather: true}
	d.dashScene(&s, false)
	if !s.showDash || s.showCamera || s.showWeather || s.dashAlarm == nil || !s.dashAlarm.alert {
		t.Errorf("scene dash %v camera %v alarm %+v", s.showDash, s.showCamera, s.dashAlarm)
	}
	if !d.alarmUrgent() {
		t.Error("not urgent")
	}
}

// A code typed on a sheet that came up for an alarm does not outlive the alarm, even when no frame is
// drawing it; the digits alone go after 30 s without a touch, the sheet staying; a cover closed over the
// screen keeps it dark.
func TestAnAutoSheetsCodeDoesNotOutliveTheEpisode(t *testing.T) {
	prev := alarmIdle
	alarmIdle = 200 * time.Millisecond
	t.Cleanup(func() { alarmIdle = prev })
	d, set := wakeRig(t, true)
	set(map[string]string{house1: "pending", shed1: "disarmed", gate1: "disarmed"}, nil)
	d.alarmWakeCheck()
	s := up(d)
	if s == nil {
		t.Fatal("no sheet")
	}
	typeCode(t, d, d.r, "12") // touches restart the time
	if codeOf(s) != "12" {
		t.Fatalf("code %q", codeOf(s))
	}
	time.Sleep(time.Second)
	if codeOf(s) != "" || up(d) != s {
		t.Errorf("after the idle time: code %q, sheet kept %v", codeOf(s), up(d) == s)
	}
	typeCode(t, d, d.r, "34")
	set(map[string]string{house1: "disarmed", shed1: "disarmed", gate1: "disarmed"}, nil)
	d.alarmWakeCheck() // no frame is drawing the sheet
	if up(d) != nil || codeOf(s) != "" {
		t.Errorf("sheet %v code %q after the alarm ended", up(d), codeOf(s))
	}
}

func TestTheAlarmDoesNotLightTheScreenUnderAClosedCover(t *testing.T) {
	d, set := wakeRig(t, true)
	useCover(t, &fakeCover{here: true, closed: true})
	set(map[string]string{house1: "pending", shed1: "disarmed", gate1: "disarmed"}, nil)
	d.alarmWakeCheck()
	if up(d) == nil || d.on {
		t.Errorf("sheet %v, screen on %v", up(d), d.on)
	}
}

// Going to sleep closes the sheet that was looked at, not one that came up after.
func TestSleepClosesTheSheetItSaw(t *testing.T) {
	d, set := wakeRig(t, true)
	set(map[string]string{house1: "armed_home", shed1: "disarmed", gate1: "disarmed"}, nil)
	d.openAlarm(house1)
	d.alarmSleep()
	if up(d) != nil {
		t.Error("sleep left the sheet")
	}
}

// The frame's look at the alarms costs nothing unless a check was deferred by a call or a hold: with the
// flag clear it does nothing, with it set it runs the check, which clears it once nothing holds.
func TestTheFrameLooksAtAlarmsOnlyWhileDeferred(t *testing.T) {
	d, set := wakeRig(t, true)
	call := true
	alarmCallUp = func() bool { return call }
	alarmDeferred.Store(false)
	set(map[string]string{house1: "pending", shed1: "disarmed", gate1: "disarmed"}, nil)
	d.alarmFrameCheck() // flag clear: nothing is looked at
	if up(d) != nil || alarmDeferred.Load() {
		t.Fatal("the frame looked with no flag")
	}
	d.alarmWakeCheck() // under the call: deferred
	if up(d) != nil || !alarmDeferred.Load() {
		t.Fatalf("sheet %v deferred %v", up(d), alarmDeferred.Load())
	}
	d.alarmFrameCheck() // still held: stays deferred
	if up(d) != nil || !alarmDeferred.Load() {
		t.Fatal("opened over the call")
	}
	call = false
	d.alarmFrameCheck()
	if up(d) == nil || alarmDeferred.Load() {
		t.Errorf("sheet %v deferred %v", up(d), alarmDeferred.Load())
	}
}

// A voice turn over the page during an alarm leaves its sheet where it was: when the turn is over, the
// keypad is the page again, through pending and on to triggered (release review 2026-12-14).
func TestAVoiceTurnDoesNotTakeTheAlarmSheetAway(t *testing.T) {
	d, set := wakeRig(t, true)
	set(map[string]string{house1: "pending", shed1: "disarmed", gate1: "disarmed"}, nil)
	d.alarmWakeCheck()
	sh := up(d)
	if sh == nil {
		t.Fatal("no sheet")
	}
	turn := scene{phase: "listening"}
	d.dashScene(&turn, false)
	if turn.showDash || up(d) != sh {
		t.Fatalf("during the turn: dash %v, sheet kept %v", turn.showDash, up(d) == sh)
	}
	set(map[string]string{house1: "triggered", shed1: "disarmed", gate1: "disarmed"}, nil)
	d.alarmWakeCheck()
	after := scene{phase: "idle"}
	d.dashScene(&after, false)
	if !after.showDash || after.dashAlarm == nil || up(d) != sh {
		t.Errorf("after the turn: dash %v alarm %+v kept %v", after.showDash, after.dashAlarm, up(d) == sh)
	}
}

// An alarm going off comes before a cast too, which plays on behind it.
func TestTheAlarmSheetComesBeforeACast(t *testing.T) {
	d, set := wakeRig(t, true)
	if d.alarmOverCast() {
		t.Fatal("over a cast with no alarm going")
	}
	set(map[string]string{house1: "pending", shed1: "disarmed", gate1: "disarmed"}, nil)
	d.alarmWakeCheck()
	if !d.alarmOverCast() {
		t.Error("a cast would hide the keypad")
	}
}

// A screenshot never shows the keypad: the key lit under a finger would give the code away (release
// review 2026-12-14).
func TestTheAlarmKeypadIsKeptOutOfScreenshots(t *testing.T) {
	d, set := wakeRig(t, true)
	set(map[string]string{house1: "pending", shed1: "disarmed", gate1: "disarmed"}, nil)
	d.alarmWakeCheck()
	if up(d) == nil {
		t.Fatal("no sheet")
	}
	r := d.r
	r.draw(scene{now: time.Now(), phase: "idle", showDash: true, dashMode: config.DashboardDrawn, drawn: alarmPanels(),
		dashAlarm: d.alarmViewNow()})
	r.portalPillMu.Lock()
	n := len(r.secrets)
	r.portalPillMu.Unlock()
	if n == 0 {
		t.Error("the keypad is not marked as kept out of screenshots")
	}
}

// An alarm going off puts away a dashboard sheet that was up, which would cover the keypad and take its
// taps.
func TestTheAlarmSheetPutsAwayTheOtherDashboardSheets(t *testing.T) {
	d, set := wakeRig(t, true)
	d.mu.Lock()
	d.dashLibrary, d.dashMedia = &librarySheet{}, &mediaSheet{}
	d.mu.Unlock()
	set(map[string]string{house1: "pending", shed1: "disarmed", gate1: "disarmed"}, nil)
	d.alarmWakeCheck()
	d.mu.Lock()
	lib, media := d.dashLibrary, d.dashMedia
	d.mu.Unlock()
	if up(d) == nil || lib != nil || media != nil {
		t.Errorf("alarm %v, library %v, media %v", up(d) != nil, lib != nil, media != nil)
	}
}

// An alarm going off is over an add-on's panel both ways round: a panel asked for while its keypad is up
// is refused, and one already held is ended by the next frame's check.
func TestAlarmGoingOffComesBeforeAnAddonsPanel(t *testing.T) {
	panel := &dashboard.AlarmNow{Entity: "alarm_control_panel.house", State: "disarmed"}
	fakeAlarm(t, panel, true)
	h := &panelTestHost{owner: "browser"}
	oldHost, oldYield, oldRevoke, oldReclaim, oldChime, oldNotify, oldDoorbell, oldPortal := addonHost, panelYield, panelRevoke, panelReclaim, panelExitChime, panelNotifyCard, panelDoorbellUp, portalState
	t.Cleanup(func() {
		addonHost, panelYield, panelRevoke, panelReclaim, panelExitChime, panelNotifyCard, panelDoorbellUp, portalState = oldHost, oldYield, oldRevoke, oldReclaim, oldChime, oldNotify, oldDoorbell, oldPortal
	})
	addonHost = func() screenHost { return h }
	panelYield = func(*screen.Device, uint32) (screen.PanelInfo, error) {
		return screen.PanelInfo{Kind: addonapi.PanelDRM, Device: "/dev/dri/card0", Width: 800, Height: 1280, Rotation: 270}, nil
	}
	panelRevoke, panelReclaim, panelExitChime = func(*screen.Device) {}, func(*screen.Device) {}, func() {}
	panelNotifyCard = func() (notify.Notification, bool) { return notify.Notification{}, false }
	panelDoorbellUp = func(time.Time) bool { return false }
	portalState = func() portal.State { return portal.State{} }
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	d := &Display{on: true, poke: make(chan struct{}, 1)}
	h.d = d

	// The keypad up for an alarm going off: the panel is not given.
	d.dashAlarm = &alarmSheet{entity: panel.Entity, auto: true}
	panel.State = "pending"
	if _, err := d.takePanel("browser", 30002); err == nil {
		t.Fatal("a panel was given over an alarm going off")
	}

	// The panel held first, then the alarm: the frame's check ends the lease.
	panel.State = "disarmed"
	if _, err := d.takePanel("browser", 30002); err != nil {
		t.Fatalf("takePanel with no alarm: %v", err)
	}
	panel.State = "triggered"
	h.calls = nil
	if d.panelFrame(time.Now(), "idle", d.panelBoardBusy(false, false)) || h.PanelOwner() != "" ||
		!slices.Equal(h.calls, []string{"release-panel browser " + addonapi.PanelReasonPreempted}) {
		t.Fatalf("an alarm going off does not end the add-on's panel: owner %q, calls %v", h.PanelOwner(), h.calls)
	}
}
