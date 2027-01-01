package serve

import (
	"bytes"
	"encoding/json"
	"slices"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// Stage 4 ("device1"): what the device tells add-ons of itself, read only. The device says each thing
// as it happens (Turn, NearMiss, Button, DeviceStateChanged, AlarmsChanged, LocaleChanged, Shutdown);
// who is told is worked out here, so the fake daemon's add-on is told exactly what a device's would be.
// Each returns at once: sending is queueing on each connection, which never waits for an add-on. Nothing
// is logged or written for any of it.

// DeviceReader is what the device answers stage 4's ops with. A Device that is not one answers them
// unavailable.
type DeviceReader interface {
	// DeviceState is the device's state now.
	DeviceState() addonapi.DeviceState
	// Alarms is the device's alarms and timers now, at most addonapi.MaxListedAlarms and
	// addonapi.MaxListedTimers of them, the soonest first.
	Alarms() addonapi.Alarms
}

// nearMissEvery is how often a near miss may go to the add-ons: the highest of each such stretch is
// the one sent.
var nearMissEvery = time.Second

// deviceFeed is the server's stage 4 state, under its own mu.
type deviceFeed struct {
	mu       sync.Mutex
	missAt   time.Time          // when the last near miss went
	missHeld *addonapi.NearMiss // the highest since, waiting for nearMissEvery to pass
	missWait *time.Timer
	// rebooting is set once the reboot's shutdown went out: the stops that follow as the daemon goes
	// down are that same shutdown, not another.
	rebooting bool
}

// emitWith sends event with data to every add-on granted capability cap ("" for every add-on).
func (s *Server) emitWith(cap, event string, data any) {
	s.mu.Lock()
	var ids []string
	for id, a := range s.addons {
		if cap == "" || a.grant.Has(cap) {
			ids = append(ids, id)
		}
	}
	s.mu.Unlock()
	for _, id := range ids {
		s.Emit(id, event, data)
	}
}

// AnyGranted is whether an open add-on was granted capability c, so the device can skip looking at
// what nobody would be told.
func (s *Server) AnyGranted(c string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range s.addons {
		if a.grant.Has(c) {
			return true
		}
	}
	return false
}

// Turn is a turn that is over, for the add-ons granted voice.events. It never carries the words.
func (s *Server) Turn(r addonapi.TurnReport) {
	s.emitDevice1(addonapi.CapVoiceEvents, addonapi.EventTurn, r)
}

// emitDevice1 is emitWith for stage 4's events under an older capability: only to the add-ons whose
// listing requires device1, so one installed for that capability before them is not sent more than its
// owner agreed to.
func (s *Server) emitDevice1(cap, event string, data any) {
	s.mu.Lock()
	var ids []string
	for id, a := range s.addons {
		if a.grant.Has(cap) && slices.Contains(a.grant.Levels, addonapi.LevelDevice1) {
			ids = append(ids, id)
		}
	}
	s.mu.Unlock()
	for _, id := range ids {
		s.Emit(id, event, data)
	}
}

// NearMiss is a wake word that came close and fell short, for the add-ons granted voice.events: at most
// one each nearMissEvery, the highest of that stretch.
func (s *Server) NearMiss(m addonapi.NearMiss) {
	f := &s.device
	now := s.Now()
	f.mu.Lock()
	if f.missHeld == nil && now.Sub(f.missAt) >= nearMissEvery {
		f.missAt = now
		f.mu.Unlock()
		s.emitDevice1(addonapi.CapVoiceEvents, addonapi.EventNearMiss, m)
		return
	}
	if f.missHeld == nil || m.Peak > f.missHeld.Peak {
		held := m
		f.missHeld = &held
	}
	if f.missWait == nil {
		wait := max(nearMissEvery-now.Sub(f.missAt), 0)
		f.missWait = time.AfterFunc(wait, s.nearMissFlush)
	}
	f.mu.Unlock()
}

// nearMissFlush sends the near miss held back for nearMissEvery.
func (s *Server) nearMissFlush() {
	f := &s.device
	f.mu.Lock()
	held := f.missHeld
	f.missHeld, f.missWait, f.missAt = nil, nil, s.Now()
	f.mu.Unlock()
	if held != nil {
		s.emitDevice1(addonapi.CapVoiceEvents, addonapi.EventNearMiss, *held)
	}
}

// Button is a press of one of the device's buttons, for the add-ons granted buttons. claimant is the
// add-on the device left the press to (buttons.claim), or "": it is told the press with Claimed, even
// when it was not granted buttons, and the others are told it without.
func (s *Server) Button(b addonapi.ButtonEvent, claimant string) {
	b.Claimed = false
	s.mu.Lock()
	var ids []string
	for id, a := range s.addons {
		if id != claimant && a.grant.Has(addonapi.CapButtons) {
			ids = append(ids, id)
		}
	}
	s.mu.Unlock()
	for _, id := range ids {
		s.Emit(id, addonapi.EventButton, b)
	}
	if claimant != "" {
		b.Claimed = true
		s.Emit(claimant, addonapi.EventButton, b)
	}
}

// DeviceStateChanged is the device's state after a field of it changed, for the add-ons granted
// device.state. The device decides what counts as a change (the Wi-Fi signal alone only now and then).
func (s *Server) DeviceStateChanged(st addonapi.DeviceState) {
	s.emitWith(addonapi.CapDeviceState, addonapi.EventDeviceState, st)
}

// AlarmsChanged is the device's alarms and timers after any changed, for the add-ons granted
// alarms.read.
//
// A list the same as the one sent last is not sent again.
func (s *Server) AlarmsChanged(a addonapi.Alarms) {
	// Empty lists as [], as alarms.list answers, never null.
	if a.Alarms == nil {
		a.Alarms = []addonapi.DeviceAlarm{}
	}
	if a.Timers == nil {
		a.Timers = []addonapi.DeviceTimer{}
	}
	b, err := json.Marshal(a)
	if err != nil {
		return
	}
	s.alarmsMu.Lock()
	defer s.alarmsMu.Unlock()
	if bytes.Equal(b, s.alarmsLast) {
		return
	}
	s.alarmsLast = b
	s.emitWith(addonapi.CapAlarmsRead, addonapi.EventAlarms, a)
}

// ForgetAlarms drops the alarms last sent, for a device that stops telling them while no add-on is
// granted alarms.read: the alarms changed meanwhile, so the first list once one is is sent whatever it
// is, even one the same as the last sent (A, then B unsent, then A again).
func (s *Server) ForgetAlarms() {
	s.alarmsMu.Lock()
	defer s.alarmsMu.Unlock()
	s.alarmsLast = nil
}

// LocaleChanged is the device's time zone, clock, units or text size changed, for every add-on.
func (s *Server) LocaleChanged(l addonapi.Locale) {
	s.emitWith("", addonapi.EventLocale, l)
}

// Shutdown tells an add-on, or every add-on when id is "", that it is about to be stopped, why, and in
// how long. It is whether any connection of theirs was there to be told.
func (s *Server) Shutdown(id, why string, in time.Duration) bool {
	ev := addonapi.Shutdown{Why: why, InMs: in.Milliseconds()}
	s.device.mu.Lock()
	told := s.device.rebooting
	if why == addonapi.ShutdownReboot {
		s.device.rebooting = true
	}
	s.device.mu.Unlock()
	if told {
		return false // every add-on heard "reboot" already, with its second
	}
	s.mu.Lock()
	var ids []string
	for aid, a := range s.addons {
		if id != "" && aid != id {
			continue
		}
		ids = append(ids, aid)
		for c := range a.conns {
			told = told || c.greeted()
		}
	}
	s.mu.Unlock()
	for _, aid := range ids {
		s.Emit(aid, addonapi.EventShutdown, ev)
	}
	return told
}

// deviceStatus is device.status's answer.
func (s *Server) deviceStatus() (any, error) {
	r, ok := s.Device.(DeviceReader)
	if !ok {
		return nil, addonapi.Errorf(addonapi.CodeUnavailable, "this device does not say its state")
	}
	return r.DeviceState(), nil
}

// alarmsList is alarms.list's answer.
func (s *Server) alarmsList() (any, error) {
	r, ok := s.Device.(DeviceReader)
	if !ok {
		return nil, addonapi.Errorf(addonapi.CodeUnavailable, "this device does not list its alarms")
	}
	a := r.Alarms()
	if a.Alarms == nil {
		a.Alarms = []addonapi.DeviceAlarm{}
	}
	if a.Timers == nil {
		a.Timers = []addonapi.DeviceTimer{}
	}
	return a, nil
}
