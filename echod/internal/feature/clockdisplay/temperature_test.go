package clockdisplay

import (
	"errors"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
)

// A temperature is whole degrees with the degree sign; what is no number, or too long, is not shown.
func TestTempText(t *testing.T) {
	for reading, want := range map[string]string{
		"9.4°":   "9°",
		"9.5°":   "10°",
		"75°":    "75°",
		"-3.2°":  "-3°",
		"-0.2°":  "0°",
		"104°":   "104°",
		"-12.6°": "-13°",
		"-104°":  "",
		"1000°":  "",
		"":       "",
		"°":      "",
		"warm°":  "",
		"NaN°":   "",
	} {
		if got := tempText(reading); got != want {
			t.Errorf("tempText(%q) = %q, want %q", reading, got, want)
		}
	}
}

// After a weather question the readout shows the temperature without the colon for tempShow, then the
// time again. A running timer keeps the readout, and so does the time when no temperature is known.
func TestTemperatureAfterAWeatherQuestion(t *testing.T) {
	w := &world{now: at(18, 4, 10), outside: "9.4°"}
	c := config.Defaults()
	c.ClockDisplay.Brightness = 50
	c.ClockDisplay.AdaptiveOff = true
	c.Screen.Clock24 = true
	d, path := w.display(t, c)
	clock := d.readout()

	d.draw(clock)
	if got, want := shown(t, path), frameOf("1804", true, false, false, 128); got != want {
		t.Fatalf("before the question:\n got %q\nwant %q", got, want)
	}

	d.weatherAsked()
	select {
	case <-d.kick:
	default:
		t.Error("a weather question did not wake the loop")
	}
	if wait := d.draw(clock); wait != tempShow+slack {
		t.Errorf("the temperature holds %v, want %v", wait, tempShow+slack)
	}
	if got, want := shown(t, path), frameOf("9°", false, false, false, 128); got != want {
		t.Errorf("after the question:\n got %q\nwant %q", got, want)
	}

	// A timer set meanwhile counts down over it.
	w.timers = timers{running: true, left: 5 * time.Minute}
	d.draw(clock)
	if got, want := shown(t, path), frameOf("0500", true, true, false, 128); got != want {
		t.Errorf("a timer over the temperature:\n got %q\nwant %q", got, want)
	}
	w.timers = timers{}

	w.now = w.now.Add(tempShow - time.Second)
	if wait := d.draw(clock); wait != time.Second+slack {
		t.Errorf("a second before the end it waits %v, want %v", wait, time.Second+slack)
	}
	if got, want := shown(t, path), frameOf("9°", false, false, false, 128); got != want {
		t.Errorf("a second before the end:\n got %q\nwant %q", got, want)
	}

	w.now = w.now.Add(time.Second)
	d.draw(clock)
	if got, want := shown(t, path), frameOf("1804", true, false, false, 128); got != want {
		t.Errorf("after tempShow:\n got %q\nwant %q", got, want)
	}

	// No temperature known: the time stays.
	w.outside = ""
	d.weatherAsked()
	d.draw(clock)
	if got, want := shown(t, path), frameOf("1804", true, false, false, 128); got != want {
		t.Errorf("with no temperature known:\n got %q\nwant %q", got, want)
	}

	// A clock set back while the temperature shows does not leave it up for longer than tempShow.
	w.outside = "9.4°"
	d.weatherAsked()
	w.now = w.now.Add(-time.Hour)
	d.draw(clock)
	if got, want := shown(t, path), frameOf("1704", true, false, false, 128); got != want {
		t.Errorf("after the clock was set back:\n got %q\nwant %q", got, want)
	}
}

// Each new thing heard that asks about the weather is told once; a room's temperature, anything else,
// and the same words coming again as the turn goes on are not.
func TestListenWeather(t *testing.T) {
	var n int
	stop := listenWeather(func() { n++ })
	say := func(heard, phase string) { voice.Changed.Emit(voice.State{Phase: phase, Heard: heard}) }

	say("", "listening")
	say("what's the temperature", "thinking")
	say("what's the temperature", "replying")
	say("what's the temperature", "idle")
	if n != 1 {
		t.Errorf("one weather question was told %d times", n)
	}
	say("", "listening")
	say("what's the temperature in the living room", "thinking")
	say("turn on the lamp", "thinking")
	if n != 1 {
		t.Errorf("a room's temperature or a lamp counted as the weather: %d", n)
	}
	say("", "listening")
	say("Temperature.", "thinking")
	if n != 2 {
		t.Errorf("the same question asked again was told %d times in all, want 2", n)
	}
	stop()
	say("will it rain", "thinking")
	if n != 2 {
		t.Error("still listening after stop")
	}
}

// The unit chosen in Home Assistant is shown there as chosen, and the one before when it could not be saved.
func TestTheTemperatureUnitChosenIsShown(t *testing.T) {
	d := New()
	var err error
	d.saveUnits = func(string) error { return err }
	d.tempUnit.OnCommand(celsiusLabel)
	d.tempUnit.OnCommand(fahrenheitLabel)
	if got := d.tempUnit.Get(); got != fahrenheitLabel {
		t.Errorf("shows %q after %q", got, fahrenheitLabel)
	}
	err = errors.New("no room")
	d.tempUnit.OnCommand(celsiusLabel)
	if got := d.tempUnit.Get(); got != fahrenheitLabel {
		t.Errorf("shows %q, which was not saved", got)
	}
}
