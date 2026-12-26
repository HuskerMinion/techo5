//go:build spot

package display

import (
	"image/color"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/alarm"
)

// The Echo Spot says when the next alarm will ring (techo5-spot#23): under the red night clock's time, in a
// dimmer shade of its red, and by day on the Classic face, under the date and the weather. The other day
// faces fill the circle and have no line to give it. One setting is for both, on unless turned off.

// nightAlarmHere is whether this device offers the next alarm on its clock.
func nightAlarmHere() bool { return true }

// nightAlarmRow is the setting's place in the settings: by the screen's own rows, since it is for the day
// too, and not among the night clock's.
const nightAlarmRow = false

// nightAlarmName is the setting's name in Home Assistant: the Spot's is for the day clock too.
const nightAlarmName = "Clock shows the next alarm"

// nextAlarm is the alarm the clock says, or nil with the setting off. A reminder is not counted: it is said,
// not rung.
func nextAlarm(v alarm.View) *alarm.Upcoming {
	if config.Get().Screen.NoNightAlarm {
		return nil
	}
	return v.NextAlarm
}

// nightAlarmDrop is how far the line's baseline is under the AM or PM's, and nightAlarmMost the largest it
// is written: the circle narrows fast there, and footRoom fits a long line to it.
const (
	nightAlarmDrop = 50
	nightAlarmMost = 34
)

// dayAlarmMost is the largest the line is written on the day clock: the date's size.
// dayAlarmFoot is the lowest baseline the Classic face's last line may have.
const (
	dayAlarmMost = 24
	dayAlarmFoot = 404
)

// nightAlarm is the next alarm under the night clock, below the AM or PM at baseline, or in its place on a
// 24-hour clock, in three quarters of the figures' ink.
func (r *roundRenderer) nightAlarm(s roundScene, baseline int, ink color.RGBA) {
	line := nightAlarmText(s.nextAlarm, s.now, screenLang())
	if line == "" {
		return
	}
	if clockSuffix(s.now) != "" {
		baseline += nightAlarmDrop
	}
	r.centered(r.fitted(true, nightAlarmMost, line, footRoom(baseline)), line, baseline, lerp(ink, color.RGBA{A: 255}, 0.25))
}
