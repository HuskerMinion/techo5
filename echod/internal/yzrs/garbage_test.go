package yzrs

import (
	"image"
	"testing"
	"time"
)

func testGarbage(t *testing.T) *GarbageCalendar {
	t.Helper()
	raw, err := assets.ReadFile("assets/yzrs-garbage.json")
	if err != nil {
		t.Fatal(err)
	}
	g, err := parseGarbage(raw)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestEmbeddedGarbageCalendar(t *testing.T) {
	g := testGarbage(t)
	if g.ValidFrom != "2026-04-01" || g.ValidTo != "2027-03-31" || g.Deadline != "08:00" || g.Deadline[:2] != "08" || garbageDeadlineHour != 8 {
		t.Fatalf("calendar header: %+v", g)
	}
	// Every date of the range is in the table: nothing is left to guess.
	n := 0
	for d := jst(2026, 4, 1, 0, 0); !d.After(jst(2027, 3, 31, 0, 0)); d = d.AddDate(0, 0, 1) {
		if _, ok := g.Lookup(d); !ok {
			t.Fatalf("%s is missing from the table", d.Format("2006-01-02"))
		}
		n++
	}
	if n != 365 || len(g.Days) != 365 {
		t.Fatalf("%d dates walked, %d in the table", n, len(g.Days))
	}
	// Spot checks from the city calendar, including the alternating Monday and New Year.
	for _, tc := range []struct {
		day  time.Time
		want []string
	}{
		{jst(2026, 12, 21, 12, 0), []string{"燃やせないごみ", "有害"}},
		{jst(2026, 12, 28, 12, 0), []string{"ペットボトル"}},
		{jst(2026, 12, 22, 12, 0), []string{"燃やせるごみ", "カン", "枝葉"}},
		{jst(2026, 12, 25, 12, 0), []string{"燃やせるごみ", "ビン", "シュレッダー紙", "枝葉"}},
		{jst(2026, 12, 26, 12, 0), nil},
		{jst(2027, 1, 1, 12, 0), nil},
	} {
		got, ok := g.Lookup(tc.day)
		if !ok || len(got) != len(tc.want) {
			t.Fatalf("%s: %v %v, want %v", tc.day.Format("2006-01-02"), got, ok, tc.want)
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Fatalf("%s: %v, want %v", tc.day.Format("2006-01-02"), got, tc.want)
			}
		}
	}
}

func TestGarbageBranchesAndLeaves(t *testing.T) {
	g := testGarbage(t)
	has := func(day time.Time) bool {
		kinds, _ := g.Lookup(day)
		for _, k := range kinds {
			if k == "枝葉" {
				return true
			}
		}
		return false
	}
	for _, d := range [][3]int{{2026, 12, 22}, {2026, 12, 25}, {2026, 12, 1}, {2026, 12, 4}, {2027, 1, 12}, {2027, 1, 15}} {
		if !has(jst(d[0], time.Month(d[1]), d[2], 12, 0)) {
			t.Fatalf("%v has no 枝葉", d)
		}
	}
	// Owner exceptions: no 枝葉 on these, and not on the New Year holiday.
	for _, d := range [][3]int{{2026, 12, 29}, {2027, 1, 1}, {2027, 1, 5}, {2027, 1, 8}} {
		if has(jst(d[0], time.Month(d[1]), d[2], 12, 0)) {
			t.Fatalf("%v has 枝葉 but must not", d)
		}
	}
	// From 2027-01-12 to the end of the range, every Tuesday and Friday has it; no other weekday does.
	for d := jst(2027, 1, 12, 12, 0); d.Before(jst(2027, 3, 31, 23, 0)); d = d.AddDate(0, 0, 1) {
		want := d.Weekday() == time.Tuesday || d.Weekday() == time.Friday
		if has(d) != want {
			t.Fatalf("%s (%s): 枝葉=%v, want %v", d.Format("2006-01-02"), d.Weekday(), has(d), want)
		}
	}
	// 2027-01-08's other kinds are untouched.
	if kinds, _ := g.Lookup(jst(2027, 1, 8, 12, 0)); len(kinds) != 2 || kinds[0] != "燃やせるごみ" || kinds[1] != "ビン" {
		t.Fatalf("2027-01-08: %v", kinds)
	}
}

