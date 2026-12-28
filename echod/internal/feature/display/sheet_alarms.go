//go:build !dot

package display

import (
	"cmp"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/alarm"
	"github.com/HuskerMinion/techo5/echod/internal/feature/ring"
	"github.com/HuskerMinion/techo5/echod/internal/feature/timer"
	"github.com/HuskerMinion/techo5/echod/internal/lib/locale"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
)

// The settings screen's Alarms & Timers card: the alarms, then how they ring. A tap on an alarm opens
// it in the editor, which takes the card over; its switch turns it on and off where it stands.

// repeatNames are the Repeat list's choices, in the order of repeats.
var repeatNames = []string{"Once", "Every day", "Weekdays", "Weekends"}

func alarmsCard(sv sheetView) cardView {
	if sv.draft != nil {
		return alarmEditorCard(sv, *sv.draft)
	}
	v := cardView{
		title: tr(categoryTitleKeys[catAlarms]), blurb: tr(categoryBlurbKeys[catAlarms]),
		actions: []headerAction{{id: "add", label: tr("ui_add_alarm"), style: btnPrimary}},
	}
	for _, row := range alarmRows(sv.alarms) {
		switch {
		case row.snoozed != nil:
			v.rows = append(v.rows, settingRow{id: "snoozed", label: fmt.Sprintf(tr("ui_snoozed_until_s"), clockText(row.snoozed.At)),
				sub: cmp.Or(row.snoozed.Label, tr("alarm")), bold: true, kind: ctlButton, button: tr("cancel")})
		case row.local != nil:
			a := row.local
			sub := capitalize(alarmWhen(*a))
			if a.Label != "" {
				sub += " · " + a.Label
			}
			v.rows = append(v.rows, settingRow{id: "alarm:" + a.ID, label: clockTime(a.Hour, a.Minute), sub: sub,
				bold: true, kind: ctlToggle, on: a.On, rowTap: true})
		case row.followed != nil:
			f := row.followed
			label, when := tr("ui_not_set"), tr("ui_in_home_assistant")
			if !f.At.IsZero() {
				label, when = clockText(f.At), dayWord(f.At, sv.now)
			}
			if !f.Armed {
				when = tr("ui_off")
			}
			v.rows = append(v.rows, settingRow{label: label, sub: fmt.Sprintf(tr("ui_from_home_assistant_s"), cmp.Or(f.Label, f.Entity)),
				bold: true, kind: ctlValue, value: when})
		}
	}
	if len(v.rows) == 0 {
		v.rows = append(v.rows, settingRow{label: tr("ui_no_alarms_yet"), sub: tr("ui_add_one_here_or_from_home_assistant"), kind: ctlValue})
	} else if off := config.Get().Alarms.AllOff; off || len(sv.alarms.Local)+len(sv.alarms.Followed) > 1 {
		// Every alarm at once, for a trip (D#350): over the list, so a list of alarms each switched on
		// does not look like it will ring while they are all off.
		sub := tr("ui_all_alarms_on_sub")
		if off {
			sub = tr("ui_all_alarms_off_sub")
		}
		v.rows = append([]settingRow{{id: "allalarms", label: tr("ui_all_alarms"), sub: sub, kind: ctlToggle, on: !off}}, v.rows...)
	}
	v.rows = append(v.rows, timerRows(sv)...)
	rows := []settingRow{
		{id: "sunrise", label: tr("wake_with_light"), sub: sunriseSub(), kind: ctlChoice, value: sunriseValue()},
	}
	if anySunrise() {
		rows = append(rows, settingRow{id: "sunface", label: tr("ui_sun_with_a_face"),
			sub: tr("ui_a_face_on_it_for_whoever_has_to_look_at_it"), kind: ctlToggle, on: config.Get().Alarms.SunriseFace})
	}
	v.rows = append(v.rows, rows...)
	return v.withRows(
		settingRow{id: "snooze", label: tr("ui_snooze_length"), kind: ctlStepper, value: fmt.Sprintf(tr("ui_d_min"), sv.snooze)},
		settingRow{id: "ringlen", label: tr("ui_alarm_rings_for"), sub: tr("ui_then_it_stops_by_itself"), kind: ctlStepper, value: fmt.Sprintf(tr("ui_d_min"), int(config.Get().Alarms.RingFor()/time.Minute))},
		ringVolumeRow(),
		settingRow{id: "alarmsound", label: tr("alarm_sound"), sub: tr("ui_plays_once_when_you_choose_it"), kind: ctlChoice, value: alarm.Get().Sound()},
		settingRow{id: "alarmwords", label: tr("said_as_it_rings"), sub: tr("ui_spoken_by_home_assistant"), kind: ctlChoice, value: alarm.Get().Say().Label()},
		settingRow{id: "alarmrise", label: tr("ui_gets_louder"), sub: tr("ui_from_quiet_up_to_the_ring_volume"), kind: ctlChoice, value: alarm.Get().Rise().Label()},
	)
}

