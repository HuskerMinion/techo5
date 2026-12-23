package setup

import (
	"errors"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/alarm"
	"github.com/HuskerMinion/techo5/echod/internal/feature/ring"
	"github.com/HuskerMinion/techo5/echod/internal/feature/timer"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/internal/lib/locale"
)

// The Alarms & Timers tab: everything on the device that goes off, each in a drawer that opens to
// change it, and a drawer that adds another. On a Dot this is the only place its alarms can be seen
// at all.

// wakeLights are the Wake with light choices, in minutes, as the screen offers them.
var wakeLights = []int{5, 10, 15, 20, 30}

func alarmsSection(w http.ResponseWriter, token string) {
	now := time.Now()
	v := alarm.Get().View(now)
	timers := timer.Get().List(now)
	// Asked once for the page: Music Assistant's favorites can take a moment to come.
	wakes := alarm.Get().WakeChoices(3 * time.Second)

	sectionOpen(w, "alarm_edit", tr("web_alarms_coming_up"))
	fmt.Fprintf(w, `<p class="note" style="margin-top:0">%s</p>`, tr("web_alarms_reminder_note"))
	shown := 0
	for _, c := range timers {
		if !c.Active {
			continue
		}
		shown++
		timerDrawer(w, token, c)
	}
	for _, a := range v.Local {
		shown++
		alarmDrawer(w, token, a, wakes)
	}
	if shown == 0 {
		fmt.Fprintf(w, `<p class="note">%s</p>`, tr("web_alarms_nothing_set"))
	}
	if len(v.Snoozed) > 0 {
		fmt.Fprint(w, `<form method="post" action="/setup/save" class="btns">`)
		hidden(w, token, "snoozes_cancel")
		for _, s := range v.Snoozed {
			fmt.Fprintf(w, `<span class="where">%s%s</span>`, trf("web_alarms_snoozed_until_s", clockText(s.At)), labelSuffix(s.Label))
		}
		fmt.Fprintf(w, `<button type="submit" class="quiet">%s</button></form>`, tr("web_alarms_cancel_snoozes"))
	}
	sectionClose(w)

	addDrawer(w, token, wakes)

	if len(v.Followed) > 0 {
		sectionOpen(w, "haalarms", tr("web_alarms_from_ha"))
		fmt.Fprintf(w, `<p class="note" style="margin-top:0">%s</p>`, tr("web_alarms_followed_note"))
		for _, f := range v.Followed {
			when := tr("web_alarms_not_set")
			if !f.At.IsZero() {
				when = clockText(f.At)
			}
			state := tr("web_alarms_state_on")
			if !f.Armed {
				state = tr("web_alarms_state_off")
			}
			fmt.Fprintf(w, `<p style="margin:.3rem 0"><span class="chip">%s</span> <strong>%s</strong> %s <span class="where">· %s</span></p>`,
				tr("web_alarms_alarm"), html.EscapeString(when), html.EscapeString(cmpOr(f.Label, f.Entity)), state)
		}
		sectionClose(w)
	}

	prefsSection(w, token)
}

func timerDrawer(w http.ResponseWriter, token string, c timer.Countdown) {
	where := tr("web_alarms_set_through_ha")
	if c.Local && !c.Silent {
		where = tr("web_alarms_this_device")
	}
	fmt.Fprintf(w, `<details><summary><span class="chip tim">%s</span><span class="when">%s</span><span class="what">%s</span><span class="where">%s</span></summary><div class="body">`,
		tr("web_alarms_timer"), timeLeft(c.Left), html.EscapeString(cmpOr(c.Name, tr("web_alarms_timer"))), trf("web_alarms_left_s", where))
	switch {
	case c.Silent:
		// A silent timer is an automation's wait, shown here: the automation cancels it when the wait is
		// over, and canceling it from this page would only hide the countdown while it waited on.
		fmt.Fprintf(w, `<p class="note">%s</p>`, tr("web_alarms_silent_timer_note"))
	case c.Local:
		fmt.Fprint(w, `<form method="post" action="/setup/save" class="btns">`)
		hidden(w, token, "timer_cancel")
		fmt.Fprintf(w, `<input type="hidden" name="id" value="%s"><button type="submit" class="quiet">%s</button></form>`,
			html.EscapeString(c.ID), tr("web_alarms_cancel_timer"))
	default:
		fmt.Fprintf(w, `<p class="note">%s</p>`, tr("web_alarms_canceled_by_voice"))
	}
	fmt.Fprint(w, `</div></details>`)
}

