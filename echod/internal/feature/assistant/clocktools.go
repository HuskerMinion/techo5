package assistant

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/alarm"
	"github.com/HuskerMinion/techo5/echod/internal/feature/timer"
	"github.com/HuskerMinion/techo5/echod/internal/lib/llm"
)

// Timers to pause and resume, and alarms to switch on and off, which the other timer and alarm tools
// (deviceTools) leave out.

// controlTimers is pause_timer and resume_timer: the timer with this label, or every one of the device's
// own for an empty label, through do. running is the state the timers must be in for do to apply
// (pausing takes a running one, resuming a paused one); it reports how many changed and how many were
// already as asked. As with cancelTimers, a silent timer, which an automation ends, is left alone, and
// so is one set through Home Assistant, which keeps it. "Pause the timer" with one set means that one.
func controlTimers(list []timer.Countdown, label string, running bool, do func(id string) error) (changed, already int, err error) {
	label = strings.ToLower(label)
	var own, chosen []timer.Countdown
	for _, t := range list {
		if t.Local && !t.Silent {
			own = append(own, t)
		}
	}
	for _, t := range own {
		if label == "" || strings.ToLower(t.Name) == label {
			chosen = append(chosen, t)
		}
	}
	if len(chosen) == 0 && len(own) == 1 {
		chosen = own
	}
	for _, t := range chosen {
		if t.Active != running {
			already++
			continue
		}
		if err := do(t.ID); err != nil {
			return changed, already, err
		}
		changed++
	}
	return changed, already, nil
}

// timerControl is a tool that pauses or resumes timers.
func timerControl(name, description, done, state string, running bool, do func(*timer.Timers, string) error) tool {
	return tool{llm.Tool{Name: name, Description: description,
		Parameters: object(map[string]any{"label": str("The timer's label; empty for all of them.")})},
		func(a map[string]any) (string, error) {
			t := timer.Get()
			changed, already, err := controlTimers(t.List(time.Now()), argString(a, "label"), running,
				func(id string) error { return do(t, id) })
			switch {
			case err != nil:
				return "", err
			case changed == 1:
				return "one timer " + done, nil
			case changed > 1:
				return fmt.Sprintf("%d timers %s", changed, done), nil
			case already > 0:
				return "the timer is already " + state, nil
			}
			return "no timer matched, and none was changed", nil
		}}
}

func timerControlTools() []tool {
	return []tool{
		timerControl("pause_timer", "Pause a running timer on this device: the one with this label, or all of them. It keeps what is left until it is resumed.",
			"was paused", "paused", true, (*timer.Timers).Pause),
		timerControl("resume_timer", "Start a paused timer on this device running again: the one with this label, or all of them.",
			"is running again", "running", false, (*timer.Timers).Resume),
	}
}

// findAlarms is the alarms that a time (HH:MM, 24-hour) and a label point at, which both are optional:
// delete_alarm and turn_alarm read them the same way. With neither, a lone alarm is the one meant.
func findAlarms(a map[string]any) ([]config.Alarm, error) {
	list := config.Get().Alarms.List
	label := strings.ToLower(argString(a, "label"))
	var h, m int
	byTime := argString(a, "time") != ""
	if byTime {
		var err error
		if h, m, err = clock(argString(a, "time")); err != nil {
			return nil, err
		}
	}
	var found []config.Alarm
	for _, al := range list {
		if byTime && (al.Hour != h || al.Minute != m) {
			continue
		}
		if label != "" && strings.ToLower(al.Label) != label {
			continue
		}
		found = append(found, al)
	}
	if !byTime && label == "" && len(list) == 1 {
		found = list
	}
	return found, nil
}

// nextRing is when an alarm set on the device rings next, and false if it never will: a one-off whose day
// has gone, or one that is off.
func nextRing(al config.Alarm, now time.Time) (time.Time, bool) {
	if !al.On {
		return time.Time{}, false
	}
	if al.Date != "" && al.Days&config.DaysEvery == 0 {
		day, err := time.ParseInLocation(config.DateLayout, al.Date, now.Location())
		if err != nil {
			return time.Time{}, false
		}
		at := time.Date(day.Year(), day.Month(), day.Day(), al.Hour, al.Minute, 0, 0, now.Location())
		if !at.After(now) {
			return time.Time{}, false
		}
		return at, true
	}
	for d := 0; d <= 7; d++ {
		day := now.AddDate(0, 0, d)
		at := time.Date(day.Year(), day.Month(), day.Day(), al.Hour, al.Minute, 0, 0, now.Location())
		if !at.After(now) {
			continue
		}
		if days := al.Days & config.DaysEvery; days == 0 || days&(1<<uint(at.Weekday())) != 0 {
			return at, true
		}
	}
	return time.Time{}, false
}