// ringVolumeRow is how loud alarms and timers ring. At zero it says what that means in words, since a
// silent alarm is the one setting on this card that can make somebody late.
func ringVolumeRow() settingRow {
	n := ring.Level()
	if n == 0 {
		return settingRow{id: "ringvol", label: tr("ui_ring_volume"), sub: tr("ui_alarms_and_timers_will_make_no_sound"), kind: ctlStepper, value: tr("ui_silent")}
	}
	return settingRow{id: "ringvol", label: tr("ui_ring_volume"), sub: tr("ui_alarms_and_timers_not_the_music"), kind: ctlStepper,
		value: fmt.Sprintf(tr("level_of"), n, sheetVolumeSteps)}
}

func (v cardView) withRows(rows ...settingRow) cardView {
	v.rows = append(v.rows, rows...)
	return v
}

// timerRows are the Alarms & Timers card's timers: what is counting down now, then a row that sets
// one. A timer set here can be stopped here; so can one from Home Assistant, a timer set by voice, when
// the device can ask Home Assistant to cancel it (timer.HAStoppable: a token, and Home Assistant 2026.12
// or later); otherwise it is shown and left alone. A silent one (timer_start_silent) is held here but is an automation's
// wait, which the automation ends itself: stopping it here would only hide the countdown while the
// automation waited on, so it is shown as Home Assistant's are.
func timerRows(sv sheetView) []settingRow {
	var rows []settingRow
	haStop := haStoppable()
	for _, c := range sv.timers {
		if !c.Active {
			continue
		}
		where := tr("ui_from_home_assistant")
		if c.Local && !c.Silent {
			where = tr("ui_set_here")
		}
		if c.Name != "" && c.Name != "Timer" {
			where += " · " + c.Name
		}
		row := settingRow{id: "timer:" + c.ID, label: timerLeft(c.Left), sub: where, bold: true, kind: ctlValue, value: tr("ui_running")}
		if c.Local && !c.Silent || !c.Local && haStop {
			row.kind, row.button, row.value = ctlButton, tr("stop"), ""
		}
		rows = append(rows, row)
	}
	// The row that sets one goes under whatever is already counting down.
	return append(rows, settingRow{id: "newtimer", label: tr("new_timer"),
		sub: tr("ui_rings_from_this_device_itself"), kind: ctlButton, button: tr("ui_set")})
}

// haStoppable is timer.HAStoppable, a variable for tests.
var haStoppable = timer.HAStoppable

// timerLeft is how long a timer has to run, as the row says it: minutes and seconds under an hour,
// hours and minutes over it.
func timerLeft(d time.Duration) string {
	d = d.Round(time.Second)
	if d >= time.Hour {
		return fmt.Sprintf("%d:%02d:%02d", int(d/time.Hour), int(d/time.Minute)%60, int(d/time.Second)%60)
	}
	return fmt.Sprintf("%d:%02d", int(d/time.Minute), int(d/time.Second)%60)
}

// The New timer row's choices.
var timerLengths = []time.Duration{time.Minute, 2 * time.Minute, 3 * time.Minute, 5 * time.Minute,
	10 * time.Minute, 15 * time.Minute, 20 * time.Minute, 30 * time.Minute, 45 * time.Minute, time.Hour}

