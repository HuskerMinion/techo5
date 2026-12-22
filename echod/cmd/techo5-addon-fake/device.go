package main

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi/serve"
)

// Stage 4 ("device1") on the fake: the device's state, alarms, locale and the rest, as the keyboard
// sets them, told to the add-on as a device tells it (serve's Turn, NearMiss, Button, DeviceStateChanged,
// AlarmsChanged, LocaleChanged and Shutdown).

// fakeState is what the fake device's state starts as.
func fakeState(family string) addonapi.DeviceState {
	dbm := -55
	st := addonapi.DeviceState{Volume: 0.5, Home: true, WiFi: addonapi.WiFi{Connected: true, SignalDBm: &dbm}}
	if family != "dot" {
		st.Screen = addonapi.ScreenOn
	}
	return st
}

// fakeLocale is the fake device's locale to start with.
var fakeLocale = addonapi.Locale{TimeZone: "America/Chicago", Units: addonapi.UnitsF, TextSize: 100}

// DeviceState is the fake device's state (serve.DeviceReader).
func (d *fake) DeviceState() addonapi.DeviceState {
	d.mu.Lock()
	defer d.mu.Unlock()
	st := d.state
	if st.WiFi.SignalDBm != nil {
		v := *st.WiFi.SignalDBm
		st.WiFi.SignalDBm = &v
	}
	return st
}

// Alarms is the fake device's alarms, as the keyboard set them, and its timers (serve.DeviceReader).
func (d *fake) Alarms() addonapi.Alarms {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := addonapi.Alarms{Alarms: append([]addonapi.DeviceAlarm{}, d.alarms...), Timers: []addonapi.DeviceTimer{}}
	for tid, t := range d.timers {
		if t.ringing {
			continue
		}
		out.Timers = append(out.Timers, addonapi.DeviceTimer{ID: tid, Ends: t.ends.Format(time.RFC3339),
			Seconds: int(t.total / time.Second), Label: t.name})
	}
	return out
}

var _ serve.DeviceReader = (*fake)(nil)

// onOff reads on or off.
func onOff(s string) (bool, bool) {
	switch s {
	case "on":
		return true, true
	case "off":
		return false, true
	}
	return false, false
}

