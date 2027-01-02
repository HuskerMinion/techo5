// Package clockdisplay shows the time on the LED clock of an Echo Dot with clock (hardware/segclock): the
// 4th gen's four digits, or the 5th gen's dot matrix, which also shows the volume and words (matrix.go).
//
// It shows hours and minutes with a steady colon. While a timer runs, the soonest one's time left takes
// their place, since a countdown is what somebody who set a timer looks at the clock for, and while one
// rings, 00:00 blinks. The two dots at the right-hand end say a timer is running (the upper one) and an
// alarm is set (the lower one).
//
// After a question about the weather, the temperature outside takes the time's place for a while
// (temperature.go), as it does on the unit's own software.
//
// The readout holds whatever frame it was given, so nothing is written while nothing changes: the time
// once a minute, a countdown once a second, a new brightness when the room's light moves it
// (adaptive.go), and at once when a setting, a timer or an alarm changes.
package clockdisplay

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"sync"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/alarm"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/timer"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/segclock"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

func init() {
	if !dotBuild {
		return
	}
	// After the timers (31) and the alarms (32), whose changes it shows.
	component.Register(component.Device, Get(), component.Order(41))
}

const (
	clock12Label = "12-hour"
	clock24Label = "24-hour"

	celsiusLabel    = "Celsius"
	fahrenheitLabel = "Fahrenheit"

	// quietScale and quietMin dim the readout in quiet hours as the ring's status animations are dimmed
	// (hardware/led color.go): to 15%, never below 10 of 255, and a level already at or below that is left
	// as it is. A ringing timer or alarm is shown at full, as the ring shows them.
	quietScale = 0.15
	quietMin   = 10

	// blink is how long a ringing timer's 00:00 is lit in each second; it is dark for the rest.
	blink = 500 * time.Millisecond

	// slack is added to every wait, so the loop wakes just after the readout changes, not a hair before.
	slack = 10 * time.Millisecond

	// idle is the wait with the readout off: turning it on wakes the loop anyway.
	idle = time.Hour
)

var formats = []string{clock12Label, clock24Label}
var tempUnits = []string{celsiusLabel, fahrenheitLabel}

// Display is the component, with what it asks the world for as functions so a test can be the world.
type Display struct {
	sw       *esphome.Switch
	bright   *esphome.Number
	adaptive *esphome.Switch
	format   *esphome.Select
	tempUnit *esphome.Select
	alarmDot *esphome.Switch // the dot matrix only
	style    *esphome.Select // the dot matrix only

	readout func() *segclock.Clock
	now     func() time.Time
	quiet   func(time.Time) bool
	timers  func(time.Time) timers
	alarms  func(time.Time) alarms
	// changes listens for the timers and alarms changing, and returns what stops listening.
	changes func(func()) func()
	// asked listens for questions about the weather, and returns what stops listening; outside is the
	// temperature outside as the weather has it ("9.4°", "75°"), empty when it is not known.
	asked func(func()) func()
	// volume listens for the volume being changed, and returns what stops listening; for the dot matrix.
	volume  func(func(int)) func()
	outside func() string
	// findLux is the light sensor as a read, nil where there is none; asked once, when Run starts.
	findLux func() func() (float64, bool)

	saveOn       func(bool) error
	saveBright   func(int) error
	saveAdaptive func(bool) error
	saveClock24  func(bool) error
	saveUnits    func(string) error
	saveAlarmDot func(bool) error
	saveStyle    func(string) error

	kick chan struct{}

	mu  sync.Mutex
	cfg settings
	// tempUntil is when the temperature shown after a weather question gives the readout back.
	tempUntil time.Time
	// words is what the dot matrix shows besides the time (matrix.go).
	words matrixWords

	// Run's alone, and draw's, which it calls.
	//
	// failing is a write that failed and was said: one line for a run of them, not one a tick. lux is the
	// sensor (nil for none), light what it has read, and luxAt when it was last read. fade takes the
	// readout from one level to the next.
	failing bool
	lux     func() (float64, bool)
	light   roomLight
	luxAt   time.Time
	fade    fade
}

// settings is what Home Assistant sets.
type settings struct {
	on       bool
	level    int // percent
	adaptive bool
	clock24  bool
	alarmDot bool
	style    string
}