func TestGarbageOutsideTheCalendarIsUnknown(t *testing.T) {
	g := testGarbage(t)
	for _, day := range []time.Time{jst(2026, 3, 31, 12, 0), jst(2027, 4, 1, 12, 0), jst(2030, 1, 1, 0, 0)} {
		if kinds, ok := g.Lookup(day); ok || kinds != nil || g.Covers(day) {
			t.Fatalf("%s is outside the calendar but was answered: %v", day.Format("2006-01-02"), kinds)
		}
	}
	// A date is read in JST: 2027-03-31 23:30 JST is 14:30 UTC the same day, and
	// 2027-03-31 16:00 UTC is already 04-01 in Japan.
	if !g.Covers(time.Date(2027, 3, 31, 14, 30, 0, 0, time.UTC)) || g.Covers(time.Date(2027, 3, 31, 16, 0, 0, 0, time.UTC)) {
		t.Fatal("the calendar date is not read in JST")
	}
	var none *GarbageCalendar
	if _, ok := none.Lookup(jst(2026, 12, 21, 0, 0)); ok || none.Covers(jst(2026, 12, 21, 0, 0)) {
		t.Fatal("a missing calendar answered")
	}
}

func TestGarbageShortNamesAndEmphasis(t *testing.T) {
	for full, short := range map[string]string{
		"燃やせるごみ": "燃", "燃やせないごみ": "不燃", "容器包装プラスチック": "プラ", "ペットボトル": "ペット",
		"古紙・古布": "古紙", "シュレッダー紙": "紙", "カン": "カン", "ビン": "ビン", "有害": "有害", "枝葉": "枝葉",
	} {
		if got := shortKind(full); got != short {
			t.Fatalf("%s -> %s, want %s", full, got, short)
		}
	}
	for _, tc := range []struct {
		at   time.Time
		want int
	}{
		{jst(2026, 12, 21, 0, 0), 0}, {jst(2026, 12, 21, 7, 59), 0}, {jst(2026, 12, 21, 8, 0), 1}, {jst(2026, 12, 21, 23, 59), 1},
		{time.Date(2026, 12, 20, 22, 59, 0, 0, time.UTC), 0}, // 07:59 JST
		{time.Date(2026, 12, 20, 23, 0, 0, 0, time.UTC), 1},  // 08:00 JST
	} {
		if got := emphasisDay(tc.at); got != tc.want {
			t.Fatalf("%v: day %d, want %d", tc.at, got, tc.want)
		}
	}
}

func TestWrapKinds(t *testing.T) {
	r := newTestRenderer(t)
	kinds := []string{"シュレッダー紙", "ビン", "燃やせるごみ"}
	lines := wrapKinds(r.kind, kinds, 214, 2)
	if len(lines) != 2 || lines[0] != "シュレッダー紙・ビン" || lines[1] != "燃やせるごみ" {
		t.Fatalf("lines: %q", lines)
	}
	if got := wrapKinds(r.kind, []string{"燃やせるごみ", "カン"}, 214, 2); len(got) != 1 || got[0] != "燃やせるごみ・カン" {
		t.Fatalf("one line expected: %q", got)
	}
	// Never more lines than the box has; the rest joins the last line.
	if got := wrapKinds(r.kind, kinds, 60, 2); len(got) != 2 {
		t.Fatalf("lines: %q", got)
	}
}

func garbageCanvas(t *testing.T, r *Renderer, at time.Time) *image.RGBA {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 960, 480))
	r.drawScreen(img, Frame{Now: at, Data: View{Status: "NO DATA"}})
	return img
}