func alarmDrawer(w http.ResponseWriter, token string, a config.Alarm, wakes []config.WakeWith) {
	kind, chip := tr("web_alarms_alarm"), "chip"
	if a.Remind {
		kind, chip = tr("web_alarms_reminder"), "chip rem"
	}
	where := capitalize(a.When())
	switch {
	case a.Remind && len(a.RingOn) > 0:
		where += " · " + trf("web_alarms_here_and_s", strings.Join(a.RingOn, ", "))
	case !a.Remind:
		if m := config.Get().Alarms.SunriseFor(a); m > 0 {
			where += " · " + trf("web_alarms_light_d_min", m)
		}
		if a.LightOnly {
			where += " · " + tr("web_alarms_light_only_lc")
		}
		if w := a.Waking(); w.Music() {
			where += " · " + trf("web_alarms_wakes_with_s", w.Name)
		}
	}
	cls := ""
	if !a.On {
		cls, where = ` class="off"`, where+" · "+tr("web_alarms_state_off")
	}
	label := html.EscapeString(a.Label)
	if a.Label == "" {
		label = `<span class="note">` + tr("web_alarms_no_words") + `</span>`
	}
	fmt.Fprintf(w, `<details%s><summary><span class="%s">%s</span><span class="when">%s</span><span class="what">%s</span><span class="where">%s</span></summary><div class="body">`,
		cls, chip, kind, clockTime(a.Hour, a.Minute), label, html.EscapeString(where))

	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "alarm_edit")
	fmt.Fprintf(w, `<input type="hidden" name="id" value="%s">`, html.EscapeString(a.ID))
	whenFields(w, "e"+a.ID, fmt.Sprintf("%02d:%02d", a.Hour, a.Minute), a.Label, a.Remind)
	daysField(w, a.Days)
	if a.Remind {
		ringOnField(w, "r"+a.ID, strings.Join(a.RingOn, ", "))
	} else {
		sunriseField(w, "s"+a.ID, a.Sunrise)
		if !a.Silent {
			lightOnlyField(w, a.LightOnly)
			wakeField(w, "w"+a.ID, a.Wake, wakes)
		}
	}
	toggle, turn := tr("web_alarms_turn_off"), "off"
	if !a.On {
		toggle, turn = tr("web_alarms_turn_on"), "on"
	}
	fmt.Fprintf(w, `<input type="hidden" name="turn" value="%s">`, turn)
	// Only Save needs the time filled in: turning one off or deleting it goes through whatever the box
	// holds (formnovalidate).
	fmt.Fprintf(w, `<div class="btns"><button type="submit" name="act" value="save">%s</button>
	 <button type="submit" name="act" value="toggle" class="quiet" formnovalidate>%s</button>
	 <button type="submit" name="act" value="delete" class="quiet danger" formnovalidate>%s</button></div></form></div></details>`,
		tr("web_save"), toggle, tr("web_delete"))
}

