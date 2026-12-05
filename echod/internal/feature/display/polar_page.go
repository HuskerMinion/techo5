//go:build !dot && !spot

package display

import (
	"encoding/json"
	"log/slog"
	"math"
	"strconv"
)

// The pages that come up by themselves, on the Polar screen: something ringing, a reminder, what is
// playing and the weather. What each holds is read from the same scene the daemon's own pages are
// drawn from.

type polarRing struct {
	Title     string `json:"title"`
	Snoozable bool   `json:"snoozable"`
	Silenced  bool   `json:"silenced"`
	Snooze    int    `json:"snooze"` // minutes
}

type polarMusic struct {
	Title   string `json:"title"`
	Artist  string `json:"artist"`
	Playing bool   `json:"playing"`
	// Full is the Now Playing page; without it the music is a line on the clock.
	Full bool `json:"full"`
}

type polarDay struct {
	Weekday   int    `json:"weekday"` // 0 is Sunday
	Condition string `json:"condition"`
	High      string `json:"high"`
	Low       string `json:"low"`
}

type polarWeather struct {
	Condition string     `json:"condition"`
	Temp      string     `json:"temp"`
	Humidity  string     `json:"humidity"`
	Days      []polarDay `json:"days"`
}

type polarPage struct {
	Type     string        `json:"type"`
	Ring     *polarRing    `json:"ring"`
	Reminder string        `json:"reminder"`
	Music    *polarMusic   `json:"music"`
	Weather  *polarWeather `json:"weather"`
}

// polarForecastDays is how many days the weather page has room for.
const polarForecastDays = 5

func polarDegrees(value float64, known bool) string {
	if !known {
		return ""
	}
	return strconv.Itoa(int(math.Round(value))) + "°"
}

func polarPageOf(s scene) polarPage {
	m := polarPage{Type: "page"}
	if s.ring.any() {
		m.Ring = &polarRing{
			Title: ringTitle(s.ring), Snoozable: s.ring.snoozable, Silenced: s.ring.silenced, Snooze: s.snooze,
		}
	}
	if s.showReminder {
		m.Reminder = s.reminder.Label
		if m.Reminder == "" {
			m.Reminder = tr("card_reminder")
		}
	}
	if s.nowPlaying || s.strip {
		title := s.radio.Title
		if title == "" {
			title = s.radio.Now
		}
		if title == "" {
			title = s.radio.Chosen
		}
		if title == "" {
			title = tr("music")
		}
		m.Music = &polarMusic{Title: title, Artist: s.radio.Artist, Playing: s.playing && !s.paused, Full: s.nowPlaying}
	}
	if s.showWeather {
		w := &polarWeather{
			Condition: s.weather.Condition, Temp: s.weather.Temp, Humidity: s.weather.Humidity, Days: []polarDay{},
		}
		for _, day := range s.forecast[:min(len(s.forecast), polarForecastDays)] {
			w.Days = append(w.Days, polarDay{
				Weekday: int(day.When.Weekday()), Condition: day.Condition,
				High: polarDegrees(day.High, day.HasHigh), Low: polarDegrees(day.Low, day.HasLow),
			})
		}
		m.Weather = w
	}
	return m
}

// polarSendPage sends the pages as this frame's scene has them, if they changed.
func (d *Display) polarSendPage(s scene) {
	d.polar.mu.Lock()
	conn := d.polar.conn
	d.polar.mu.Unlock()
	if conn == nil {
		return
	}
	line, err := json.Marshal(polarPageOf(s))
	if err != nil {
		slog.Error("polar screen: encoding the page failed", "err", err)
		return
	}
	if string(line) != d.polar.sentPage {
		d.polarSend(conn, line)
		d.polar.sentPage = string(line)
	}
}
