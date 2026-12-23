package serve

import (
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// readerDevice is the fake device with stage 4's reads.
type readerDevice struct {
	*fakeDevice
	state  addonapi.DeviceState
	alarms addonapi.Alarms
}

func (d readerDevice) DeviceState() addonapi.DeviceState { return d.state }
func (d readerDevice) Alarms() addonapi.Alarms           { return d.alarms }

// nextEvent is the next event of the name given, past any others.
func nextEvent(t *testing.T, c *addonapi.Client, name string) addonapi.Event {
	t.Helper()
	for {
		select {
		case e, ok := <-c.Events():
			if !ok {
				t.Fatal("the connection ended")
			}
			if e.Event == name {
				return e
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("no %s event came", name)
		}
	}
}

// noEvent is no event of the name given within the time given.
func noEvent(t *testing.T, c *addonapi.Client, name string, within time.Duration) {
	t.Helper()
	end := time.After(within)
	for {
		select {
		case e := <-c.Events():
			if e.Event == name {
				t.Fatalf("a %s event came that should not have: %s", name, e.Data)
			}
		case <-end:
			return
		}
	}
}

// Each of stage 4's ops and events needs its capability, and an add-on without it is told nothing.
func TestDeviceNeedsItsCapabilities(t *testing.T) {
	r := newRig(t, voiceGrant(addonapi.CapTimers))
	r.s.Device = readerDevice{fakeDevice: r.d}
	c := r.dial()
	if _, err := c.DeviceStatus(ctx(t)); code(err) != addonapi.CodeDenied {
		t.Errorf("device.status: %v", err)
	}
	if _, err := c.AlarmsList(ctx(t)); code(err) != addonapi.CodeDenied {
		t.Errorf("alarms.list: %v", err)
	}
	r.s.Turn(addonapi.TurnReport{ID: "t1", Trigger: addonapi.TriggerWakeWord, Ended: addonapi.EndedAnswered})
	r.s.NearMiss(addonapi.NearMiss{WakeWord: "alexa", Peak: 0.7, Cutoff: 0.9})
	r.s.Button(addonapi.ButtonEvent{Button: addonapi.ButtonAction, Press: addonapi.PressDouble}, "")
	r.s.DeviceStateChanged(addonapi.DeviceState{Muted: true})
	r.s.AlarmsChanged(addonapi.Alarms{})
	for _, name := range []string{addonapi.EventTurn, addonapi.EventNearMiss, addonapi.EventButton, addonapi.EventDeviceState, addonapi.EventAlarms} {
		noEvent(t, c, name, 30*time.Millisecond)
	}
}

// With its capabilities an add-on reads the device's state and alarms, and is told of each change.
func TestDeviceStateAndAlarms(t *testing.T) {
	r := newRig(t, voiceGrant(addonapi.CapDeviceState, addonapi.CapAlarmsRead, addonapi.CapButtons))
	dbm := -60
	st := addonapi.DeviceState{Volume: 0.3, Screen: addonapi.ScreenDim, Home: true, WiFi: addonapi.WiFi{Connected: true, SignalDBm: &dbm}}
	r.s.Device = readerDevice{fakeDevice: r.d, state: st, alarms: addonapi.Alarms{Alarms: []addonapi.DeviceAlarm{{ID: "a1", Time: "06:30", Days: []string{"mon"}, On: true}}}}
	c := r.dial()
	got, err := c.DeviceStatus(ctx(t))
	if err != nil || got.Screen != addonapi.ScreenDim || got.Volume != 0.3 || got.WiFi.SignalDBm == nil || *got.WiFi.SignalDBm != -60 {
		t.Fatalf("device.status: %+v %v", got, err)
	}
	al, err := c.AlarmsList(ctx(t))
	if err != nil || len(al.Alarms) != 1 || al.Alarms[0].ID != "a1" || al.Timers == nil {
		t.Fatalf("alarms.list: %+v %v", al, err)
	}

	r.s.DeviceStateChanged(addonapi.DeviceState{Muted: true})
	var ds addonapi.DeviceState
	if err := nextEvent(t, c, addonapi.EventDeviceState).Decode(&ds); err != nil || !ds.Muted {
		t.Errorf("device.state: %+v %v", ds, err)
	}
	r.s.Button(addonapi.ButtonEvent{Button: addonapi.ButtonAction, Press: addonapi.PressDouble}, "")
	var b addonapi.ButtonEvent
	if err := nextEvent(t, c, addonapi.EventButton).Decode(&b); err != nil || b.Press != addonapi.PressDouble {
		t.Errorf("button: %+v %v", b, err)
	}
	r.s.AlarmsChanged(addonapi.Alarms{Alarms: []addonapi.DeviceAlarm{}, Timers: []addonapi.DeviceTimer{{ID: "t1", Seconds: 60}}})
	var a addonapi.Alarms
	if err := nextEvent(t, c, addonapi.EventAlarms).Decode(&a); err != nil || len(a.Timers) != 1 {
		t.Errorf("alarms: %+v %v", a, err)
	}
	// The same list said again (an alarm's and a timer's listeners both) is not sent again: the next
	// alarms event is the changed one.
	r.s.AlarmsChanged(addonapi.Alarms{Alarms: []addonapi.DeviceAlarm{}, Timers: []addonapi.DeviceTimer{{ID: "t1", Seconds: 60}}})
	r.s.AlarmsChanged(addonapi.Alarms{Alarms: []addonapi.DeviceAlarm{}, Timers: []addonapi.DeviceTimer{}})
	if err := nextEvent(t, c, addonapi.EventAlarms).Decode(&a); err != nil || len(a.Timers) != 0 {
		t.Errorf("after the same list again and then a changed one, alarms: %+v %v", a, err)
	}
}

// Once forgotten (no add-on was granted alarms.read while they changed), the list last sent is sent
// again when it comes back: A, then B told to nobody, then A again is a change.
func TestForgottenAlarmsAreSentAgain(t *testing.T) {
	r := newRig(t, voiceGrant(addonapi.CapAlarmsRead))
	c := r.dial()
	a := addonapi.Alarms{Timers: []addonapi.DeviceTimer{{ID: "t1", Seconds: 60}}}
	r.s.AlarmsChanged(a)
	nextEvent(t, c, addonapi.EventAlarms)
	r.s.ForgetAlarms()
	r.s.AlarmsChanged(a)
	var got addonapi.Alarms
	if err := nextEvent(t, c, addonapi.EventAlarms).Decode(&got); err != nil || len(got.Timers) != 1 {
		t.Errorf("after the list was forgotten, alarms: %+v %v", got, err)
	}
}

// A device that cannot say its state answers unavailable rather than something made up.
func TestDeviceWithoutReader(t *testing.T) {
	r := newRig(t, voiceGrant(addonapi.CapDeviceState, addonapi.CapAlarmsRead))
	c := r.dial()
	if _, err := c.DeviceStatus(ctx(t)); code(err) != addonapi.CodeUnavailable {
		t.Errorf("device.status: %v", err)
	}
	if _, err := c.AlarmsList(ctx(t)); code(err) != addonapi.CodeUnavailable {
		t.Errorf("alarms.list: %v", err)
	}
}

// With voice.events an add-on is told what each turn was, without its words even with transcripts,
// and the near misses, at most one a second, the highest of the second kept.
func TestTurnAndNearMiss(t *testing.T) {
	r := newRig(t, device1Grant(addonapi.CapVoiceEvents, addonapi.CapVoiceTranscripts))
	r.freeze()
	c := r.dial()
	clarity := 11.5
	r.s.Turn(addonapi.TurnReport{ID: "t1", Trigger: addonapi.TriggerWakeWord, WakeWord: "alexa", WakeScore: 0.99,
		WakeClarity: &clarity, Ended: addonapi.EndedAnswered, ListenMs: 2500, ThinkMs: 300})
	e := nextEvent(t, c, addonapi.EventTurn)
	var tr addonapi.TurnReport
	if err := e.Decode(&tr); err != nil || tr.ID != "t1" || tr.WakeScore != 0.99 || *tr.WakeClarity != 11.5 || tr.ReplyMs != 0 {
		t.Fatalf("turn: %+v %v", tr, err)
	}
	if s := string(e.Data); strings.Contains(s, "heard") || strings.Contains(s, "reply\"") {
		t.Errorf("a turn event carries words: %s", s)
	}

	old := nearMissEvery
	nearMissEvery = 200 * time.Millisecond
	t.Cleanup(func() { nearMissEvery = old })
	r.s.NearMiss(addonapi.NearMiss{WakeWord: "alexa", Peak: 0.7, Cutoff: 0.9})
	var m addonapi.NearMiss
	if err := nextEvent(t, c, addonapi.EventNearMiss).Decode(&m); err != nil || m.Peak != 0.7 {
		t.Fatalf("first near miss: %+v %v", m, err)
	}
	// Two more within the stretch: only the higher goes, once it has passed.
	r.s.NearMiss(addonapi.NearMiss{WakeWord: "alexa", Peak: 0.8, Cutoff: 0.9})
	r.s.NearMiss(addonapi.NearMiss{WakeWord: "alexa", Peak: 0.75, Cutoff: 0.9})
	if err := nextEvent(t, c, addonapi.EventNearMiss).Decode(&m); err != nil || m.Peak != 0.8 {
		t.Fatalf("held near miss: %+v %v", m, err)
	}
	noEvent(t, c, addonapi.EventNearMiss, 300*time.Millisecond)
}

// The locale and shutdown events go to every add-on, whatever it was granted.
func TestLocaleAndShutdownGoToEveryAddon(t *testing.T) {
	r := newRig(t, voiceGrant(addonapi.CapTimers))
	c := r.dial()
	r.s.LocaleChanged(addonapi.Locale{TimeZone: "Europe/Berlin", Clock24: true, Units: addonapi.UnitsC, TextSize: 115})
	var l addonapi.Locale
	if err := nextEvent(t, c, addonapi.EventLocale).Decode(&l); err != nil || l.TimeZone != "Europe/Berlin" || !l.Clock24 {
		t.Fatalf("locale: %+v %v", l, err)
	}
	if !r.s.Shutdown("meals", addonapi.ShutdownUpdate, 5*time.Second) {
		t.Fatal("Shutdown found no connection to tell")
	}
	var sd addonapi.Shutdown
	if err := nextEvent(t, c, addonapi.EventShutdown).Decode(&sd); err != nil || sd.Why != addonapi.ShutdownUpdate || sd.InMs != 5000 {
		t.Fatalf("shutdown: %+v %v", sd, err)
	}
	if r.s.Shutdown("other", addonapi.ShutdownStop, time.Second) {
		t.Error("Shutdown of an add-on that is not open told somebody")
	}
	// A reboot is told once: the stops as the daemon goes down after it send nothing more.
	if !r.s.Shutdown("", addonapi.ShutdownReboot, time.Second) {
		t.Fatal("the reboot found no connection to tell")
	}
	if err := nextEvent(t, c, addonapi.EventShutdown).Decode(&sd); err != nil || sd.Why != addonapi.ShutdownReboot {
		t.Fatalf("reboot: %+v %v", sd, err)
	}
	if r.s.Shutdown("meals", addonapi.ShutdownRestart, 5*time.Second) {
		t.Error("a stop after the reboot's shutdown told the add-on again")
	}
}

// device1Grant is voiceGrant for a listing that requires device1.
func device1Grant(caps ...string) func(dir string) Grant {
	return func(dir string) Grant {
		g := voiceGrant(caps...)(dir)
		g.Levels = []string{addonapi.LevelDevice1}
		return g
	}
}

// An add-on with voice.events whose listing does not require device1 (one installed before stage 4) is
// not sent the turn and near_miss events: its owner agreed to less.
func TestTurnAndNearMissNeedDevice1(t *testing.T) {
	r := newRig(t, voiceGrant(addonapi.CapVoiceEvents))
	r.freeze()
	c := r.dial()
	r.s.Turn(addonapi.TurnReport{ID: "t1", Trigger: addonapi.TriggerWakeWord, Ended: addonapi.EndedAnswered})
	r.s.NearMiss(addonapi.NearMiss{WakeWord: "alexa", Peak: 0.7, Cutoff: 0.9})
	noEvent(t, c, addonapi.EventTurn, 300*time.Millisecond)
	noEvent(t, c, addonapi.EventNearMiss, 100*time.Millisecond)
}