func addDrawer(w http.ResponseWriter, token string, wakes []config.WakeWith) {
	// The drawer is not in a card of its own, so it is the section: it stays open when the page comes
	// back from it, with what happened said inside.
	open := ""
	if cameBackTo(w, "alarm_add") {
		open = " open"
	}
	fmt.Fprintf(w, `<details id="sec-alarm_add"%s><summary><strong style="color:var(--accent)">+ %s</strong></summary><div class="body">`, open, tr("web_alarms_add_title"))
	sayHere(w, "alarm_add")
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "alarm_add")
	fmt.Fprintf(w, `<label>%s</label><div class="kinds">
	 <label><input type="radio" name="kind" value="alarm" checked>%s</label>
	 <label><input type="radio" name="kind" value="reminder">%s</label>
	 <label><input type="radio" name="kind" value="timer">%s</label></div>
	 <div class="row"><div><label for="at">%s</label><input id="at" name="at" type="time"></div>
	 <div><label for="in">%s</label>
	 <input id="in" name="in" placeholder="%s" autocomplete="off"></div></div>
	 <label for="label">%s</label>
	 <input id="label" name="label" maxlength="80" autocomplete="off" placeholder="%s">`,
		tr("web_alarms_what"), tr("web_alarms_alarm"), tr("web_alarms_reminder"), tr("web_alarms_timer"),
		tr("web_alarms_at"), tr("web_alarms_or_in"), "20 minutes", // what timer.ParseDuration reads, so the same in every language
		tr("web_alarms_words_add"), trAttr("web_alarms_words_placeholder"))
	daysField(w, config.DaysOnce)
	ringOnField(w, "addring", "")
	sunriseField(w, "addsun", 0)
	// Light only is for an alarm; the page hides it while Reminder or Timer is chosen (.alarmonly).
	fmt.Fprint(w, `<div class="alarmonly">`)
	lightOnlyField(w, false)
	wakeField(w, "addwake", config.WakeWith{}, wakes)
	fmt.Fprint(w, `</div>`)
	fmt.Fprintf(w, `<p class="note">%s</p>
	 <div class="btns"><button type="submit">%s</button></div></form></div></details>`, tr("web_alarms_add_note"), tr("web_alarms_add"))
}

func prefsSection(w http.ResponseWriter, token string) {
	c := config.Get()
	sectionOpen(w, "alarm_prefs", tr("web_alarms_prefs_title"), alarmPrefsSummary(c.Alarms.Snooze(), ring.Level(), alarm.Get().Sound())...)
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "alarm_prefs")
	fmt.Fprintf(w, `<div class="row">
	 <div><label for="snooze">%s</label><input id="snooze" name="snooze" type="number" min="%d" max="%d" value="%d"></div>
	 <div><label for="ringvol">%s</label><input id="ringvol" name="ringvol" type="number" min="0" max="%d" value="%d"></div></div>`,
		tr("web_alarms_snooze_length"), config.MinSnoozeMinutes, config.MaxSnoozeMinutes, c.Alarms.Snooze(),
		trf("web_alarms_ring_volume_0_to_d", config.VolumeSteps), config.VolumeSteps, ring.Level())
	fmt.Fprintf(w, `<div class="row"><div><label for="ringfor">%s</label><input id="ringfor" name="ringfor" type="number" min="%d" max="%d" value="%d"></div></div>`,
		tr("web_alarms_ring_length"), config.MinRingMinutes, config.MaxRingMinutes, int(c.Alarms.RingFor()/time.Minute))
	fmt.Fprintf(w, `<div class="row"><div><label for="sound">%s</label><select id="sound" name="sound">`, tr("web_alarms_alarm_sound"))
	for _, s := range speaker.AlarmSounds() {
		fmt.Fprintf(w, `<option value="%s"%s>%s</option>`, html.EscapeString(s), selected(s == alarm.Get().Sound()), html.EscapeString(opt(s)))
	}
	fmt.Fprintf(w, `</select></div><div><label for="say">%s</label><select id="say" name="say">`, tr("web_alarms_said_as_it_rings"))
	for _, v := range config.AlarmSays() {
		fmt.Fprintf(w, `<option value="%s"%s>%s</option>`, html.EscapeString(string(v)), selected(v == alarm.Get().Say()), html.EscapeString(opt(v.Label())))
	}
	fmt.Fprintf(w, `</select></div></div><div class="row"><div><label for="rise">%s</label><select id="rise" name="rise">`, tr("web_alarms_gets_louder"))
	for _, v := range config.AlarmRises() {
		fmt.Fprintf(w, `<option value="%s"%s>%s</option>`, html.EscapeString(string(v)), selected(v == alarm.Get().Rise()), html.EscapeString(opt(v.Label())))
	}
	fmt.Fprintf(w, `</select></div><div><label for="sunrise">%s</label><select id="sunrise" name="sunrise">`, tr("web_alarms_wake_light_default"))
	fmt.Fprintf(w, `<option value="0"%s>%s</option>`, selected(c.Alarms.SunriseMinutes <= 0), tr("web_off"))
	for _, m := range wakeLights {
		fmt.Fprintf(w, `<option value="%d"%s>%s</option>`, m, selected(c.Alarms.SunriseMinutes == m), trf("web_alarms_d_minutes_before", m))
	}
	fmt.Fprintf(w, `</select></div></div>
	 <p class="note">%s</p>`, tr("web_alarms_prefs_note"))
	alsoOnRow(w, token, "alarm_prefs")
	fmt.Fprintf(w, `<div class="btns"><button type="submit">%s</button></div></form>`, tr("web_save"))
	sectionClose(w)
}