// Before 08:00 today is stressed (terracotta fill), from 08:00 tomorrow is.
func TestGarbagePanelStressesTodayThenTomorrow(t *testing.T) {
	r := newTestRenderer(t)
	probe := func(box image.Rectangle) image.Point { return image.Pt(box.Min.X+40, box.Min.Y+4) }
	before := garbageCanvas(t, r, jst(2026, 12, 21, 7, 59))
	after := garbageCanvas(t, r, jst(2026, 12, 21, 8, 0))
	if before.RGBAAt(probe(garbageTodayBox).X, probe(garbageTodayBox).Y) != rustDeep || before.RGBAAt(probe(garbageTomorrowBox).X, probe(garbageTomorrowBox).Y) == rustDeep {
		t.Fatal("07:59 does not stress today")
	}
	if after.RGBAAt(probe(garbageTodayBox).X, probe(garbageTodayBox).Y) == rustDeep || after.RGBAAt(probe(garbageTomorrowBox).X, probe(garbageTomorrowBox).Y) != rustDeep {
		t.Fatal("08:00 does not stress tomorrow")
	}
	// The week list follows: the first row before 08:00, the second after.
	row := func(i int) image.Point { return image.Pt(panelLeft+4+8, garbageWeekTop+i*garbageRowH+14) }
	if before.RGBAAt(row(0).X, row(0).Y) != rustDeep || before.RGBAAt(row(1).X, row(1).Y) == rustDeep ||
		after.RGBAAt(row(0).X, row(0).Y) == rustDeep || after.RGBAAt(row(1).X, row(1).Y) != rustDeep {
		t.Fatal("the week list does not follow the stressed day")
	}
	// The panel stays inside the content area and clear of the tabs.
	if garbageTodayBox.Max.X > contentRight || garbageWeekTop+7*garbageRowH > 480 {
		t.Fatal("garbage panel leaves the screen area")
	}
}

func rustPixels(img *image.RGBA, box image.Rectangle) (n int) {
	for y := box.Min.Y; y < box.Max.Y; y++ {
		for x := box.Min.X; x < box.Max.X; x++ {
			if img.RGBAAt(x, y) == rust {
				n++
			}
		}
	}
	return
}

func TestGarbageNeedsUpdateOutsideTheCalendar(t *testing.T) {
	r := newTestRenderer(t)
	note := image.Rect(panelRight-170, 80, panelRight+1, 104)
	if n := rustPixels(garbageCanvas(t, r, jst(2026, 12, 21, 9, 0)), note); n != 0 {
		t.Fatalf("update notice shown inside the calendar (%d px)", n)
	}
	for _, at := range []time.Time{jst(2027, 4, 3, 9, 0), jst(2027, 3, 29, 9, 0), jst(2026, 3, 30, 9, 0)} {
		img := garbageCanvas(t, r, at)
		if n := rustPixels(img, note); n < 30 {
			t.Fatalf("%v: no update notice (%d px)", at, n)
		}
	}
	// Dates the calendar does not know are not stressed.
	img := garbageCanvas(t, r, jst(2027, 4, 3, 9, 0))
	for _, box := range []image.Rectangle{garbageTodayBox, garbageTomorrowBox} {
		if img.RGBAAt(box.Min.X+40, box.Min.Y+4) == rustDeep {
			t.Fatal("an unknown day is stressed")
		}
	}
	if img.RGBAAt(panelLeft+12, garbageWeekTop+8) == rustDeep || img.RGBAAt(panelLeft+12, garbageWeekTop+garbageRowH+8) == rustDeep {
		t.Fatal("an unknown day is stressed in the week list")
	}
}

// The garbage panel is on CLOCK only, and the CLOCK left side keeps the clock,
// the date and today's weather (no weekly weather).
func TestGarbagePanelOnClockOnly(t *testing.T) {
	r := newTestRenderer(t)
	clock, voice := image.NewRGBA(image.Rect(0, 0, 960, 480)), image.NewRGBA(image.Rect(0, 0, 960, 480))
	f := Frame{Now: jst(2026, 12, 21, 9, 0), Data: View{Status: "NO DATA"}}
	r.drawScreen(clock, f)
	f.Mode = ModeVoice
	r.drawScreen(voice, f)
	panel := image.Rect(panelLeft, 76, panelRight, 466)
	changed := func(img *image.RGBA) bool {
		for y := panel.Min.Y; y < panel.Max.Y; y++ {
			for x := panel.Min.X; x < panel.Max.X; x++ {
				if img.RGBAAt(x, y) != ground {
					return true
				}
			}
		}
		return false
	}
	if !changed(clock) {
		t.Fatal("no garbage panel on CLOCK")
	}
	// VOICE draws its own switches there, but never the panel's rows.
	for y := garbageWeekTop; y < 466; y++ {
		for x := panelLeft; x < wakeToggle.Min.X; x++ {
			if voice.RGBAAt(x, y) != ground {
				t.Fatalf("garbage panel remnant on VOICE at %d,%d", x, y)
			}
		}
	}
}
