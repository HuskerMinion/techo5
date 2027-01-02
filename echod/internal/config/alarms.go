package config

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
)

// Alarms are the device's own alarms, and the Home Assistant helpers it follows as alarms.
type Alarms struct {
	List []Alarm `json:"list,omitempty"`

	// Follow is Home Assistant helpers to ring at: an input_datetime, optionally with an entity
	// whose "on" state arms it, written "input_datetime.wake=input_boolean.wake_on".
	Follow []string `json:"follow,omitempty"`

	// SnoozeMinutes is how long Snooze puts an alarm off.
	SnoozeMinutes int `json:"snooze_minutes,omitempty"`

	// RingMinutes is how long an alarm rings before it stops by itself (#977); nothing is
	// DefaultRingMinutes, which is what every alarm rang for before it could be set. Alarms only:
	// timers and other rings keep their own lengths.
	RingMinutes int `json:"ring_minutes,omitempty"`

	// AllOff turns every alarm off at once and leaves each one's own switch as it is, for a trip
	// (D#350): none of them rings, the ones followed in Home Assistant included, and turning them back
	// on brings back the ones that were on. Reminders still go off.
	AllOff bool `json:"all_off,omitempty"`

	// Snoozed is the alarms put off and not yet rung, as absolute times. A snooze used to live only
	// in memory, so a restart between pressing Snooze and the alarm coming back lost it silently —
	// and somebody who pressed Snooze has been told the alarm is coming back.
	//
	// An absolute time rather than a remaining duration, so it survives the device being off as well
	// as the process restarting, and means the same thing whatever the clock did in between.
	Snoozed []Snooze `json:"snoozed,omitempty"`

	// Skipped is the occurrences left out, by alarm and moment. One alarm's next time is then the one
	// after it, while its On and Days stay as they are: a recurring alarm is left out once, not turned
	// off or moved. Written when one is left out, never on a tick, and only trusted once on disk.
	Skipped []Skip `json:"skipped,omitempty"`

	// Held is the alarm the wake light is held at full for, after a ring with a wake light ended
	// inside that alarm's window (#161), so a restart in between keeps the light up as a snooze keeps
	// it. Nothing for none.
	Held *Held `json:"held,omitempty"`

	// HeldDark is the screen turned off by somebody while the wake light was held at full, kept so a
	// restart does not light the panel again under the same light: the moment that light waits for.
	// Zero for none; it goes when the light it was turned off under is over.
	HeldDark time.Time `json:"held_dark,omitzero"`

	// Sound is what an alarm rings with, by name; empty is the first of the speaker's alarm sounds.
	Sound string `json:"sound,omitempty"`

	// Say is what an alarm says as it starts ringing: its words (the default), the time and its words,
	// or nothing.
	Say AlarmSay `json:"say,omitempty"`

	// Rise is how long an alarm takes to come up from quiet to its ring volume (#284); empty rings at
	// full from the first chime, as alarms always have.
	Rise AlarmRise `json:"rise,omitempty"`

	// SunriseMinutes is how long before an alarm the screen starts to light, nothing for not at all:
	// the default, for alarms that do not choose their own (Alarm.Sunrise) and for the Home Assistant
	// helpers followed as alarms. The light comes up from almost nothing to the brightness the screen
	// is set to, so the room is lit before the sound starts.
	SunriseMinutes int `json:"sunrise_minutes,omitempty"`

	// SunriseFace draws the sun with a face on it, which is a matter of taste rather than of waking up.
	SunriseFace bool `json:"sunrise_face,omitempty"`

	// RingVolume is how loud alarms and timers ring, in the media volume's steps, and nothing else
	// follows it. A ring used to go out at the media volume, so music left muted or turned right down
	// made an alarm silent without anybody having chosen that. Zero is allowed and is silent: then
	// somebody did choose it, and the screen says so.
	//
	// Unset until the device first runs with it; see Ring.
	RingVolume *int `json:"ring_volume,omitempty"`
}

