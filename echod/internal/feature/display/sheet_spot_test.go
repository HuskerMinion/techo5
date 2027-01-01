//go:build spot

package display

import (
	"image"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

func spotScene(cat category) roundScene {
	now := time.Date(2026, 9, 18, 15, 0, 0, 0, time.Local)
	st := settings{cat: cat, now: now, brightness: 75, volume: 5, name: "Kitchen", version: "v0.0.0",
		slot: "a", address: "192.168.1.50", wifiName: "Connected", weather: "Home", night: defaultNight}
	sv := sheetView{st: st, now: now, snooze: 9}
	sv.bt.Available, sv.bt.Remembered = true, "Speaker"
	sv.security.SSHAvailable = true
	sv.alarms.Local = []config.Alarm{{ID: "a", Hour: 6, Minute: 30, Days: config.DaysWeekdays, On: true}}
	return roundScene{now: now, sheetOpen: true, sheet: sv}
}

// inCircle is whether a zone's middle is on the round panel, where a finger can reach it.
func inCircle(r image.Rectangle) bool {
	c := r.Min.Add(r.Max).Div(2)
	return math.Hypot(float64(c.X-center), float64(c.Y-center)) < center
}

// The six categories are tiles to tap and Done closes; every page of every category draws a place to
// tap for each row in view, and all of them are on the round panel.
func TestSpotSettingsDraw(t *testing.T) {
	r := newRoundRenderer(image.NewRGBA(image.Rect(0, 0, side, side)))
	grid := spotScene(catDisplay)
	grid.sheetGrid = true
	r.sheetFace(grid)
	cats, done := 0, 0
	for _, z := range r.zones {
		switch z.kind {
		case zoneCat:
			cats++
		case zoneDone:
			done++
		}
		if !inCircle(z.r) {
			t.Errorf("grid zone %+v is off the panel", z)
		}
	}
	if cats != int(categories) || done != 1 {
		t.Errorf("grid has %d categories and %d Done, want %d and 1", cats, done, categories)
	}

	for c := category(0); c < categories; c++ {
		r.sheetFace(spotScene(c))
		back, rows := false, 0
		for _, z := range r.zones {
			if !inCircle(z.r) {
				t.Errorf("%s: zone %+v is off the panel", categoryNames[c], z)
			}
			back = back || (z.kind == zoneAction && z.id == "back")
			if z.kind == zoneRow {
				rows++
			}
		}
		if !back || rows == 0 {
			t.Errorf("%s: back %v, %d row zones", categoryNames[c], back, rows)
		}
	}
}

// The round card's rows: Updates splits into its channel and its check, a button's status goes under
// its name, and a choice keeps its value without a second button.
func TestSpotAdaptRows(t *testing.T) {
	rows := adaptRows([]settingRow{
		{id: "updates", label: "Updates", sub: "This is v1", kind: ctlChoice, value: "Stable", button: "Check now"},
		{id: "bt", label: "Speaker", kind: ctlButton, value: "Not connected", button: "Connect"},
		{id: "weather", label: "Weather", kind: ctlChoice, value: "Home", button: "Show"},
	}, sheetView{})
	if len(rows) != 4 || rows[0].button != "" || rows[1].id != "updatecheck" || rows[1].button != "Check now" {
		t.Fatalf("updates = %+v", rows[:2])
	}
	if rows[2].sub != "Not connected" || rows[2].value != "" {
		t.Errorf("bt row = %+v", rows[2])
	}
	if rows[3].button != "" || rows[3].value != "Home" {
		t.Errorf("weather row = %+v", rows[3])
	}
}

// On the Spot an empty night is the default hours, so Never is a value of its own, read as no night.
func TestSpotNight(t *testing.T) {
	if nightPresets[0] == "" || nightText(nightPresets[0]) != "Never" {
		t.Errorf("Never is %q (%q)", nightPresets[0], nightText(nightPresets[0]))
	}
	if nightPresets[1] != defaultNight {
		t.Errorf("the default night isn't offered: %v", nightPresets)
	}
}

// A wide stepper value ("Same as volume") stacks the control under the words so neither the label
// nor its sub line is cut with an ellipsis, while rows that fit stay side by side and stacked -/+
// tap zones follow the drawn buttons.
func TestSpotStackedStepperRow(t *testing.T) {
	r := newRoundRenderer(image.NewRGBA(image.Rect(0, 0, side, side)))
	card := image.Rect(spotCardLeft, 0, spotCardRight, side)

	voice := settingRow{
		id:    "voicevol",
		label: "Voice volume",
		sub:   "Replies and announcements",
		kind:  ctlStepper,
		value: "Same as volume",
	}
	plan := r.planRow(card, voice)
	if !plan.stacked {
		t.Fatalf("expected wide stepper row to stack, got %+v", plan)
	}
	if got := strings.Join(plan.label, " "); got != voice.label {
		t.Errorf("stacked label = %q, want %q", got, voice.label)
	}
	if got := strings.Join(plan.sub, " "); got != voice.sub {
		t.Errorf("stacked sub = %q, want %q", got, voice.sub)
	}
	if plan.h <= r.rowH() || plan.controlY <= 0 {
		t.Errorf("stacked geometry h=%d controlY=%d (rowH=%d)", plan.h, plan.controlY, r.rowH())
	}

	// Draw the stacked row and verify its - and + tap zones land on the control line below the text.
	r.pending = r.pending[:0]
	r.settingRow(card, spotListTop, voice)
	var minus, plus zone
	var gotMinus, gotPlus bool
	for _, z := range r.pending {
		if z.kind != zoneRow || z.id != voice.id {
			continue
		}
		switch z.part {
		case partMinus:
			minus, gotMinus = z, true
		case partPlus:
			plus, gotPlus = z, true
		}
	}
	if !gotMinus || !gotPlus {
		t.Fatalf("stepper zones missing: minus=%v plus=%v", gotMinus, gotPlus)
	}
	wantY := spotListTop + plan.controlY
	for name, z := range map[string]zone{"minus": minus, "plus": plus} {
		midY := (z.r.Min.Y + z.r.Max.Y) / 2
		if midY < wantY-1 || midY > wantY+1 {
			t.Errorf("%s zone center Y = %d, want %d (rect %v)", name, midY, wantY, z.r)
		}
		if !inCircle(z.r) {
			t.Errorf("%s zone %v is off the round panel", name, z.r)
		}
	}

	// A row whose words fit beside the stepper keeps the single-line layout.
	short := settingRow{id: "volume", label: "Volume", kind: ctlStepper, value: "3 of 30"}
	if p := r.planRow(card, short); p.stacked {
		t.Errorf("short stepper row stacked unexpectedly: %+v", p)
	}

	// A labeled ctlDays row stacks when the seven day chips squeeze its label; an unlabeled one does not.
	days := settingRow{id: "days", label: "Repeat days", kind: ctlDays, days: config.DaysWeekdays}
	if p := r.planRow(card, days); !p.stacked || strings.Join(p.label, " ") != days.label {
		t.Errorf("labeled ctlDays plan = %+v, want stacked with whole label", p)
	}
	unlabeledDays := settingRow{id: "e.days", kind: ctlDays, days: config.DaysWeekdays}
	if p := r.planRow(card, unlabeledDays); p.stacked {
		t.Errorf("unlabeled ctlDays stacked unexpectedly: %+v", p)
	}
}

// Every category card, including Alarms & Timers with two buttons (Back and + Add alarm), keeps all
// row tap zones strictly above the bottom buttons' area with consistent clearance.
func TestSpotCardListClearOfButtons(t *testing.T) {
	r := newRoundRenderer(image.NewRGBA(image.Rect(0, 0, side, side)))

	check := func(name string, sc roundScene, wantAdd bool) {
		t.Helper()
		r.sheetFace(sc)
		minBtnY := side
		maxRowY := 0
		hasBack, hasAdd := false, false
		for _, z := range r.zones {
			switch z.kind {
			case zoneAction:
				if z.r.Min.Y < minBtnY {
					minBtnY = z.r.Min.Y
				}
				hasBack = hasBack || z.id == "back"
				hasAdd = hasAdd || z.id == "add"
			case zoneRow:
				if z.r.Max.Y > maxRowY {
					maxRowY = z.r.Max.Y
				}
			}
		}
		if !hasBack || (wantAdd && !hasAdd) {
			t.Fatalf("%s: missing action buttons (back=%v add=%v)", name, hasBack, hasAdd)
		}
		if maxRowY == 0 {
			t.Fatalf("%s: no row zones drawn", name)
		}
		if maxRowY > spotListBottom {
			t.Errorf("%s: lowest row zone ends at %d, past spotListBottom %d", name, maxRowY, spotListBottom)
		}
		if minBtnY-maxRowY < 16 {
			t.Errorf("%s: lowest row zone (%d) too close to buttons (%d)", name, maxRowY, minBtnY)
		}
	}

	for c := category(0); c < categories; c++ {
		check(categoryNames[c], spotScene(c), c == catAlarms)
	}
	// Alarms with no local alarms (the default state) also ends cleanly above Back and + Add alarm.
	noAlarms := spotScene(catAlarms)
	noAlarms.sheet.alarms.Local = nil
	check("Alarms (empty)", noAlarms, true)
}