// timers is what the readout shows of the timers.
type timers struct {
	running bool          // one is counting down
	left    time.Duration // the soonest one's time left
	ringing bool          // one ran out and is sounding
}

// alarms is what the readout shows of the alarms.
type alarms struct {
	set     bool      // one will ring: the next alarm, a snooze included, reminders left out
	at      time.Time // when it will
	ringing bool
}

var (
	once   sync.Once
	shared *Display
)

// Get is the clock display.
func Get() *Display {
	once.Do(func() { shared = New() })
	return shared
}

// New is a clock display on this device's readout, if it has one.
func New() *Display {
	d := &Display{
		sw: &esphome.Switch{Base: esphome.Base{
			ObjectID: "clock_display", Name: "Clock display", Icon: "mdi:clock-digital",
			Category: esphome.CategoryConfig,
		}},
		bright: &esphome.Number{
			Base: esphome.Base{ObjectID: "clock_display_brightness", Name: "Clock display brightness",
				Icon: "mdi:brightness-6", Category: esphome.CategoryConfig},
			Min: 1, Max: 100, Step: 1, Unit: "%",
			Mode: esphome.NumberSlider,
		},
		// As the screen's auto-brightness (feature/display), with the brightness above as its ceiling.
		adaptive: &esphome.Switch{Base: esphome.Base{
			ObjectID: "clock_display_adaptive_brightness", Name: "Clock display adaptive brightness",
			Icon: "mdi:brightness-auto", Category: esphome.CategoryConfig,
		}},
		// The screen's Clock format (feature/display), for the readout: it has no AM or PM to leave off.
		format: &esphome.Select{
			Base: esphome.Base{ObjectID: "clock_display_format", Name: "Clock format",
				Icon: "mdi:hours-24", Category: esphome.CategoryConfig},
			Options: formats,
		},
		tempUnit: &esphome.Select{
			Base: esphome.Base{ObjectID: "temperature_unit", Name: "Temperature unit",
				Icon: "mdi:thermometer", Category: esphome.CategoryConfig},
			Options: tempUnits,
		},
		alarmDot: &esphome.Switch{Base: esphome.Base{
			ObjectID: "clock_display_alarm_dot", Name: "Clock alarm dot", Icon: "mdi:alarm",
			Category: esphome.CategoryConfig,
		}},
		style: &esphome.Select{
			Base: esphome.Base{ObjectID: "clock_display_style", Name: "Clock digit style",
				Icon: "mdi:format-font", Category: esphome.CategoryConfig},
			Options: segclock.Styles,
		},
		readout:      readout,
		now:          time.Now,
		quiet:        func(now time.Time) bool { return config.Get().Speaker.Quiet(now) },
		timers:       timersNow,
		alarms:       alarmsNow,
		changes:      listen,
		asked:        listenWeather,
		volume:       listenVolume,
		outside:      func() string { return home.Get().Weather().Temp },
		findLux:      findLux,
		saveOn:       func(on bool) error { return config.Set().ClockDisplay().On(on) },
		saveBright:   func(v int) error { return config.Set().ClockDisplay().Brightness(v) },
		saveAdaptive: func(on bool) error { return config.Set().ClockDisplay().Adaptive(on) },
		saveClock24:  func(on bool) error { return config.Set().Screen().Clock24(on) },
		saveUnits:    func(u string) error { return config.Set().Home().Units(u) },
		saveAlarmDot: func(on bool) error { return config.Set().ClockDisplay().AlarmDot(on) },
		saveStyle:    func(v string) error { return config.Set().ClockDisplay().Style(v) },
		kick:         make(chan struct{}, 1),
		cfg:          settings{on: true, level: config.DefaultClockBrightness, adaptive: true, alarmDot: true},
	}
	d.sw.OnCommand = func(on bool) {
		d.change(d.sw.ObjectID, on, func(s *settings) { s.on = on }, func() error { return d.saveOn(on) })
	}
	d.bright.OnCommand = func(v float32) {
		p := min(max(int(math.Round(float64(v))), 1), 100)
		d.change(d.bright.ObjectID, p, func(s *settings) { s.level = p }, func() error { return d.saveBright(p) })
	}
	d.adaptive.OnCommand = func(on bool) {
		d.change(d.adaptive.ObjectID, on, func(s *settings) { s.adaptive = on },
			func() error { return d.saveAdaptive(on) })
	}
	d.format.OnCommand = func(v string) {
		if v != clock12Label && v != clock24Label {
			return
		}
		h24 := v == clock24Label
		d.change(d.format.ObjectID, v, func(s *settings) { s.clock24 = h24 },
			func() error { return d.saveClock24(h24) })
	}
	d.tempUnit.OnCommand = func(v string) {
		var u string
		switch v {
		case celsiusLabel:
			u = config.UnitsC
		case fahrenheitLabel:
			u = config.UnitsF
		default:
			return
		}
		d.change(d.tempUnit.ObjectID, v, func(*settings) {}, func() error {
			if err := d.saveUnits(u); err != nil {
				return err
			}
			d.showTempUnit(config.Home{Units: u})
			return nil
		})
	}
	d.alarmDot.OnCommand = func(on bool) {
		d.change(d.alarmDot.ObjectID, on, func(s *settings) { s.alarmDot = on },
			func() error { return d.saveAlarmDot(on) })
	}
	d.style.OnCommand = func(v string) {
		if !slices.Contains(segclock.Styles, v) {
			return
		}
		d.change(d.style.ObjectID, v, func(s *settings) { s.style = v }, func() error { return d.saveStyle(v) })
	}
	return d
}