// alarmPrefsSummary is the line on the shut card: the snooze, the ring volume and the sound.
func alarmPrefsSummary(snooze, ringVolume int, sound string) []string {
	out := []string{trf("web_alarms_snooze_d_min", snooze), trf("web_alarms_ring_volume_d", ringVolume)}
	if sound != "" {
		out = append(out, sound)
	}
	return out
}

// whenFields are an alarm's time and words.
func whenFields(w http.ResponseWriter, id, at, label string, remind bool) {
	words := tr("web_alarms_words_optional")
	if remind {
		words = tr("web_alarms_words_said_aloud")
	}
	fmt.Fprintf(w, `<div class="row"><div><label for="t%s">%s</label><input id="t%s" name="at" type="time" required value="%s"></div>
	 <div><label for="l%s">%s</label><input id="l%s" name="label" value="%s" maxlength="80" autocomplete="off"></div></div>`,
		id, tr("web_alarms_time"), id, at, id, words, id, html.EscapeString(label))
}

func daysField(w http.ResponseWriter, days uint8) {
	fmt.Fprintf(w, `<label>%s</label><div class="days">`, tr("web_alarms_repeat"))
	for i := range 7 {
		// The day's short name in the page's language: January 2, 2000 was a Sunday, the first bit.
		d := locale.ShortWeekday(time.Date(2000, 1, 2+i, 12, 0, 0, 0, time.UTC), pageLang())
		checked := ""
		if days&(1<<i) != 0 {
			checked = " checked"
		}
		fmt.Fprintf(w, `<label><input type="checkbox" name="day" value="%d"%s>%s</label>`, i, checked, d)
	}
	fmt.Fprint(w, `</div>`)
}

func ringOnField(w http.ResponseWriter, id, value string) {
	fmt.Fprintf(w, `<label for="%s">%s</label>
	 <input id="%s" name="ring_on" value="%s" autocomplete="off" placeholder="%s">`,
		id, tr("web_alarms_also_on"), id, html.EscapeString(value), trAttr("web_alarms_ring_on_placeholder"))
}