// timerLabels are timerLengths as the list says them, in the screen's language.
func timerLabels() []string {
	out := make([]string, len(timerLengths))
	for i, d := range timerLengths {
		switch {
		case d == time.Hour:
			out[i] = tr("one_hour")
		case d == time.Minute:
			out[i] = tr("one_minute")
		default:
			out[i] = fmt.Sprintf(tr("ui_d_minutes"), int(d/time.Minute))
		}
	}
	return out
}

// alarmEditorCard is one alarm being set. Its heading says when it will ring, so a change reads
// back at once.
func alarmEditorCard(sv sheetView, d alarmDraft) cardView {
	a := d.alarm
	title := tr("ui_edit_alarm")
	if d.isNew {
		title = tr("ui_new_alarm")
	}
	when := clockTime(a.Hour, a.Minute)
	at, once := tr("alarm_rings_at"), tr("alarm_rings_once")
	if a.LightOnly {
		at, once = tr("alarm_lights_at"), tr("alarm_lights_once")
	}
	blurb := fmt.Sprintf(at, when, daysLabel(a.Days))
	if a.Days&config.DaysEvery == config.DaysOnce {
		blurb = fmt.Sprintf(once, when)
		if t, ok := a.OnDate(); ok {
			blurb += ", " + locale.LongDate(t, screenLang())
		}
	}
	v := cardView{
		title: title, blurb: blurb,
		actions: []headerAction{{id: "save", label: tr("ui_save"), style: btnPrimary}, {id: "cancel", label: tr("cancel"), style: btnSecondary}},
		rows: []settingRow{
			{id: "e.hour", label: tr("ui_hour"), kind: ctlStepper, value: hourText(a.Hour)},
			{id: "e.minute", label: tr("ui_minute"), kind: ctlStepper, value: fmt.Sprintf(":%02d", a.Minute)},
			{id: "e.repeat", label: tr("repeat"), kind: ctlChoice, value: repeatName(a.Days)},
			{id: "e.days", label: tr("ui_days"), kind: ctlDays, days: a.Days},
		},
	}
	// A reminder is nobody waking up, so it has no light of its own to choose.
	if !a.Remind {
		v.rows = append(v.rows, settingRow{id: "e.sunrise", label: tr("wake_with_light"), kind: ctlChoice, value: alarmSunriseValue(a)})
		// A silent alarm is Home Assistant's, set there; it has no light to be only.
		if !a.Silent {
			v.rows = append(v.rows, settingRow{id: "e.lightonly", label: tr("ui_light_only"),
				sub: tr("ui_no_sound_the_light_then_the_night_ends"), kind: ctlToggle, on: a.LightOnly})
		}
		// Music in place of the alarm sound (#651), for an alarm that rings. Under Light only, so the
		// toggle does not move under the finger as this row comes and goes with it.
		if !a.Silent && !a.LightOnly {
			v.rows = append(v.rows, settingRow{id: "e.wake", label: tr("wake_with"), sub: tr("wake_with_sub"), kind: ctlChoice, value: wakeValue(a.Wake)})
		}
	}
	if !d.isNew {
		del := settingRow{id: "e.delete", label: tr("ui_delete_alarm"), sub: tr("asks_twice"), kind: ctlDanger, button: tr("ui_delete")}
		if !d.deleteArm.IsZero() && sv.now.Sub(d.deleteArm) < restartWindow {
			del.sub, del.button = tr("ui_tap_again_to_delete_it"), tr("ui_confirm")
		}
		v.rows = append(v.rows, del)
	}
	return v
}

// repeatName is a set of days as the Repeat list names it; any other set is Custom.
func repeatName(days uint8) string {
	for i, r := range repeats {
		if r == days {
			return repeatLabels()[i]
		}
	}
	return tr("ui_custom")
}

// daysLabel is config.DaysLabel in the screen's language: "every day", "weekdays", or the days' short
// names.
func daysLabel(days uint8) string {
	switch days & config.DaysEvery {
	case config.DaysOnce:
		return tr("days_once")
	case config.DaysEvery:
		return tr("days_every_day")
	case config.DaysWeekdays:
		return tr("days_weekdays")
	case config.DaysWeekends:
		return tr("days_weekends")
	}
	// 2023-01-01 was a Sunday, the first of config's days.
	sunday := time.Date(2023, time.January, 1, 12, 0, 0, 0, time.UTC)
	var out []string
	for i := range 7 {
		if days&(1<<i) != 0 {
			out = append(out, locale.ShortWeekday(sunday.AddDate(0, 0, i), screenLang()))
		}
	}
	return strings.Join(out, " ")
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	// By letter, not byte: a name like élodie starts with two bytes.
	r, size := utf8.DecodeRuneInString(s)
	return string(locale.UpperRune(screenLang(), r)) + s[size:]
}