var (
	findOnce sync.Once
	found    *segclock.Clock
)

// Here is whether this device has a readout to show the time on, looked for once. A variable so the
// entity inventory (component/all) can stand for a unit that has one: a test machine has none.
var Here = func() bool { return readout() != nil }

// readout is the clock, looked for the first time it is asked for.
func readout() *segclock.Clock {
	findOnce.Do(func() { found = segclock.Find() })
	return found
}

func (d *Display) Name() string { return "clock display" }

// Entities are there only on a unit with the readout: the Echo Dot without one runs the same build.
func (d *Display) Entities() []esphome.Entity {
	if !Here() {
		return nil
	}
	es := []esphome.Entity{d.sw, d.bright, d.adaptive, d.format}
	if MatrixHere() {
		es = append(es, d.alarmDot, d.style)
	}
	if layout.Iris() {
		es = append(es, d.tempUnit)
	}
	return es
}

func (d *Display) Restore(c config.Config) {
	s := settings{on: !c.ClockDisplay.Off, level: c.ClockDisplay.Level(), adaptive: !c.ClockDisplay.AdaptiveOff,
		clock24: c.Screen.Clock24, alarmDot: !c.ClockDisplay.NoAlarmDot,
		style: segclock.StyleOf(c.ClockDisplay.Style)}
	d.mu.Lock()
	d.cfg = s
	d.mu.Unlock()
	d.show(s)
	d.showTempUnit(c.Home)
	d.poke()
	if Here() {
		slog.Info("restored", "what", d.sw.ObjectID, "on", s.on, "brightness", s.level, "adaptive", s.adaptive,
			"clock_24", s.clock24, "alarm_dot", s.alarmDot)
	}
}

// show puts the settings on the entities.
func (d *Display) show(s settings) {
	d.sw.Set(s.on)
	d.bright.Set(float32(s.level))
	d.adaptive.Set(s.adaptive)
	d.format.Set(formats[boolIndex(s.clock24)])
	d.alarmDot.Set(s.alarmDot)
	d.style.Set(segclock.StyleOf(s.style))
}

func (d *Display) showTempUnit(h config.Home) {
	if h.Fahrenheit() {
		d.tempUnit.Set(fahrenheitLabel)
	} else {
		d.tempUnit.Set(celsiusLabel)
	}
}

func boolIndex(b bool) int {
	if b {
		return 1
	}
	return 0
}

// change saves a setting, and once it is saved applies it, shows it, says so, and redraws the readout at
// once. One that could not be saved is not applied, and the entity goes back to what is in force.
func (d *Display) change(id string, value any, edit func(*settings), save func() error) {
	if err := save(); err != nil {
		slog.Error("saving a setting failed", "setting", id, "err", err)
		d.mu.Lock()
		s := d.cfg
		d.mu.Unlock()
		d.show(s)
		return
	}
	d.mu.Lock()
	edit(&d.cfg)
	s := d.cfg
	d.mu.Unlock()
	d.show(s)
	slog.Info("setting changed", "setting", id, "using", value)
	d.poke()
}

func (d *Display) poke() {
	select {
	case d.kick <- struct{}{}:
	default:
	}
}