func sunriseField(w http.ResponseWriter, id string, cur int) {
	fmt.Fprintf(w, `<label for="%s">%s</label><select id="%s" name="alarm_sunrise">`, id, tr("web_alarms_wake_with_light"), id)
	def := tr("web_alarms_state_off")
	if m := config.Get().Alarms.SunriseMinutes; m > 0 {
		def = trf("web_alarms_d_min", m)
	}
	fmt.Fprintf(w, `<option value="0"%s>%s</option>`, selected(cur == 0), trf("web_alarms_same_as_default_s", def))
	fmt.Fprintf(w, `<option value="%d"%s>%s</option>`, config.SunriseOff, selected(cur < 0), tr("web_off"))
	for _, m := range wakeLights {
		fmt.Fprintf(w, `<option value="%d"%s>%s</option>`, m, selected(cur == m), trf("web_alarms_d_minutes_before", m))
	}
	fmt.Fprint(w, `</select>`)
}

// lightOnlyField is an alarm's Light only box (#164).
func lightOnlyField(w http.ResponseWriter, cur bool) {
	checked := ""
	if cur {
		checked = " checked"
	}
	fmt.Fprintf(w, `<p><label><input type="checkbox" name="light_only" value="yes" style="width:auto"%s> %s</label></p>`,
		checked, tr("web_alarms_light_only_label"))
}

// wakeField is an alarm's Wake with list (#651): the alarm sound, or music in its place, from choices
// (alarm.WakeChoices).
func wakeField(w http.ResponseWriter, id string, cur config.WakeWith, choices []config.WakeWith) {
	fmt.Fprintf(w, `<label for="%s">%s</label><select id="%s" name="wake">`, id, tr("web_alarms_wake_with_label"), id)
	fmt.Fprintf(w, `<option value=""%s>%s</option>`, selected(!cur.Music()), tr("web_alarms_alarm_sound"))
	if cur.Music() && !slices.Contains(choices, cur) {
		choices = append(slices.Clone(choices), cur)
	}
	for _, c := range choices {
		what := tr("web_alarms_radio")
		if c.Kind == config.WakeMusic {
			what = "Music Assistant"
		}
		fmt.Fprintf(w, `<option value="%s"%s>%s: %s</option>`, html.EscapeString(wakeValue(c)), selected(c == cur), what, html.EscapeString(c.Name))
	}
	fmt.Fprint(w, `</select>`)
}

// wakeValue is a Wake with choice as the list sends it.
func wakeValue(c config.WakeWith) string {
	return url.Values{"kind": {c.Kind}, "name": {c.Name}, "uri": {c.URI}}.Encode()
}

// wakeOf is the Wake with list as sent: the alarm sound for none, or for anything it cannot read.
func wakeOf(r *http.Request) config.WakeWith {
	v, err := url.ParseQuery(r.PostFormValue("wake"))
	if err != nil {
		return config.WakeWith{}
	}
	c := config.WakeWith{Kind: v.Get("kind"), Name: v.Get("name"), URI: v.Get("uri")}
	if !c.Music() {
		return config.WakeWith{}
	}
	return c
}

// lightOnlyOf is the Light only box as sent.
func lightOnlyOf(r *http.Request) bool { return r.PostFormValue("light_only") == "yes" }

// alarmSave takes this tab's forms, and reports whether what was one of them.
func alarmSave(r *http.Request, what string, problem *string) bool {
	switch what {
	case "alarm_add":
		*problem = addFromPage(r)
	case "alarm_edit":
		*problem = editFromPage(r)
	case "timer_cancel":
		if !timer.Get().Cancel(r.PostFormValue("id")) {
			*problem = tr("web_alarms_timer_gone")
		}
	case "snoozes_cancel":
		alarm.Get().CancelSnoozes()
	case "alarm_prefs":
		*problem = prefsFromPage(r)
	default:
		return false
	}
	return true
}

