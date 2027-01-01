package addonhost

import (
	"slices"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/activity"
	"github.com/HuskerMinion/techo5/echod/internal/feature/alarm"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// A turn goes to the add-ons as Home Assistant's event has it, without words, its clarity only when
// measured and its numbers rounded as the event rounds them.
func TestTurnReport(t *testing.T) {
	got := turnReport(activity.Report{ID: "x", Trigger: activity.WakeWord, WakeWord: "alexa", Score: 0.98765,
		Ended: activity.Canceled, Reason: activity.Stopped, ListenMs: 1200})
	if got.WakeScore != 0.99 || got.WakeClarity != nil || got.Reason != "stopped" || got.Trigger != addonapi.TriggerWakeWord ||
		got.Ended != addonapi.EndedCanceled || got.ListenMs != 1200 {
		t.Errorf("%+v", got)
	}
	got = turnReport(activity.Report{ID: "y", Measured: true, Clarity: 12.345, Ended: activity.Answered})
	if got.WakeClarity == nil || *got.WakeClarity != 12.3 {
		t.Errorf("clarity %v", got.WakeClarity)
	}
}

// hello tells the device by its own name.
func TestInfoName(t *testing.T) {
	config.Started(config.Device{Name: "Kitchen"})
	t.Cleanup(func() { config.Started(config.Device{}) })
	if got := (&device{}).Info().Name; got != "Kitchen" {
		t.Errorf("name %q", got)
	}
}

// The state is told on any change but the Wi-Fi signal's; that alone waits a minute and 5 dB.
func TestStateMoved(t *testing.T) {
	dbm := func(v int) *int { return &v }
	base := addonapi.DeviceState{Volume: 0.3, Home: true, WiFi: addonapi.WiFi{Connected: true, SignalDBm: dbm(-60)}}
	muted := base
	muted.Muted = true
	if !stateMoved(base, muted, time.Second) {
		t.Error("a mute was not news")
	}
	spoken := base
	spoken.SpeakerMuted = true
	if !stateMoved(base, spoken, time.Second) {
		t.Error("the speaker's mute was not news")
	}
	if stateMoved(base, base, time.Hour) {
		t.Error("nothing changed, and it was news")
	}
	weak := base
	weak.WiFi.SignalDBm = dbm(-63)
	if stateMoved(base, weak, time.Hour) {
		t.Error("3 dB was news")
	}
	weak.WiFi.SignalDBm = dbm(-66)
	if stateMoved(base, weak, 30*time.Second) {
		t.Error("6 dB within the minute was news")
	}
	if !stateMoved(base, weak, signalEvery) {
		t.Error("6 dB after a minute was not news")
	}
	gone := base
	gone.WiFi = addonapi.WiFi{}
	if !stateMoved(base, gone, time.Second) {
		t.Error("Wi-Fi going was not news")
	}
}

// The alarms are listed with their days, the soonest first and those that will not ring last, labels
// cut; the timers likewise, a paused one without an end.
func TestDeviceAlarms(t *testing.T) {
	now := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	label := ""
	for range 80 {
		label += "é"
	}
	l := alarm.Listing{
		Alarms: []alarm.ListedAlarm{
			{ID: "off", Time: "05:00", On: false},
			{ID: "late", Time: "22:00", On: true, Next: "2026-12-05T22:00:00Z", Label: label},
			{ID: "soon", Time: "10:00", On: true, Next: "2026-12-05T10:00:00Z"},
		},
		Timers: []alarm.ListedTimer{
			{ID: "paused", Label: "Bread", Left: 300, Total: 600, Running: false},
			{ID: "run", Label: "Pasta", Left: 60, Total: 600, Running: true},
		},
	}
	saved := []config.Alarm{{ID: "soon", Days: config.DaysWeekdays}, {ID: "late", Days: config.DaysOnce}}
	got := deviceAlarms(now, l, saved)
	var ids []string
	for _, a := range got.Alarms {
		ids = append(ids, a.ID)
	}
	if !slices.Equal(ids, []string{"soon", "late", "off"}) {
		t.Errorf("order %v", ids)
	}
	if d := got.Alarms[0].Days; !slices.Equal(d, []string{"mon", "tue", "wed", "thu", "fri"}) {
		t.Errorf("weekdays as %v", d)
	}
	if got.Alarms[1].Days == nil || len(got.Alarms[1].Days) != 0 || got.Alarms[2].Days == nil {
		t.Errorf("a one-off's days: %v, an unsaved one's: %v", got.Alarms[1].Days, got.Alarms[2].Days)
	}
	if n := len([]rune(got.Alarms[1].Label)); n != addonapi.MaxAlarmLabel {
		t.Errorf("label cut to %d", n)
	}
	if got.Timers[0].ID != "run" || got.Timers[0].Ends != "2026-12-05T09:01:00Z" || got.Timers[1].Ends != "" || got.Timers[1].Seconds != 600 {
		t.Errorf("timers %+v", got.Timers)
	}
}