// deviceKeys is the keyboard's stage 4 commands.
func (d *fake) deviceKeys(verb, rest string) {
	f := strings.Fields(rest)
	arg := func(i int) string {
		if i < len(f) {
			return f[i]
		}
		return ""
	}
	switch verb {
	case "button":
		if len(f) == 0 {
			d.say("button takes a button (action, mute, volume_down, volume_up) and a press (press, hold, long_hold, double_press, triple_press)")
			return
		}
		press := arg(1)
		if press == "" {
			press = addonapi.PressPress
		}
		// A claimed press is left to the add-on that claimed it, as on a device with nothing waiting for
		// the press (buttons.claim): the fake has no call, ring or turn to keep it.
		// A long hold comes after the same press's hold and goes where that went, listed or not.
		as := press
		if press == addonapi.PressLong {
			as = addonapi.PressHold
		}
		claimant := d.srv.ClaimedBy(f[0], as)
		d.srv.Button(addonapi.ButtonEvent{Button: f[0], Press: press}, claimant)
		if claimant != "" {
			d.say("button %s: %s, claimed by %s: the device leaves it to the add-on", f[0], press, claimant)
		} else {
			d.say("button %s: %s", f[0], press)
		}
	case "nearmiss":
		peak, err1 := strconv.ParseFloat(arg(1), 64)
		cutoff, err2 := strconv.ParseFloat(arg(2), 64)
		if arg(0) == "" || err1 != nil {
			d.say("nearmiss takes a wake word, its peak and the cutoff: nearmiss okay_nabu 0.8 0.97")
			return
		}
		if err2 != nil {
			cutoff = 0.97
		}
		d.srv.NearMiss(addonapi.NearMiss{WakeWord: f[0], Peak: peak, Cutoff: cutoff})
		d.say("near miss of %s at %.2f", f[0], peak)
	case "state":
		d.mu.Lock()
		st := d.state
		ok := true
		switch arg(0) {
		case "muted":
			st.Muted, ok = onOff(arg(1))
		case "night":
			st.Night, ok = onOff(arg(1))
		case "dnd":
			st.DoNotDisturb, ok = onOff(arg(1))
		case "quiet":
			st.QuietHours, ok = onOff(arg(1))
		case "home":
			st.Home, ok = onOff(arg(1))
		case "volume":
			v, err := strconv.ParseFloat(arg(1), 64)
			ok = err == nil && v >= 0 && v <= 1
			st.Volume = v
		case "screen":
			ok = d.family != "dot" && (arg(1) == addonapi.ScreenOn || arg(1) == addonapi.ScreenDim || arg(1) == addonapi.ScreenOff)
			st.Screen = arg(1)
		case "wifi":
			if arg(1) == "off" {
				st.WiFi = addonapi.WiFi{}
			} else if v, err := strconv.Atoi(arg(1)); err == nil {
				st.WiFi = addonapi.WiFi{Connected: true, SignalDBm: &v}
			} else {
				ok = false
			}
		default:
			ok = false
		}
		if ok {
			d.state = st
		}
		d.mu.Unlock()
		if !ok {
			d.say("state takes muted, night, dnd, quiet or home on|off, volume 0..1, screen on|dim|off (not on a dot), or wifi DBM|off")
			return
		}
		d.srv.DeviceStateChanged(d.DeviceState())
		if arg(0) == "muted" {
			d.srv.MicMuted(st.Muted)
		}
		d.say("the device's state is %s %s", arg(0), arg(1))
	case "alarm":
		at := arg(0)
		if _, err := time.Parse("15:04", at); err != nil {
			d.say("alarm takes a time, 24-hour, and days if it repeats: alarm 06:30 mon tue wed thu fri")
			return
		}
		days := append([]string{}, f[1:]...)
		d.mu.Lock()
		d.alarms = append(d.alarms, addonapi.DeviceAlarm{ID: fmt.Sprintf("a%d", len(d.alarms)+1), Time: at, Days: days, On: true})
		d.mu.Unlock()
		d.srv.AlarmsChanged(d.Alarms())
		d.say("an alarm at %s", at)
	case "locale":
		d.mu.Lock()
		l := d.locale
		ok := true
		switch arg(0) {
		case "zone":
			l.TimeZone = arg(1)
			_, err := time.LoadLocation(l.TimeZone)
			ok = err == nil && l.TimeZone != ""
		case "clock24":
			l.Clock24, ok = onOff(arg(1))
		case "units":
			l.Units = strings.ToUpper(arg(1))
			ok = l.Units == addonapi.UnitsF || l.Units == addonapi.UnitsC
		case "text":
			v, err := strconv.Atoi(arg(1))
			ok = err == nil && v > 0
			l.TextSize = v
		default:
			ok = false
		}
		if ok {
			d.locale = l
		}
		d.mu.Unlock()
		if !ok {
			d.say("locale takes zone NAME, clock24 on|off, units F|C, or text PERCENT")
			return
		}
		d.srv.LocaleChanged(l)
		d.say("the locale's %s is %s", arg(0), arg(1))
	case "shutdown":
		why := arg(0)
		if why == "" {
			why = addonapi.ShutdownRestart
		}
		d.srv.Shutdown(d.id, why, 5*time.Second)
		d.say("the add-on is told it stops in 5 s (%s); the fake goes on serving", why)
	}
}

// turnReport sends the turn event a whole turn ends with, after the voice states of one.
func (d *fake) turnReport(heard bool) {
	ended := addonapi.EndedAnswered
	if !heard {
		ended = addonapi.EndedNoSpeech
	}
	d.srv.Turn(addonapi.TurnReport{ID: fmt.Sprintf("fake%d", time.Now().UnixNano()%100000), Trigger: addonapi.TriggerWakeWord,
		WakeWord: "okay_nabu", WakeScore: 0.98, Ended: ended, ListenMs: 2400, ThinkMs: 300, ReplyMs: 1200})
}