// Alarm is one alarm set on the device.
type Alarm struct {
	ID     string `json:"id"`
	Hour   int    `json:"hour"`
	Minute int    `json:"minute"`
	// Days is which weekdays it repeats on, bit 0 Sunday through bit 6 Saturday; none means once.
	Days  uint8  `json:"days,omitempty"`
	Label string `json:"label,omitempty"`
	On    bool   `json:"on"`

	// Remind makes it a reminder rather than an alarm: its label is said once and left on the screen,
	// instead of a ring that goes on until somebody stops it.
	Remind bool `json:"remind,omitempty"`

	// RingOn is the other devices a reminder goes to, by name, or RingEverywhere for all of them. It
	// always goes off here as well.
	RingOn []string `json:"ring_on,omitempty"`

	// Sunrise is this alarm's wake light, in minutes before it rings. Nothing follows the device's
	// default (Alarms.SunriseMinutes), which is what every alarm had before each could choose;
	// SunriseOff is none for this alarm whatever the default says.
	Sunrise int `json:"sunrise,omitempty"`

	// Date is the day a one-off goes off, as DateLayout in the device's own time zone. Without one, a
	// one-off goes off the next time the clock reaches Hour:Minute. Ignored for an alarm that repeats.
	Date string `json:"date,omitempty"`

	// Silent makes no sound and shows no ring: it only tells Home Assistant (feature/alarm's Event),
	// for an alarm that is an automation's wake-up call rather than the device's.
	Silent bool `json:"silent,omitempty"`

	// LightOnly makes it a wake light and no more (#164): the light comes up before it as for any
	// alarm, and at its time there is no sound and nothing to stop; the night ends instead, so the
	// screen is back as by day until the night's next start. It always has a light (SunriseFor).
	LightOnly bool `json:"light_only,omitempty"`

	// Wake is music it wakes somebody with in place of the alarm sound (#651): a radio station or a
	// Music Assistant favorite. None is the alarm sound, which is what every alarm had before. Only an
	// alarm that rings uses it (Waking).
	Wake WakeWith `json:"wake_with,omitzero"`
}

// WakeWith is music an alarm wakes somebody with.
type WakeWith struct {
	// Kind is WakeRadio or WakeMusic; empty is the alarm sound.
	Kind string `json:"kind,omitempty"`
	// Name is the station's or the favorite's name, as the lists show it.
	Name string `json:"name,omitempty"`
	// URI is a station's stream when the device plays it itself, or a favorite's Music Assistant URI.
	// A Radio favorite Home Assistant plays has none: it is asked for by name.
	URI string `json:"uri,omitempty"`
}

// The kinds of music an alarm wakes with.
const (
	WakeRadio = "radio"
	WakeMusic = "music_assistant"
)

// Music is whether w is music rather than the alarm sound.
func (w WakeWith) Music() bool { return (w.Kind == WakeRadio || w.Kind == WakeMusic) && w.Name != "" }

// String is w as Home Assistant reads and writes it: "alarm_sound", "radio: <name>" or
// "music_assistant: <name>".
func (w WakeWith) String() string {
	if !w.Music() {
		return "alarm_sound"
	}
	return w.Kind + ": " + w.Name
}

// Waking is what an alarm wakes somebody with: its Wake, or nothing (the alarm sound) for one that
// does not ring at all, a reminder, a silent alarm or a light-only one.
func (a Alarm) Waking() WakeWith {
	if a.Remind || a.Silent || a.LightOnly || !a.Wake.Music() {
		return WakeWith{}
	}
	return a.Wake
}

// DateLayout is how an alarm's date is written.
const DateLayout = "2006-01-02"

// OnDate is the moment a dated one-off goes off, in the device's own time zone, and false for an
// alarm with no date or one that repeats.
func (a Alarm) OnDate() (time.Time, bool) {
	if a.Date == "" || a.Days != DaysOnce {
		return time.Time{}, false
	}
	d, err := time.ParseInLocation(DateLayout, a.Date, time.Local)
	if err != nil {
		return time.Time{}, false
	}
	return time.Date(d.Year(), d.Month(), d.Day(), a.Hour, a.Minute, 0, 0, time.Local), true
}

// When is how an alarm's days read on a screen: its date for a dated one-off, as "Tue, Sep 29", and
// DaysLabel otherwise.
func (a Alarm) When() string {
	if t, ok := a.OnDate(); ok {
		return t.Format("Mon, Jan 2")
	}
	return DaysLabel(a.Days)
}

// RingEverywhere in RingOn sends a reminder to every device in the house.
const RingEverywhere = "everywhere"

// SunriseOff in Alarm.Sunrise turns an alarm's wake light off.
const SunriseOff = -1

