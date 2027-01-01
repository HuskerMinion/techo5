package media

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// Quiet hours in Home Assistant, which is the only way to set them on a device with no screen — and
// the Dot, which has none, is the device most likely to be in a bedroom.
//
// What they silence is the noise the device makes about itself: the wake tone, the tones for a turn
// that failed or was dropped, an announcement arriving from another device in the house, while dimming
// status animations on the LED ring (techo5-dot#83). Never an alarm, a timer, a call, a reply, or
// anything Home Assistant was told to say. The list lives in config/quiet.go, where the code that reads
// it is.

// quietOff is the first choice, and how the setting is cleared. QuietCustom is the last: hours that are none
// of the windows below, set with Quiet hours start and Quiet hours end.
const (
	quietOff    = "Off"
	QuietCustom = "Custom"
)

// quietDefault is what Quiet hours start and end say while there are none, and the end kept when the other
// one is set.
const quietDefault = "22-7"

// quietWindows are the hours offered. The same set the settings screen offers, in the same order, so
// a house setting this in two places sees one list.
var quietWindows = []string{"22-7", "22-6", "23-7", "0-7", "21-7", "23-8"}

// quietLabel is a window as the list says it: "10 PM – 7 AM", or in whole hours on a 24-hour clock.
func quietLabel(window string) string {
	var from, to int
	if _, err := fmt.Sscanf(window, "%d-%d", &from, &to); err != nil {
		return quietOff
	}
	return hourLabel(from) + " – " + hourLabel(to)
}

// hourLabel is a whole hour, written the way Home Assistant's own cards write times.
func hourLabel(h int) string {
	return time.Date(2000, 1, 1, h, 0, 0, 0, time.UTC).Format("3 PM")
}

// quietTimes are what Quiet hours start and Quiet hours end offer: every quarter hour of the day, in 24-hour
// time, as Night starts and Night ends do.
var quietTimes = func() []string {
	out := make([]string, 0, 96)
	for m := 0; m < 24*60; m += 15 {
		out = append(out, quietTime(m))
	}
	return out
}()

// quietTime is minutes since midnight as 24-hour time, "22:30".
func quietTime(m int) string { return fmt.Sprintf("%02d:%02d", m/60, m%60) }

// quietChoice is the choice that says window: Off for none, or one that cannot be read, which silences
// nothing.
func quietChoice(window string) string {
	from, to, ok := config.ParseWindow(window)
	if !ok {
		return quietOff
	}
	window = config.FormatWindow(from, to)
	for _, w := range quietWindows {
		if w == window {
			return quietLabel(w)
		}
	}
	return QuietCustom
}

// newQuiet is Quiet hours, and its start and end.
func newQuiet(p *Player) (sel, start, end *esphome.Select) {
	opts := []string{quietOff}
	for _, w := range quietWindows {
		opts = append(opts, quietLabel(w))
	}
	sel = &esphome.Select{
		Base: esphome.Base{
			ObjectID: "quiet_hours",
			Name:     "Quiet hours",
			Icon:     "mdi:volume-off",
			Category: esphome.CategoryConfig,
		},
		Options: append(opts, QuietCustom),
	}
	sel.OnCommand = func(v string) {
		if v == QuietCustom {
			p.showQuiet() // the hours that are set stay; they are changed with their start and end
			return
		}
		window := ""
		for _, w := range quietWindows {
			if quietLabel(w) == v {
				window = w
			}
		}
		p.saveQuiet(window)
	}
	one := func(id, name, icon string, set func(from, to, v string) error) *esphome.Select {
		s := &esphome.Select{
			Base:    esphome.Base{ObjectID: id, Name: name, Icon: icon, Category: esphome.CategoryConfig},
			Options: quietTimes,
		}
		s.OnCommand = func(v string) {
			from, to := p.QuietTimes()
			if err := set(from, to, v); err != nil {
				slog.Warn("quiet hours: not changed", "at", v, "err", err)
				p.showQuiet()
			}
		}
		return s
	}
	start = one("quiet_hours_start", "Quiet hours start", "mdi:volume-off",
		func(_, to, v string) error { return p.SetQuietTimes(v, to) })
	end = one("quiet_hours_end", "Quiet hours end", "mdi:volume-high",
		func(from, _, v string) error { return p.SetQuietTimes(from, v) })
	return sel, start, end
}

// saveQuiet puts window in force, empty for none, and shows it in Home Assistant.
func (p *Player) saveQuiet(window string) {
	if err := config.Set().Speaker().QuietHours(window); err != nil {
		slog.Error("saving a setting failed", "setting", "quiet_hours", "err", err)
		return
	}
	p.showQuiet()
	slog.Info("setting changed", "setting", "quiet_hours", "using", window)
}

// showQuiet puts the saved hours on the three selects. The setup page takes any minute and the selects offer
// quarter hours, so they say the quarter a time falls in.
func (p *Player) showQuiet() {
	from, to := quietMinutes()
	p.quiet.Set(p.Quiet())
	p.quietStart.Set(quietTime(from - from%15))
	p.quietEnd.Set(quietTime(to - to%15))
}

// Quiet is the Quiet hours choice in force, read from what is saved.
func (p *Player) Quiet() string { return quietChoice(config.Get().Speaker.QuietHours) }

// QuietTimes is when quiet hours start and end, "22:30" and "06:45", or quietDefault's while there are none.
func (p *Player) QuietTimes() (start, end string) {
	from, to := quietMinutes()
	return quietTime(from), quietTime(to)
}

// quietMinutes is QuietTimes in minutes since midnight.
func quietMinutes() (from, to int) {
	from, to, ok := config.ParseWindow(config.Get().Speaker.QuietHours)
	if !ok {
		from, to, _ = config.ParseWindow(quietDefault)
	}
	return from, to
}

// SetQuietTimes sets quiet hours to any two different times, "22:30" and "06:45".
func (p *Player) SetQuietTimes(start, end string) error {
	from, to, ok := config.ParseWindow(strings.TrimSpace(start) + "-" + strings.TrimSpace(end))
	if !ok {
		return errors.New("quiet hours need two different times, like 22:30 and 06:45")
	}
	p.saveQuiet(config.FormatWindow(from, to))
	return nil
}