// Run keeps the readout showing what it should, and darkens it when the daemon stops.
func (d *Display) Run(ctx context.Context) error {
	c := d.readout()
	if c == nil {
		<-ctx.Done()
		return nil
	}
	defer d.changes(d.poke)()
	defer d.asked(d.weatherAsked)()
	if c.Matrix() {
		defer d.volume(d.volumeChanged)()
	}
	defer func() {
		if err := c.Off(); err != nil {
			slog.Warn("clock display: could not darken the readout", "err", err)
		}
	}()
	d.lux = d.findLux()
	if d.lux == nil {
		slog.Info("clock display: no light sensor found; adaptive brightness works as off")
	}
	for {
		t := time.NewTimer(d.step(c))
		select {
		case <-ctx.Done():
			t.Stop()
			return nil
		case <-d.kick:
		case <-t.C:
		}
		t.Stop()
	}
}

// step reads the room's light if it is due, then draws, and says how long until the next step.
func (d *Display) step(c *segclock.Clock) time.Duration {
	now := d.now()
	d.mu.Lock()
	s := d.cfg
	d.mu.Unlock()

	sampling := s.on && s.adaptive && d.lux != nil
	if !sampling {
		// Turned on again, it starts from the room as it is then.
		d.light, d.luxAt = roomLight{}, time.Time{}
	} else if now.Sub(d.luxAt) >= luxEvery || now.Before(d.luxAt) {
		if lux, ok := d.lux(); ok {
			d.light.add(lux, now)
		}
		d.luxAt = now
	}

	wait := d.draw(c)
	if sampling {
		wait = min(wait, max(d.luxAt.Add(luxEvery).Sub(now), 0)+slack)
	}
	return wait
}

// draw puts on the readout what it shows now, and says how long that holds.
func (d *Display) draw(c *segclock.Clock) time.Duration {
	now := d.now()
	d.mu.Lock()
	s := d.cfg
	tempUntil := d.tempUntil
	d.mu.Unlock()

	var f segclock.Face
	var v byte
	wait := idle
	if s.on {
		tm, al := d.timers(now), d.alarms(now)
		var temp string
		if left := tempUntil.Sub(now); left > 0 && left <= tempShow {
			temp = tempText(d.outside())
		}
		f, wait = face(now, s.clock24, tm, al, temp, tempUntil)
		// A fraction is known only from a reading, and only while adaptive brightness is on and there is
		// a sensor: step forgets it otherwise.
		frac, known := d.light.fraction()
		adaptive := s.adaptive && known
		ringing := tm.ringing || al.ringing
		if c.Matrix() {
			f.Alarm = alarmDot(now, al, s.alarmDot)
			f.Style = s.style
			f, wait = d.overlay(now, f, wait, ringing)
		}
		var fading bool
		v, fading = d.fade.level(level(s.level, c.MinLevel(), d.quiet(now), adaptive, frac, ringing), now, ringing)
		if fading {
			wait = min(wait, fadeTick)
		}
	} else {
		// Turned on again, it comes on at its level rather than fading up to it.
		d.fade = fade{}
	}
	if s.on {
		irisWeather(&f, now, s.clock24)
	}
	d.write(c, f, v)
	return wait
}

// write shows f, saying once that the readout cannot be written, and once that it can again.
func (d *Display) write(c *segclock.Clock, f segclock.Face, level byte) {
	err := c.ShowFace(f, level)
	switch {
	case err != nil && !d.failing:
		slog.Warn("clock display: writing the readout failed; not said again until a write works",
			"path", c.Path(), "err", err)
		d.failing = true
	case err == nil && d.failing:
		slog.Info("clock display: writing the readout works again")
		d.failing = false
	}
}

