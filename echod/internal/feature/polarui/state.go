package polarui

import (
	"math"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/alarm"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/feature/mute"
	"github.com/HuskerMinion/techo5/echod/internal/feature/timer"
	"github.com/HuskerMinion/techo5/echod/internal/lib/locale"
)

type timerRow struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Left   int    `json:"left"`
	Total  int    `json:"total"` // what it was set for, which the screen draws what is left against
	Active bool   `json:"active"`
	Local  bool   `json:"local"` // set on the device, so the screen may pause and resume it
}

// state is what is always on the screen's mind: the clock, the assistant, the sliders and timers.
type state struct {
	Type         string     `json:"type"`
	Lang         string     `json:"lang"`
	Boot         bool       `json:"boot"`
	Progress     float64    `json:"progress"`
	On           bool       `json:"screen_on"`
	Time         string     `json:"time"`
	Suffix       string     `json:"suffix"` // AM or PM on a 12-hour clock
	Date         string     `json:"date"`
	Phase        string     `json:"phase"`
	Heard        string     `json:"heard"`
	Reply        string     `json:"reply"`
	Failed       bool       `json:"failed"`
	Volume       float64    `json:"volume"`     // 0 to 1
	Brightness   float64    `json:"brightness"` // 0 to 1
	MicOn        bool       `json:"mic_on"`
	Timers       []timerRow `json:"timers"`
	SettingsOpen bool       `json:"settings_open"`
	// The next alarm that will ring, for the badge on the top of the clock: "" when none will.
	AlarmTime   string `json:"alarm_time"`
	AlarmDay    string `json:"alarm_day"` // "" for today, else Tomorrow or the weekday
	AlarmLabel  string `json:"alarm_label"`
	AlarmSnooze bool   `json:"alarm_snooze"`
}

// clockText is a time as the screen's clock writes it, with its AM or PM apart.
func clockText(t time.Time) (hours, suffix string) {
	c := config.Get().Screen
	if c.Clock24 {
		return t.Format("15:04"), ""
	}
	if c.NoAMPM {
		return t.Format("3:04"), ""
	}
	return t.Format("3:04"), t.Format("PM")
}

// timeOfDay is a time within a line of text.
func timeOfDay(t time.Time) string {
	hours, suffix := clockText(t)
	if suffix != "" {
		return hours + " " + suffix
	}
	return hours
}

// alarmDay is the day an alarm rings as the badge says it: nothing for today, then Tomorrow, then the
// weekday.
func alarmDay(at, now time.Time) string {
	y, m, d := now.Date()
	switch days := int(math.Round(time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, now.Location()).Sub(time.Date(y, m, d, 0, 0, 0, 0, now.Location())).Hours() / 24)); {
	case days <= 0:
		return ""
	case days == 1:
		return word("Tomorrow", "Domani")
	default:
		return locale.Weekday(at, lang())
	}
}

func dateText(t time.Time) string {
	return locale.Weekday(t, lang()) + " " + locale.MonthDay(t, lang())
}

// linger is how long an answer stays up after its turn.
func linger() time.Duration {
	switch seconds := config.Get().Screen.AnswerSeconds; {
	case seconds < 0:
		return time.Hour
	case seconds == 0:
		return 5 * time.Second
	default:
		return time.Duration(seconds) * time.Second
	}
}

func (u *UI) state(now time.Time) state {
	u.mu.Lock()
	view, at := u.voice, u.voiceAt
	s := state{
		Type:         "state",
		Lang:         lang(),
		On:           u.on,
		Brightness:   float64(u.ceiling) / 100,
		SettingsOpen: u.settings.open,
		Phase:        view.Phase,
		Timers:       []timerRow{},
		MicOn:        true,
	}
	started := u.started
	u.mu.Unlock()

	if since := now.Sub(started); since < bootFor {
		s.Boot, s.Progress = true, float64(since.Milliseconds()/100*100)/float64(bootFor.Milliseconds())
	}
	s.Time, s.Suffix = clockText(now)
	s.Date = locale.Upper(lang(), dateText(now))
	s.Volume = float64(media.Get().Volume()) / media.VolumeSteps
	if muted, err := mute.Get().Muted(); err == nil {
		s.MicOn = !muted
	}
	if view.Phase == "idle" && (view.Heard != "" || view.Reply != "" || view.Failed != "") && now.Sub(at) < linger() {
		s.Phase, s.Failed = "lingering", view.Failed != ""
	}
	if s.Phase != "idle" {
		s.Heard, s.Reply = view.Heard, view.Reply
		if view.Failed != "" {
			s.Reply, s.Failed = view.Failed, true
		}
	}
	for _, t := range timer.Get().List(now) {
		if t.Silent {
			continue
		}
		s.Timers = append(s.Timers, timerRow{
			ID: t.ID, Name: t.Name, Left: int(t.Left.Round(time.Second).Seconds()),
			Total: int(t.Total.Round(time.Second).Seconds()), Active: t.Active, Local: t.Local,
		})
	}
	if next := alarm.Get().View(now).NextAlarm; next != nil {
		s.AlarmTime, s.AlarmDay = timeOfDay(next.At), alarmDay(next.At, now)
		s.AlarmLabel, s.AlarmSnooze = next.Label, next.Snoozed
	}
	return s
}
