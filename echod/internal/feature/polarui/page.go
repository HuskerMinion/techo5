package polarui

import (
	"math"
	"strconv"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/alarm"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/feature/remind"
	"github.com/HuskerMinion/techo5/echod/internal/feature/ring"
	"github.com/HuskerMinion/techo5/echod/internal/feature/timer"
)

type ringPage struct {
	Title     string `json:"title"`
	Snoozable bool   `json:"snoozable"`
	Silenced  bool   `json:"silenced"`
	Snooze    int    `json:"snooze"` // minutes
}

type musicPage struct {
	Title   string `json:"title"`
	Artist  string `json:"artist"`
	Playing bool   `json:"playing"`
	Full    bool   `json:"full"` // the whole screen, rather than a strip under the clock
}

type forecastDay struct {
	Weekday   int    `json:"weekday"` // 0 is Sunday
	Condition string `json:"condition"`
	High      string `json:"high"`
	Low       string `json:"low"`
}

type weatherPage struct {
	Condition string        `json:"condition"`
	Temp      string        `json:"temp"`
	Humidity  string        `json:"humidity"`
	Days      []forecastDay `json:"days"`
}

type button struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Style string `json:"style"` // "", "primary" or "danger"
}

type row struct {
	ID     string `json:"id"` // what a tap on it does, "" for nothing
	Title  string `json:"title"`
	Detail string `json:"detail"`
	Mark   bool   `json:"mark"`
}

// view is one of the four shapes every other screen takes.
type view struct {
	Kind    string   `json:"kind"` // "card", "list", "entry" or "image"
	Title   string   `json:"title"`
	Text    string   `json:"text"`
	Note    string   `json:"note"`
	Buttons []button `json:"buttons"`
	Rows    []row    `json:"rows"`
	Value   string   `json:"value"`  // what an entry holds when it opens
	Keys    string   `json:"keys"`   // "digits" or "text"
	Masked  bool     `json:"masked"` // the entry is a secret
	Image   string   `json:"image"`  // a file of RGBA pixels
	Width   int      `json:"width"`
	Height  int      `json:"height"`
	Seq     uint64   `json:"seq"`   // changes with the picture
	Modal   bool     `json:"modal"` // stays over the assistant's answer
}

type page struct {
	Type     string       `json:"type"`
	Ring     *ringPage    `json:"ring"`
	Reminder string       `json:"reminder"`
	Music    *musicPage   `json:"music"`
	Weather  *weatherPage `json:"weather"`
	View     *view        `json:"view"`
}

const (
	forecastDays = 5
	// How long a page somebody asked for stays up.
	openedFor = 2 * time.Minute
	// How long the weather stays up.
	weatherFor = 45 * time.Second
)

// screenOf is a view being put together, with what its buttons and rows do.
type screenOf struct {
	view
	actions map[string]func(string)
}

func newScreen(kind, title string) *screenOf {
	return &screenOf{view: view{Kind: kind, Title: title, Buttons: []button{}, Rows: []row{}}, actions: map[string]func(string){}}
}

func (s *screenOf) button(id, label, style string, do func()) {
	s.Buttons = append(s.Buttons, button{ID: id, Label: label, Style: style})
	s.actions[id] = func(string) { do() }
}

// row adds a line, which does nothing when do is nil.
func (s *screenOf) row(title, detail string, mark bool, do func()) {
	r := row{Title: title, Detail: detail, Mark: mark}
	if do != nil {
		r.ID = "row" + strconv.Itoa(len(s.Rows))
		s.actions[r.ID] = func(string) { do() }
	}
	s.Rows = append(s.Rows, r)
}

func degrees(value float64, known bool) string {
	if !known {
		return ""
	}
	return strconv.Itoa(int(math.Round(value))) + "°"
}

func (u *UI) ringing(now time.Time) *ringPage {
	name, timing := timer.Get().RingingName()
	sounding := alarm.Get().View(now).Ringing
	u.mu.Lock()
	preview := now.Before(u.preview)
	u.mu.Unlock()
	r := &ringPage{Snoozable: sounding != nil || preview, Silenced: ring.Offered(), Snooze: config.Get().Alarms.Snooze()}
	switch {
	case timing && sounding != nil:
		r.Title = word("Timer and alarm", "Timer e sveglia")
	case timing && name == "":
		r.Title = word("Timer done", "Timer finito")
	case timing:
		r.Title = word(name+" timer is done", "Timer "+name+" finito")
	case sounding != nil && sounding.Label != "":
		r.Title = sounding.Label
	case sounding != nil || preview:
		r.Title = word("Alarm", "Sveglia")
	default:
		return nil
	}
	return r
}

func (u *UI) music(now time.Time) *musicPage {
	radio := home.Get().Radio()
	if !radio.Playing && !radio.Paused {
		return nil
	}
	title := radio.Title
	for _, other := range []string{radio.Now, radio.Chosen, word("Music", "Musica")} {
		if title == "" {
			title = other
		}
	}
	u.mu.Lock()
	full := u.opened.name == "music"
	u.mu.Unlock()
	return &musicPage{Title: title, Artist: radio.Artist, Playing: radio.Playing && !radio.Paused, Full: full}
}

func (u *UI) weather() *weatherPage {
	u.mu.Lock()
	up := u.opened.name == "weather"
	u.mu.Unlock()
	if !up {
		return nil
	}
	now := home.Get().Weather()
	w := &weatherPage{Condition: now.Condition, Temp: now.Temp, Humidity: now.Humidity, Days: []forecastDay{}}
	days := home.Get().Forecast()
	for _, d := range days[:min(len(days), forecastDays)] {
		w.Days = append(w.Days, forecastDay{
			Weekday: int(d.When.Weekday()), Condition: d.Condition,
			High: degrees(d.High, d.HasHigh), Low: degrees(d.Low, d.HasLow),
		})
	}
	return w
}

func (u *UI) reminder() string {
	r, up := remind.Get().Showing()
	if !up {
		return ""
	}
	if r.Label == "" {
		return word("Reminder", "Promemoria")
	}
	return r.Label
}

// endMusic stops what is playing and puts its page away.
func (u *UI) endMusic() {
	media.Get().Transport(media.TransportStop)
	u.close()
}

// refresh sends the screen program whatever changed.
func (u *UI) refresh(now time.Time) {
	u.relightWhenRinging()
	u.link.send("state", u.state(now))

	u.expire(now)
	p := page{Type: "page", Ring: u.ringing(now), Reminder: u.reminder(), Music: u.music(now), Weather: u.weather()}
	if s := u.current(now); s != nil {
		p.View = &s.view
		u.mu.Lock()
		u.actions = s.actions
		u.mu.Unlock()
	} else {
		u.mu.Lock()
		u.actions = nil
		u.mu.Unlock()
	}
	u.link.send("page", p)
	if u.settingsUp() {
		u.link.send("settings", u.settingsMessage())
	}
}

// relightWhenRinging lights a dark screen for an alarm or a timer that is sounding.
func (u *UI) relightWhenRinging() {
	_, timing := timer.Get().RingingName()
	if !timing && !alarm.Get().Ringing() {
		return
	}
	u.mu.Lock()
	on, pct := u.on, u.ceiling
	u.mu.Unlock()
	if !on {
		u.apply(true, pct, false)
	}
}
