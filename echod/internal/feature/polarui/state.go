package polarui

import (
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/feature/mute"
	"github.com/HuskerMinion/techo5/echod/internal/feature/timer"
	"github.com/HuskerMinion/techo5/echod/internal/lib/locale"
)

type timerRow struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Left   int    `json:"left"`
	Active bool   `json:"active"`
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
		s.Timers = append(s.Timers, timerRow{ID: t.ID, Name: t.Name, Left: int(t.Left.Round(time.Second).Seconds()), Active: t.Active})
	}
	return s
}