// face is what the readout shows at now, and how long until that changes: a ringing timer's 00:00,
// blinking; else the soonest running timer's time left; else temp, the temperature asked for, until
// tempUntil; else the time, or dashes while the clock has not been set. The dots say a timer is running
// and an alarm is set.
func face(now time.Time, clock24 bool, t timers, a alarms, temp string, tempUntil time.Time) (segclock.Face, time.Duration) {
	f := segclock.Face{Colon: true, Timer: t.running, Alarm: a.set, Weekday: -1, WeatherIcon: -1, WeatherIcon2: -1, PM: -1}
	// However long the face holds, it is looked at again on the minute: quiet hours start and end there.
	// The blinking 00:00 changes within the second, before the minute.
	minute := now.Truncate(time.Minute).Add(time.Minute).Sub(now)
	switch {
	case t.ringing:
		into := time.Duration(now.Nanosecond())
		if into < blink {
			f.Text = "0000"
			return f, blink - into + slack
		}
		f.Text, f.Colon = "", false
		return f, time.Second - into + slack
	case t.running:
		text, step := countdown(t.left)
		f.Text = text
		return f, min(step, minute) + slack
	case temp != "":
		// No colon: a temperature is not a time.
		f.Text, f.Colon = temp, false
		return f, min(tempUntil.Sub(now), minute) + slack
	case !clockSet(now):
		// Looked at every second, so the time comes up as soon as the clock is set rather than on the
		// next minute of the unset one.
		f.Text = "----"
		return f, time.Second
	}
	f.Text = clockText(now, clock24)
	return f, minute + slack
}

// clockSet is whether the wall clock has been set, as elsewhere: until NTP has run, the kernel starts in
// 2010 or so, and that time is not shown.
func clockSet(now time.Time) bool { return now.Year() >= 2025 }

// clockText is the time as the readout shows it: 24 hours with a leading zero (09:05), or 12 with the
// leading zero dark ( 9:05). The time zone is the device's: the daemon restarts when it changes
// (feature/timezone).
func clockText(now time.Time, clock24 bool) string {
	h := now.Hour()
	if clock24 {
		return fmt.Sprintf("%02d%02d", h, now.Minute())
	}
	if h %= 12; h == 0 {
		h = 12
	}
	return fmt.Sprintf("%2d%02d", h, now.Minute())
}

// countdown is a timer's time left as the readout shows it, and how long until that changes. Under an
// hour it is minutes and seconds, 05:00 down to 00:00; an hour or more is hours and minutes with the
// seconds left out and the hour's leading zero dark ( 1:30, 12:00), up to 99:59. The seconds are rounded
// up, so 00:00 comes as the timer runs out rather than a second before.
func countdown(left time.Duration) (string, time.Duration) {
	left = max(left, 0)
	s := int64((left + time.Second - 1) / time.Second)
	if s < 3600 {
		return fmt.Sprintf("%02d%02d", s/60, s%60), left - time.Duration(s-1)*time.Second
	}
	h, m := min(s/3600, 99), s%3600/60
	if s/3600 > 99 {
		m = 59
	}
	// The hours and minutes change when the seconds reach the minute below.
	return fmt.Sprintf("%2d%02d", h, m), left - time.Duration(s/60*60-1)*time.Second
}

// level is the brightness of lit LEDs. The brightness set, as a share of the driver's full scale,
// is the most it can be; quiet hours and the room's light (fraction, when adaptive) each dim it, and the
// dimmer of the two is taken. The room dims it to least and no further. Nothing dims a readout that shows
// something ringing.
func level(percent, least int, quiet, adaptive bool, fraction float64, ringing bool) byte {
	ceiling := max((percent*255+50)/100, 1)
	v := ceiling
	if !ringing {
		if quiet && ceiling > quietMin {
			v = min(v, max(quietMin, int(math.Round(float64(ceiling)*quietScale))))
		}
		if adaptive {
			v = min(v, adaptiveLevel(ceiling, least, fraction))
		}
	}
	return byte(min(v, 255))
}

// timersNow is the timer feature's timers as the readout shows them. List has the soonest running timer
// first.
func timersNow(now time.Time) timers {
	t := timer.Get()
	var out timers
	for _, c := range t.List(now) {
		if c.Active {
			out.running, out.left = true, c.Left
			break
		}
	}
	out.ringing = t.Ringing()
	return out
}

// alarmsNow is the alarm feature's alarms as the readout shows them.
func alarmsNow(now time.Time) alarms {
	a := alarm.Get()
	out := alarms{ringing: a.Ringing()}
	if next := a.View(now).NextAlarm; next != nil {
		out.set, out.at = true, next.At
	}
	return out
}

// listen hears the timers and the alarms change, as the wall clock does (feature/wallclock).
func listen(f func()) func() {
	stopTimers := timer.Get().Changed.Listen(func(struct{}) { f() })
	stopAlarms := alarm.Get().Changed.Listen(func(struct{}) { f() })
	return func() { stopTimers(); stopAlarms() }
}