func addFromPage(r *http.Request) string {
	kind := r.PostFormValue("kind")
	at, in := strings.TrimSpace(r.PostFormValue("at")), strings.TrimSpace(r.PostFormValue("in"))
	label := strings.TrimSpace(r.PostFormValue("label"))
	days := daysOf(r)
	switch kind {
	case "timer":
		if in == "" {
			return tr("web_alarms_timer_needs_length")
		}
		d, err := timer.ParseDuration(in)
		if err != nil {
			return err.Error()
		}
		timer.Get().Start(cmpOr(label, "Timer"), d)
		slog.Info("setup page: a timer was set", "for", d)
	case "reminder":
		when := at
		if in != "" {
			when = "in " + in
		}
		if when == "" {
			return tr("web_alarms_reminder_needs_time")
		}
		hour, minute, fromNow, err := alarm.ReminderTime(when, time.Now())
		if err != nil {
			return err.Error()
		}
		if fromNow && days != config.DaysOnce {
			return tr("web_alarms_from_now_once")
		}
		if _, err := alarm.Get().SetReminder(hour, minute, days, label, names(r.PostFormValue("ring_on"))); err != nil {
			return err.Error()
		}
		slog.Info("setup page: a reminder was set")
	default:
		hour, minute, err := clockOf(at, tr("web_alarms_alarm_needs_time"))
		if err != nil {
			return err.Error()
		}
		al, err := alarm.Get().Set(hour, minute, days, label)
		if err != nil {
			return err.Error()
		}
		if s, only, wake := sunriseOf(r), lightOnlyOf(r), wakeOf(r); s != al.Sunrise || only != al.LightOnly || wake != al.Wake {
			al.Sunrise, al.LightOnly, al.Wake = s, only, wake
			if err := alarm.Get().Put(al); err != nil {
				return err.Error()
			}
		}
		slog.Info("setup page: an alarm was set")
	}
	return ""
}

func editFromPage(r *http.Request) string {
	id := r.PostFormValue("id")
	var al config.Alarm
	found := false
	for _, a := range config.Get().Alarms.List {
		if a.ID == id {
			al, found = a, true
		}
	}
	if !found {
		return tr("web_alarms_alarm_gone")
	}
	switch r.PostFormValue("act") {
	case "delete":
		if err := alarm.Get().Delete(id); err != nil {
			return err.Error()
		}
		slog.Info("setup page: an alarm was deleted")
		return ""
	case "toggle":
		// What the button said, not the opposite of now: a one-off may have rung since the page was opened.
		on := r.PostFormValue("turn") == "on"
		if err := alarm.Get().Update(id, func(a *config.Alarm) { a.On = on }); err != nil {
			return err.Error()
		}
		return ""
	default:
		hour, minute, err := clockOf(r.PostFormValue("at"), tr("web_alarms_needs_time_box"))
		if err != nil {
			return err.Error()
		}
		al.Hour, al.Minute, al.Days = hour, minute, daysOf(r)
		al.Label = strings.TrimSpace(r.PostFormValue("label"))
		if al.Remind {
			if al.Label == "" {
				return tr("web_alarms_reminder_needs_words")
			}
			al.RingOn = names(r.PostFormValue("ring_on"))
			al.LightOnly = false // a reminder is said, never a light alone
		} else {
			al.Sunrise = sunriseOf(r)
			if !al.Silent {
				al.LightOnly = lightOnlyOf(r)
				al.Wake = wakeOf(r)
			}
		}
		al.On = true
	}
	if err := alarm.Get().Put(al); err != nil {
		return err.Error()
	}
	return ""
}