// SunriseFor is how many minutes of light come before al, nothing for none. A reminder has none: it
// is not somebody waking up, and a room lit for twenty minutes before "take the medication" at two
// in the afternoon is the bug this replaced.
func (a Alarms) SunriseFor(al Alarm) int {
	switch {
	case al.Remind || al.Silent:
		// A reminder is said, and a silent alarm is Home Assistant's: neither brings up the light.
		return 0
	case al.Sunrise > 0:
		return al.Sunrise
	case al.LightOnly:
		// The light is all a light-only alarm is, so it has one even where the default is none or the
		// alarm's own light was turned off.
		if a.SunriseMinutes > 0 {
			return a.SunriseMinutes
		}
		return LightOnlyMinutes
	case al.Sunrise < 0:
		return 0
	}
	return max(a.SunriseMinutes, 0)
}

// LightOnlyMinutes is a light-only alarm's light where nothing else says how long.
const LightOnlyMinutes = 30

// Snooze is one alarm put off until At. Key is the alarm it came from, so a snooze that fires can be
// told apart from the alarm's own next time.
type Snooze struct {
	Key   string    `json:"key"`
	Label string    `json:"label,omitempty"`
	At    time.Time `json:"at"`
	// Lit is a snooze of an alarm that had a wake light, which stays on at full until it rings again.
	Lit bool `json:"lit,omitempty"`
}

// Held is the alarm the wake light waits for at full: Key is the alarm, At the moment it rings.
type Held struct {
	Key string    `json:"key"`
	At  time.Time `json:"at"`
}

// Skip is one occurrence left out: the ID of the alarm it belongs to, and the moment it would have
// rung. The moment is exact, so it leaves out that occurrence alone and the alarm's next one is its
// usual one.
type Skip struct {
	ID string    `json:"id"`
	At time.Time `json:"at"`
}

const (
	DefaultSnoozeMinutes = 9
	MinSnoozeMinutes     = 1
	MaxSnoozeMinutes     = 30
)

// The limits of how long an alarm rings, in minutes.
const (
	DefaultRingMinutes = 15
	MinRingMinutes     = 5
	MaxRingMinutes     = 60
)

// RingFor is how long an alarm rings before it stops by itself, with the default for a device that
// never set one and a stored value held to the limits.
func (a Alarms) RingFor() time.Duration {
	n := a.RingMinutes
	if n <= 0 {
		n = DefaultRingMinutes
	}
	return time.Duration(min(max(n, MinRingMinutes), MaxRingMinutes)) * time.Minute
}

// Snooze is the snooze length, with the default for a device that never set one.
func (a Alarms) Snooze() int {
	if a.SnoozeMinutes <= 0 {
		return DefaultSnoozeMinutes
	}
	return a.SnoozeMinutes
}

// Ring is how loud alarms and timers ring. Unset, it starts from the media volume the device is at
// now, so nobody's alarm gets louder or quieter by itself when this setting arrives - unless that
// volume is zero, which would carry exactly the silent alarm this exists to prevent, and then it is
// the default volume instead.
func (a Alarms) Ring(media int) int {
	if a.RingVolume != nil {
		return *a.RingVolume
	}
	if media <= 0 {
		return DefaultVolume
	}
	return min(media, VolumeSteps)
}

// Named sets of days.
const (
	DaysOnce     uint8 = 0
	DaysEvery    uint8 = 0x7f
	DaysWeekdays uint8 = 0x3e
	DaysWeekends uint8 = 0x41
)

var dayNames = [7]string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}

// ParseDays reads "daily", "weekdays", "weekends", "once" or a list such as "mon,wed,fri" or
// "Mo,We,Fr".
func ParseDays(s string) (uint8, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	switch s {
	case "", "once":
		return DaysOnce, nil
	case "daily", "every day", "everyday":
		return DaysEvery, nil
	case "weekdays":
		return DaysWeekdays, nil
	case "weekends":
		return DaysWeekends, nil
	}
	var days uint8
	for _, part := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' }) {
		// A period or semicolon a sentence left behind it ("Mon, Wed, Fri.") is not part of the name.
		part = strings.TrimRight(part, ".;")
		if part == "" {
			continue
		}
		// A name and its longer forms ("tue", "tues", "tuesday"), or its first two letters ("tu"), which
		// are enough to tell the seven apart: Home Assistant's own day lists are written that way (#38).
		i := slices.IndexFunc(dayNames[:], func(d string) bool {
			return strings.HasPrefix(part, d) || (len(part) == 2 && strings.HasPrefix(d, part))
		})
		// Letters only: "mon-fri" is not Monday, and a range is not something this reads.
		if strings.ContainsFunc(part, func(r rune) bool { return !unicode.IsLetter(r) }) {
			i = -1
		}
		if i < 0 {
			return 0, fmt.Errorf("alarms: %q is not a day", part)
		}
		days |= 1 << i
	}
	return days, nil
}

