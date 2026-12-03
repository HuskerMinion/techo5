package timer

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
)

// haFake stands in for Home Assistant and the hardware's address, and puts everything back after.
type haFake struct {
	ready   bool
	devices []hass.Device
	ents    []hass.RegistryEntity
	regErr  error
	callErr error
	calls   []map[string]any
	lookups int
}

func useHAFake(t *testing.T, f *haFake) {
	t.Helper()
	oldReady, oldReg, oldCall, oldMAC, oldFront := haReady, haRegistry, haCall, ownMAC, lookInFront
	haReady = func() bool { return f.ready }
	haRegistry = func(context.Context) ([]hass.Device, []hass.RegistryEntity, error) {
		f.lookups++
		return f.devices, f.ents, f.regErr
	}
	haCall = func(domain, service string, data map[string]any) error {
		if domain != "timer_list" || service != "cancel_timer" {
			t.Errorf("called %s.%s, want timer_list.cancel_timer", domain, service)
		}
		f.calls = append(f.calls, data)
		return f.callErr
	}
	ownMAC = func() (string, error) { return "aa:bb:cc:dd:ee:ff", nil }
	lookInFront = true
	reset := func() {
		haList.mu.Lock()
		haList.entity, haList.looked, haList.looking = "", time.Time{}, false
		haList.mu.Unlock()
	}
	reset()
	t.Cleanup(func() {
		haReady, haRegistry, haCall, ownMAC, lookInFront = oldReady, oldReg, oldCall, oldMAC, oldFront
		reset()
	})
}

// A house with this device added twice (a stale entry with the address and no entities) and another
// device's timer list: ours is the esphome timer list of a device carrying our address.
func houseWithOurList() *haFake {
	return &haFake{
		ready: true,
		devices: []hass.Device{
			{ID: "stale", Connections: [][]string{{"mac", "AA:BB:CC:DD:EE:FF"}}},
			{ID: "other", Connections: [][]string{{"mac", "11:22:33:44:55:66"}}},
			{ID: "ours", Connections: [][]string{{"mac", "aa:bb:cc:dd:ee:ff"}}},
		},
		ents: []hass.RegistryEntity{
			{ID: "timer_list.kitchen_timers", DeviceID: "other", Platform: "esphome"},
			{ID: "media_player.office", DeviceID: "ours", Platform: "esphome"},
			{ID: "timer_list.office_timers", DeviceID: "ours", Platform: "esphome"},
		},
	}
}

// A Stop on Home Assistant's timer cancels exactly that one, in this device's own timer list (D#850).
func TestStopHACancelsThatTimerInOurList(t *testing.T) {
	f := houseWithOurList()
	useHAFake(t, f)

	if !HAStoppable() {
		t.Fatal("with a token and our timer list in Home Assistant, its timers should be stoppable")
	}
	if !StopHA("01JTIMERULID") {
		t.Fatal("StopHA refused")
	}
	if len(f.calls) != 1 || f.calls[0]["entity_id"] != "timer_list.office_timers" || f.calls[0]["timer_id"] != "01JTIMERULID" {
		t.Fatalf("calls %v, want one cancel of 01JTIMERULID in timer_list.office_timers", f.calls)
	}
	if f.lookups != 1 {
		t.Errorf("looked the list up %d times, want once and then kept", f.lookups)
	}
}

// No token, no timer list (Home Assistant before 2026.12), or a registry that can't be read: Home
// Assistant's timers are not offered a Stop, and nothing is called.
func TestNoStopWithoutATokenOrAList(t *testing.T) {
	for _, c := range []struct {
		why string
		f   *haFake
	}{
		{"no token", &haFake{ready: false}},
		{"no timer list", &haFake{ready: true, devices: houseWithOurList().devices}},
		{"registry error", &haFake{ready: true, regErr: errors.New("down")}},
	} {
		useHAFake(t, c.f)
		if HAStoppable() {
			t.Errorf("%s: stoppable", c.why)
		}
		if StopHA("01JTIMERULID") {
			t.Errorf("%s: StopHA went ahead", c.why)
		}
		if len(c.f.calls) != 0 {
			t.Errorf("%s: called Home Assistant %v", c.why, c.f.calls)
		}
	}
}

// The device's own timers are not Home Assistant's to cancel.
func TestStopHALeavesOurOwnTimers(t *testing.T) {
	f := houseWithOurList()
	useHAFake(t, f)
	if StopHA(localPrefix + "pasta") {
		t.Error("StopHA took the device's own timer")
	}
	if len(f.calls) != 0 {
		t.Errorf("called Home Assistant for the device's own timer: %v", f.calls)
	}
}

// A refusal (the timer ended meanwhile, or the list moved) reports false and has the list looked up
// again at the next ask.
func TestARefusedStopLooksTheListUpAgain(t *testing.T) {
	f := houseWithOurList()
	f.callErr = errors.New("400: unknown timer")
	useHAFake(t, f)
	if StopHA("01JTIMERULID") {
		t.Error("a refused cancel reported success")
	}
	HAStoppable()
	if f.lookups != 2 {
		t.Errorf("looked the list up %d times, want again after the refusal", f.lookups)
	}
}

// Home Assistant restarting during a later look-up keeps the list found before, so Stop does not
// disappear for minutes (a Gemini review finding).
func TestAFailedLookUpKeepsTheListFoundBefore(t *testing.T) {
	f := houseWithOurList()
	useHAFake(t, f)
	lookUpList()
	f.regErr = errors.New("home assistant restarting")
	lookUpList()
	haList.mu.Lock()
	got := haList.entity
	haList.mu.Unlock()
	if got != "timer_list.office_timers" {
		t.Errorf("after a failed look-up the list is %q, want the one found before", got)
	}
}