// prefsFromPage keeps the form for every alarm whole or not at all. Every box is read and checked
// before any is kept: it used to keep the snooze, the ring volume and the sound and then refuse a
// later box, and the page said the save was refused when half of it had gone through.
func prefsFromPage(r *http.Request) string {
	snooze, err1 := strconv.Atoi(strings.TrimSpace(r.PostFormValue("snooze")))
	// A form without the box (one loaded before it existed) leaves the length as it is.
	ringFor, err4 := int(config.Get().Alarms.RingFor()/time.Minute), error(nil)
	if v := strings.TrimSpace(r.PostFormValue("ringfor")); v != "" {
		ringFor, err4 = strconv.Atoi(v)
	}
	vol, err2 := strconv.Atoi(strings.TrimSpace(r.PostFormValue("ringvol")))
	sunrise, err3 := strconv.Atoi(r.PostFormValue("sunrise"))
	sound := r.PostFormValue("sound")
	say, rise := config.AlarmSay(r.PostFormValue("say")), config.AlarmRise(r.PostFormValue("rise"))
	switch {
	case err1 != nil:
		return tr("web_alarms_snooze_not_number")
	case err4 != nil:
		return tr("web_alarms_ring_length_not_number")
	case err2 != nil:
		return trf("web_alarms_ring_volume_range_d", config.VolumeSteps)
	case err3 != nil, sunrise != 0 && !contains(wakeLights, sunrise):
		return tr("web_alarms_not_wake_light")
	case sound != alarm.Get().Sound() && !slices.Contains(speaker.AlarmSounds(), sound):
		return tr("web_alarms_not_alarm_sound")
	case say != alarm.Get().Say() && !slices.Contains(config.AlarmSays(), say):
		return tr("web_alarms_not_say_choice")
	case rise != alarm.Get().Rise() && !slices.Contains(config.AlarmRises(), rise):
		return tr("web_alarms_not_rise_choice")
	}
	// The one write that can fail goes first: a failure then has changed nothing, as the page says.
	if err := alarm.Get().SetSunriseDefault(sunrise); err != nil {
		return err.Error()
	}
	alarm.Get().SetSnooze(snooze)
	alarm.Get().SetRingMinutes(ringFor)
	alarm.Get().SetRingVolume(vol, false)
	if sound != alarm.Get().Sound() {
		alarm.Get().SetSound(sound, false)
	}
	if say != alarm.Get().Say() {
		alarm.Get().SetSay(say)
	}
	if rise != alarm.Get().Rise() {
		alarm.Get().SetRise(rise)
	}
	return ""
}

// clockOf reads a time box's "15:04". empty is what to say for a box left empty, which names the box:
// the add drawer's is At, and an alarm's own is Time.
func clockOf(s, empty string) (hour, minute int, err error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, 0, errors.New(empty)
	}
	t, err := time.Parse("15:04", s)
	if err != nil {
		return 0, 0, errors.New(trf("web_alarms_time_not_read_q", s))
	}
	return t.Hour(), t.Minute(), nil
}

func daysOf(r *http.Request) uint8 {
	var days uint8
	for _, v := range r.PostForm["day"] {
		if i, err := strconv.Atoi(v); err == nil && i >= 0 && i < 7 {
			days |= 1 << i
		}
	}
	return days
}

func sunriseOf(r *http.Request) int {
	n, err := strconv.Atoi(r.PostFormValue("alarm_sunrise"))
	if err != nil || (n != config.SunriseOff && n != 0 && !contains(wakeLights, n)) {
		return 0
	}
	return n
}

func names(s string) []string {
	var out []string
	for _, n := range strings.Split(s, ",") {
		if n = strings.TrimSpace(n); n != "" {
			out = append(out, n)
		}
	}
	return out
}

func contains(list []int, v int) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// clockTime is a time of day in the device's own clock format.
func clockTime(hour, minute int) string {
	t := time.Date(2000, 1, 1, hour, minute, 0, 0, time.UTC)
	if config.Get().Screen.Clock24 {
		return t.Format("15:04")
	}
	return strings.ToLower(t.Format("3:04 PM"))
}

func clockText(t time.Time) string { return clockTime(t.Hour(), t.Minute()) }

func timeLeft(d time.Duration) string {
	d = d.Round(time.Second)
	if d >= time.Hour {
		return fmt.Sprintf("%d:%02d:%02d", int(d/time.Hour), int(d/time.Minute)%60, int(d/time.Second)%60)
	}
	return fmt.Sprintf("%d:%02d", int(d/time.Minute), int(d/time.Second)%60)
}

func labelSuffix(s string) string {
	if s == "" {
		return ""
	}
	return " · " + html.EscapeString(s)
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