// dayWord is when t falls, from now: Today, Tomorrow, or the weekday within the week.
func dayWord(t, now time.Time) string {
	y1, m1, d1 := now.Date()
	y2, m2, d2 := t.In(now.Location()).Date()
	days := int(time.Date(y2, m2, d2, 0, 0, 0, 0, time.UTC).Sub(time.Date(y1, m1, d1, 0, 0, 0, 0, time.UTC)).Hours() / 24)
	switch {
	case days == 0:
		return tr("today")
	case days == 1:
		return tr("tomorrow")
	case days > 1 && days < 7:
		return locale.Weekday(t, screenLang())
	}
	if lang := screenLang(); lang != "" && lang != "en" {
		return locale.MonthDay(t, lang)
	}
	return t.Format("Jan 2")
}

// alarmWhen is config's Alarm.When in the screen's language: the date of a dated one-off, the days
// otherwise.
func alarmWhen(a config.Alarm) string {
	if t, ok := a.OnDate(); ok {
		return locale.ShortDate(t, screenLang())
	}
	return daysLabel(a.Days)
}

// actionTap is a button in the card's header.
func (d *Display) actionTap(id string) {
	switch id {
	case "back":
		d.sheetBack()
	case "colorsdone":
		d.mu.Lock()
		d.colors, d.cardScroll = false, 0
		d.mu.Unlock()
	case "add":
		d.EditNewAlarm()
	case "cancel":
		d.closeDraft()
	case "save":
		d.mu.Lock()
		dr := d.draft
		d.mu.Unlock()
		if dr == nil {
			return
		}
		a := dr.alarm
		a.On = true
		var err error
		if dr.isNew {
			var al config.Alarm
			if al, err = alarm.Get().Set(a.Hour, a.Minute, a.Days, a.Label); err == nil && (al.Sunrise != a.Sunrise || al.LightOnly != a.LightOnly || al.Wake != a.Wake) {
				al.Sunrise, al.LightOnly, al.Wake = a.Sunrise, a.LightOnly, a.Wake
				err = alarm.Get().Put(al)
			}
		} else {
			err = alarm.Get().Put(a)
		}
		if err != nil {
			slog.Warn("saving an alarm failed", "err", err)
			return
		}
		d.closeDraft()
	}
}

func (d *Display) closeDraft() {
	d.mu.Lock()
	d.draft, d.picker, d.cardScroll = nil, "", 0
	d.mu.Unlock()
}

// editDraft changes the alarm open in the editor, if one is.
func (d *Display) editDraft(f func(*alarmDraft)) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.draft != nil {
		c := *d.draft
		f(&c)
		d.draft = &c
	}
}