// DayNames is a set of days as their short names ("sun".."sat"), in the week's order; none for an alarm
// that rings once.
func DayNames(days uint8) []string {
	out := []string{}
	for i, d := range dayNames {
		if days&(1<<i) != 0 {
			out = append(out, d)
		}
	}
	return out
}

// DaysLabel is how a set of days reads on the screen.
func DaysLabel(days uint8) string {
	switch days & DaysEvery {
	case DaysOnce:
		return "once"
	case DaysEvery:
		return "every day"
	case DaysWeekdays:
		return "weekdays"
	case DaysWeekends:
		return "weekends"
	}
	var out []string
	for i, d := range dayNames {
		if days&(1<<i) != 0 {
			out = append(out, strings.ToUpper(d[:1])+d[1:])
		}
	}
	return strings.Join(out, " ")
}

type AlarmsWriter struct{ st *Store }

// Put adds an alarm, or replaces the one with its ID. When an existing alarm's time of day changes,
// any skipped occurrences for it are dropped, since they are stored by exact moment and no longer
// match.
func (w AlarmsWriter) Put(a Alarm) error {
	a.RingOn = slices.Clone(a.RingOn)
	// A date belongs to a one-off only: an alarm set to repeat keeps none, or setting it back to once
	// would bring back a day that was chosen for something else.
	if a.Days != DaysOnce {
		a.Date = ""
	}
	// A dated one-off turned back on after its day has gone by is a plain one-off again: kept, its date
	// is a moment in the past, and the list would show it on while nothing could ever ring it.
	if at, ok := a.OnDate(); ok && a.On && !at.After(time.Now()) {
		a.Date = ""
	}
	return w.st.Update(func(c *Config) {
		if i := slices.IndexFunc(c.Alarms.List, func(x Alarm) bool { return x.ID == a.ID }); i >= 0 {
			old := c.Alarms.List[i]
			c.Alarms.List[i] = a
			if old.Hour != a.Hour || old.Minute != a.Minute {
				c.Alarms.Skipped = slices.DeleteFunc(c.Alarms.Skipped, func(x Skip) bool { return x.ID == a.ID })
			}
			return
		}
		c.Alarms.List = append(c.Alarms.List, a)
	})
}

func (w AlarmsWriter) Delete(id string) error {
	return w.st.Update(func(c *Config) {
		c.Alarms.List = slices.DeleteFunc(c.Alarms.List, func(x Alarm) bool { return x.ID == id })
		// Its occurrence left out has no alarm to leave it out of now.
		c.Alarms.Skipped = slices.DeleteFunc(c.Alarms.Skipped, func(x Skip) bool { return x.ID == id })
	})
}

// ChangeStrict applies f to the alarms and writes the file only when f accepts the change and the
// file takes it. A change that could not be saved, or that f refused, is taken back whole, even when
// the file was never readable: unlike UpdateOrUndo there is no run-long exception, because what this
// is for is a promise — an occurrence somebody was told is left out — that must not be reported from
// memory alone.
func (w AlarmsWriter) ChangeStrict(f func(*Alarms) error) error {
	return w.st.UpdateChecked(func(c *Config) error { return f(&c.Alarms) })
}

// SnoozeMinutes sets the snooze length, held between MinSnoozeMinutes and MaxSnoozeMinutes.
func (w AlarmsWriter) SnoozeMinutes(n int) error {
	n = min(max(n, MinSnoozeMinutes), MaxSnoozeMinutes)
	return w.st.Update(func(c *Config) { c.Alarms.SnoozeMinutes = n })
}

// RingMinutes sets how long an alarm rings, held between MinRingMinutes and MaxRingMinutes.
func (w AlarmsWriter) RingMinutes(n int) error {
	n = min(max(n, MinRingMinutes), MaxRingMinutes)
	return w.st.Update(func(c *Config) { c.Alarms.RingMinutes = n })
}

// Snoozed replaces the list of alarms put off. It is written when one is made, fires or is dropped,
// and never on a tick: the whole config is marshalled and fsynced on every set.
func (w AlarmsWriter) Snoozed(list []Snooze) error {
	return w.st.Update(func(c *Config) { c.Alarms.Snoozed = slices.Clone(list) })
}

