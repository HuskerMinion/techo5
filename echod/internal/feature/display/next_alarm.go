//go:build !dot

package display

import (
	"log/slog"
	"math"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/alarm"
	"github.com/HuskerMinion/techo5/echod/internal/lib/locale"
)

// The next alarm on the clock: the setting and the words, which an Echo Show 5's or Show 8's night clock
// (night_alarm.go) and the Echo Spot's day and night clocks (night_alarm_spot.go) share.

// nightAlarmSwitch is the Home Assistant switch for the setting.
func nightAlarmSwitch(d *Display) *esphome.Switch {
	s := &esphome.Switch{
		Base: esphome.Base{
			ObjectID: "screen_night_alarm",
			Name:     nightAlarmName,
			Icon:     "mdi:alarm",
			Category: esphome.CategoryConfig,
		},
	}
	s.OnCommand = d.setNightAlarm
	return s
}

// setNightAlarm saves the setting, tells Home Assistant and shows it at once.
func (d *Display) setNightAlarm(on bool) {
	if err := config.Set().Screen().NoNightAlarm(!on); err != nil {
		slog.Error("saving a setting failed", "setting", "screen_night_alarm", "err", err)
		on = !config.Get().Screen.NoNightAlarm
	} else {
		slog.Info("setting changed", "setting", "screen_night_alarm", "using", on)
	}
	if d.nightAlarmSw != nil {
		d.nightAlarmSw.Set(on)
	}
	d.wake()
}

// nightAlarmText is the next alarm as the night clock says it: "Alarm 7:30 AM" today or tomorrow,
// "Alarm Mon 7:30 AM" later in the week, and the date as well past it, as a one-off set for next month
// would be. A snoozed alarm is "Snoozed until", as on the day clock. Empty for no alarm.
func nightAlarmText(next *alarm.Upcoming, now time.Time, lang string) string {
	if next == nil || next.At.IsZero() {
		return ""
	}
	at := next.At.In(now.Location())
	words := locale.Alarm(lang, next.Snoozed)
	switch days := daysBetween(now, at); {
	case days <= 1:
	case days < 7:
		words += " " + locale.ShortWeekday(at, lang)
	default:
		words += " " + locale.ShortDate(at, lang)
	}
	return words + " " + clockText(at)
}

// daysBetween is how many calendar days from a's day to b's, by the dates, whatever the hours.
func daysBetween(a, b time.Time) int {
	da := time.Date(a.Year(), a.Month(), a.Day(), 12, 0, 0, 0, time.Local)
	db := time.Date(b.Year(), b.Month(), b.Day(), 12, 0, 0, 0, time.Local)
	return int(math.Round(db.Sub(da).Hours() / 24))
}