// alarmRowTap is a tap on one of the Alarms card's rows, or the editor's; it reports whether the row
// was one of theirs.
func (d *Display) alarmRowTap(id string, p part, opt int) bool {
	if key, ok := strings.CutPrefix(id, "timer:"); ok {
		// The device's own timer is stopped here, and Home Assistant's is asked to stop where its row has
		// the button (timerRows); a silent timer's row has none, its automation ends it.
		for _, c := range timer.Get().List(time.Now()) {
			switch {
			case c.ID != key || c.Silent:
			case c.Local:
				timer.Get().Cancel(key)
			default:
				// Home Assistant's: asked over the network, off the screen's loop; the row goes when Home
				// Assistant says the timer was canceled.
				safe.Go("timer: stop in Home Assistant", func() { timer.StopHA(key) })
			}
		}
		return true
	}
	if key, ok := strings.CutPrefix(id, "alarm:"); ok {
		for _, a := range config.Get().Alarms.List {
			if a.ID != key {
				continue
			}
			if p == partRow {
				d.mu.Lock()
				d.draft, d.cardScroll = &alarmDraft{alarm: a}, 0
				d.mu.Unlock()
				return true
			}
			// Decided at the tap, not flipped inside Update: a one-off may ring while Update waits for its turn.
			on := !a.On
			if err := alarm.Get().Update(key, func(al *config.Alarm) { al.On = on }); err != nil {
				slog.Warn("saving an alarm failed", "err", err)
			}
		}
		return true
	}
	switch id {
	case "snoozed":
		alarm.Get().CancelSnoozes()
	case "snooze":
		n := config.Get().Alarms.Snooze()
		switch p {
		case partMinus:
			alarm.Get().SetSnooze(n - 1)
		case partPlus:
			alarm.Get().SetSnooze(n + 1)
		}
	case "ringlen":
		n := int(config.Get().Alarms.RingFor() / time.Minute)
		switch p {
		case partMinus:
			alarm.Get().SetRingMinutes(n - 1)
		case partPlus:
			alarm.Get().SetRingMinutes(n + 1)
		}
	case "ringvol":
		n := ring.Level()
		switch p {
		case partMinus:
			alarm.Get().SetRingVolume(n-1, true)
		case partPlus:
			alarm.Get().SetRingVolume(n+1, true)
		}
	case "alarmsound", "alarmwords", "alarmrise", "e.repeat", "e.sunrise", "e.wake":
		d.openPicker(id)
	case "e.hour":
		d.editDraft(func(dr *alarmDraft) {
			switch p {
			case partMinus:
				dr.alarm.Hour = (dr.alarm.Hour + 23) % 24
			case partPlus:
				dr.alarm.Hour = (dr.alarm.Hour + 1) % 24
			}
		})
	case "e.minute":
		d.editDraft(func(dr *alarmDraft) {
			switch p {
			case partMinus:
				dr.alarm.Minute = ((dr.alarm.Minute+4)/5*5 + 55) % 60
			case partPlus:
				dr.alarm.Minute = (dr.alarm.Minute/5*5 + 5) % 60
			}
		})
	case "e.days":
		if p == partDay && opt >= 0 && opt < 7 {
			d.editDraft(func(dr *alarmDraft) { dr.alarm.Days ^= 1 << opt })
		}
	case "e.lightonly":
		d.editDraft(func(dr *alarmDraft) { dr.alarm.LightOnly = !dr.alarm.LightOnly })
	case "e.delete":
		d.mu.Lock()
		dr := d.draft
		d.mu.Unlock()
		if dr == nil || dr.isNew {
			return true
		}
		if !dr.deleteArm.IsZero() && time.Since(dr.deleteArm) < restartWindow {
			if err := alarm.Get().Delete(dr.alarm.ID); err != nil {
				slog.Warn("deleting an alarm failed", "err", err)
			}
			d.closeDraft()
			return true
		}
		d.editDraft(func(dr *alarmDraft) { dr.deleteArm = time.Now() })
	default:
		return false
	}
	return true
}

// wakeOptions are the Wake with list's choices for an alarm that wakes with cur: the alarm sound, the
// music on offer (alarm.WakeChoices, which may still be on its way), and cur where it is not on offer
// now, so the list still shows it.
func wakeOptions(cur config.WakeWith) []config.WakeWith {
	out := append([]config.WakeWith{{}}, alarm.Get().WakeChoices(0)...)
	if cur.Music() && !slices.Contains(out, cur) {
		out = append(out, cur)
	}
	return out
}

// wakeShown is the Wake with list as it was last drawn, which a tap is read against: Music Assistant's
// favorites can arrive while the list is open, and a list built again at the tap could have moved the
// one tapped.
var wakeShown struct {
	sync.Mutex
	opts []config.WakeWith
}

// wakeLabel is a Wake with choice as the list says it.
func wakeLabel(w config.WakeWith) string {
	switch {
	case !w.Music():
		return tr("alarm_sound")
	case w.Kind == config.WakeMusic:
		return fmt.Sprintf(tr("wake_music_s"), w.Name)
	}
	return fmt.Sprintf(tr("wake_radio_s"), w.Name)
}

// wakeValue is what the editor's Wake with row says: the alarm sound, or the music's name.
func wakeValue(w config.WakeWith) string {
	if !w.Music() {
		return tr("alarm_sound")
	}
	return w.Name
}