// Held sets the alarm the wake light is held for, nil for none. Like Snoozed, it is written when the
// hold begins or is let go, never on a tick.
func (w AlarmsWriter) Held(h *Held) error {
	if h != nil {
		c := *h
		h = &c
	}
	return w.st.Update(func(c *Config) { c.Alarms.Held = h })
}

// HeldDark sets the moment the screen stays off for the held wake light until, zero for none. Written
// when the screen is turned off under the light and when that light is over, never on a tick.
func (w AlarmsWriter) HeldDark(until time.Time) error {
	return w.st.Update(func(c *Config) { c.Alarms.HeldDark = until })
}

// SunriseMinutes sets how long before an alarm the screen starts to light; nothing for not at all.
func (w AlarmsWriter) SunriseMinutes(n int) error {
	return w.st.Update(func(c *Config) { c.Alarms.SunriseMinutes = n })
}

func (w AlarmsWriter) SunriseFace(on bool) error {
	return w.st.Update(func(c *Config) { c.Alarms.SunriseFace = on })
}

// AllOff turns every alarm off at once, or back on (Alarms.AllOff).
func (w AlarmsWriter) AllOff(off bool) error {
	return w.st.Update(func(c *Config) { c.Alarms.AllOff = off })
}

// Sound sets what alarms ring with, by name.
// RingVolume sets how loud alarms and timers ring, 0 to VolumeSteps.
func (w AlarmsWriter) RingVolume(n int) error {
	n = min(max(n, 0), VolumeSteps)
	return w.st.Update(func(c *Config) { c.Alarms.RingVolume = &n })
}

func (w AlarmsWriter) Sound(name string) error {
	return w.st.Update(func(c *Config) { c.Alarms.Sound = name })
}

// Say sets what an alarm says as it starts ringing.
func (w AlarmsWriter) Say(v AlarmSay) error {
	return w.st.Update(func(c *Config) { c.Alarms.Say = v })
}

// Rise sets how long an alarm takes to get up to its ring volume.
func (w AlarmsWriter) Rise(v AlarmRise) error {
	return w.st.Update(func(c *Config) { c.Alarms.Rise = v })
}

// AlarmRise is how long an alarm takes to come up from quiet to its ring volume.
type AlarmRise string

const (
	RiseNone AlarmRise = ""
	Rise30s  AlarmRise = "30s"
	Rise1m   AlarmRise = "1m"
	Rise2m   AlarmRise = "2m"
	Rise5m   AlarmRise = "5m"
)

// AlarmRises is the choice, for a select.
func AlarmRises() []AlarmRise { return []AlarmRise{RiseNone, Rise30s, Rise1m, Rise2m, Rise5m} }

// Duration is how long the rise takes; 0 for none, and for a value this version does not know.
func (v AlarmRise) Duration() time.Duration {
	switch v {
	case Rise30s:
		return 30 * time.Second
	case Rise1m:
		return time.Minute
	case Rise2m:
		return 2 * time.Minute
	case Rise5m:
		return 5 * time.Minute
	}
	return 0
}

func (v AlarmRise) Label() string {
	switch v {
	case Rise30s:
		return "Over 30 seconds"
	case Rise1m:
		return "Over 1 minute"
	case Rise2m:
		return "Over 2 minutes"
	case Rise5m:
		return "Over 5 minutes"
	}
	return "Full at once"
}

// AlarmSay is what an alarm says as it starts ringing.
type AlarmSay string

const (
	// SayWords is an alarm's own words, when it has some: what alarms have always said, so it is the
	// empty value and a device that never chose keeps it.
	SayWords AlarmSay = ""

	// SayTime is the time it rings at, then its words, so an alarm with none still says something.
	SayTime AlarmSay = "time"

	// SayNothing is the ring alone.
	SayNothing AlarmSay = "off"
)

// AlarmSays is the choice, for a select.
func AlarmSays() []AlarmSay { return []AlarmSay{SayWords, SayTime, SayNothing} }

func (v AlarmSay) Label() string {
	switch v {
	case SayTime:
		return "The time and its words"
	case SayNothing:
		return "Nothing"
	}
	return "Its words"
}

func (w AlarmsWriter) Follow(entities []string) error {
	return w.st.UpdateChecked(func(c *Config) error { c.Alarms.Follow = entities; return nil })
}