// ringsWhen says when an alarm rings next, as it is said aloud: "today at 07:30", "tomorrow at 07:30" or
// "on Friday 11 December at 07:30". The model repeats it, so a wrong day is caught by the person.
func ringsWhen(at, now time.Time) string {
	clockText := at.Format("15:04")
	y, m, d := now.Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, now.Location())
	switch days := int(math.Round(time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, now.Location()).Sub(today).Hours() / 24)); {
	case days <= 0:
		return "today at " + clockText
	case days == 1:
		return "tomorrow at " + clockText
	}
	return "on " + at.Format("Monday 2 January") + " at " + clockText
}

// alarmDate is the day a one-off alarm is set for, from the days and the date a model gave: "tomorrow" and
// a date make the alarm that day's, and "once", "today" or nothing make it the next time its hour comes
// round. A date goes with a one-off alone.
func alarmDate(days, date string, now time.Time) (string, string, error) {
	day := strings.ToLower(strings.TrimSpace(date))
	switch strings.ToLower(strings.TrimSpace(days)) {
	case "today":
		days = "once"
	case "tomorrow":
		days = "once"
		if day == "" {
			day = "tomorrow"
		}
	}
	if day == "" {
		return days, "", nil
	}
	if d := strings.ToLower(strings.TrimSpace(days)); d != "" && d != "once" {
		return "", "", errors.New("a date goes with a one-time alarm: leave days as once, or give days without a date")
	}
	iso, err := dayOf(day, now)
	if err != nil {
		return "", "", err
	}
	return "once", iso, nil
}

func argBool(args map[string]any, k string) (bool, bool) {
	switch v := args[k].(type) {
	case bool:
		return v, true
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "true", "yes", "on":
			return true, true
		case "false", "no", "off":
			return false, true
		}
	}
	return false, false
}

// turnAlarm is turn_alarm: an alarm switched on or off without being deleted.
func turnAlarm() tool {
	return tool{llm.Tool{Name: "turn_alarm", Description: "Turn an alarm on or off without deleting it, found by its time or label. Use list_alarms first when unsure.",
		Parameters: object(map[string]any{
			"on":    map[string]any{"type": "boolean", "description": "true to turn it on, false to turn it off."},
			"time":  str("Its time of day, 24-hour, as HH:MM; empty to go by the label."),
			"label": str("Its label; empty to go by the time."),
		}, "on")},
		func(a map[string]any) (string, error) {
			on, ok := argBool(a, "on")
			if !ok {
				return "", errors.New("on is true or false")
			}
			found, err := findAlarms(a)
			if err != nil {
				return "", err
			}
			switch len(found) {
			case 0:
				return "no alarm matched; nothing was changed", nil
			case 1:
			default:
				return fmt.Sprintf("%d alarms matched; ask which one, nothing was changed", len(found)), nil
			}
			al := found[0]
			if al.Remind {
				return "", errors.New("that is a reminder, which is not turned off; delete it instead")
			}
			al.On = on
			if on {
				// SetOn turns on the alarm that has these very times, and the alarms with it if all were off.
				var err error
				if al, err = alarm.Get().SetOn(al.Hour, al.Minute, al.Days, al.Label, al.Date); err != nil {
					return "", err
				}
			} else if err := alarm.Get().Put(al); err != nil {
				return "", err
			}
			if !on {
				return fmt.Sprintf("turned the %02d:%02d alarm off", al.Hour, al.Minute), nil
			}
			if at, ok := nextRing(al, time.Now()); ok {
				return fmt.Sprintf("turned the %02d:%02d alarm on; it rings %s", al.Hour, al.Minute, ringsWhen(at, time.Now())), nil
			}
			return fmt.Sprintf("turned the %02d:%02d alarm on, but its day has gone, so it will not ring", al.Hour, al.Minute), nil
		}}
}
