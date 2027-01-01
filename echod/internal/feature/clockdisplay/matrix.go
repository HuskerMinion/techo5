package clockdisplay

// What only the dot matrix of the Echo Dot 5th gen with clock shows, over the time: the volume for a
// moment after it is changed, and words sent from Home Assistant.

import (
	"fmt"
	"log/slog"
	"strings"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/segclock"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
)

const (
	// volumeShow is how long the volume stays up after a change.
	volumeShow = 2500 * time.Millisecond

	// scrollEvery is how long a scrolling message holds each column.
	scrollEvery = 120 * time.Millisecond

	// messageMax is the longest message taken, in characters.
	messageMax = 120

	// alarmSoon is how near an alarm has to be for the alarm dot to be lit.
	alarmSoon = 24 * time.Hour
)

// matrixWords is what the matrix has been asked to show besides the time.
type matrixWords struct {
	volume      int // the step
	volumeUntil time.Time

	message string
	since   time.Time // when it was sent: its scroll starts there
	until   time.Time // zero: until cleared
}

// MatrixHere is whether the readout is the dot matrix. A variable for the tests, as Here is.
var MatrixHere = func() bool {
	c := readout()
	return c != nil && c.Matrix()
}

// Actions are there only with the dot matrix: the four-digit readout cannot show words.
func (d *Display) Actions() []*esphome.Action {
	if !dotBuild || !MatrixHere() {
		return nil
	}
	return []*esphome.Action{
		{
			Name: "display_text",
			Args: []esphome.Arg{{Name: "text", Type: esphome.ArgString}, {Name: "seconds", Type: esphome.ArgInt}},
			Run: func(c esphome.Call) (any, error) {
				d.showMessage(c.String("text"), time.Duration(c.Int("seconds"))*time.Second)
				return nil, nil
			},
		},
		{
			Name: "display_clear",
			Run: func(esphome.Call) (any, error) {
				d.showMessage("", 0)
				return nil, nil
			},
		},
	}
}

// showMessage puts text on the matrix for so long, or until it is cleared where that is 0 or less. An
// empty text clears it.
func (d *Display) showMessage(text string, long time.Duration) {
	text = strings.TrimSpace(text)
	if r := []rune(text); len(r) > messageMax {
		text = string(r[:messageMax])
	}
	now := d.now()
	d.mu.Lock()
	d.words.message, d.words.since, d.words.until = text, now, time.Time{}
	if long > 0 {
		d.words.until = now.Add(long)
	}
	d.mu.Unlock()
	slog.Info("clock display: message", "characters", len([]rune(text)), "for", long)
	d.poke()
}

// volumeChanged has the matrix show the volume step for volumeShow.
func (d *Display) volumeChanged(step int) {
	until := d.now().Add(volumeShow)
	d.mu.Lock()
	d.words.volume, d.words.volumeUntil = step, until
	d.mu.Unlock()
	d.poke()
}

// listenVolume hears the volume changed on purpose: a button, or Home Assistant.
func listenVolume(f func(int)) func() {
	return media.Get().OnVolume.Listen(f)
}

// volumeText is the volume step as the matrix shows it: with no space, or 100% would be a column too wide
// to hold still.
func volumeText(step int) string {
	return fmt.Sprintf("%c%d%%", segclock.SpeakerSign, (step*100+speaker.VolumeSteps/2)/speaker.VolumeSteps)
}

// alarmDot is whether the matrix's alarm dot is lit: for an alarm due within alarmSoon or ringing, unless
// it is turned off. The face is drawn again on every minute, so the dot comes on within one.
func alarmDot(now time.Time, a alarms, on bool) bool {
	return on && (a.ringing || a.set && a.at.Sub(now) <= alarmSoon)
}

// overlay is f with the volume or a message in the time's place, the dots kept, and how long that holds.
// Something ringing is left as it is.
func (d *Display) overlay(now time.Time, f segclock.Face, wait time.Duration, ringing bool) (segclock.Face, time.Duration) {
	d.mu.Lock()
	if !d.words.until.IsZero() && !now.Before(d.words.until) {
		d.words.message, d.words.until = "", time.Time{}
	}
	w := d.words
	d.mu.Unlock()
	if ringing {
		return f, wait
	}
	words := segclock.Face{Timer: f.Timer, Alarm: f.Alarm}
	if left := w.volumeUntil.Sub(now); left > 0 && left <= volumeShow {
		words.Message = volumeText(w.volume)
		return words, left + slack
	}
	if w.message == "" {
		return f, wait
	}
	words.Message = w.message
	if segclock.ScrollSteps(w.message) > 0 {
		gone := max(now.Sub(w.since), 0)
		words.Shift = int(gone / scrollEvery)
		wait = min(wait, scrollEvery-gone%scrollEvery)
	}
	if !w.until.IsZero() {
		wait = min(wait, w.until.Sub(now)+slack)
	}
	return words, wait
}
