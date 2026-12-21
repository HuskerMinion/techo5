package addonhost

import (
	"cmp"
	"math"
	"slices"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/activity"
	"github.com/HuskerMinion/techo5/echod/internal/feature/alarm"
	"github.com/HuskerMinion/techo5/echod/internal/feature/api"
	featbuttons "github.com/HuskerMinion/techo5/echod/internal/feature/buttons"
	"github.com/HuskerMinion/techo5/echod/internal/feature/detect"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/feature/mute"
	"github.com/HuskerMinion/techo5/echod/internal/feature/timer"
	"github.com/HuskerMinion/techo5/echod/internal/feature/timezone"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/buttons"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/metrics"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/bootreason"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wifi"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi/serve"
)

// Stage 4 ("device1") on this device: what the add-ons are told of it, read only. The turn and near
// miss reports come from the voice and the wake word engine, the buttons from Home Assistant's button
// events, the alarms from the alarms and timers as they change; the device's state and its locale are
// looked at every lookEvery, in RAM, and told only when they changed. Nothing here writes to the flash
// or logs per event.

// lookEvery is how often the device's state and locale are looked at, and wifiEvery how often its
// Wi-Fi signal is (which can mean running iw). Variables for tests.
var (
	lookEvery = 2 * time.Second
	wifiEvery = 30 * time.Second
)

// A change of the Wi-Fi signal alone is told at most once each signalEvery, and only once it moved
// signalStep dB from what was last told.
const (
	signalEvery = time.Minute
	signalStep  = 5
)

// rebootNotice is how long the add-ons are given before a reboot the daemon makes, when one of them is
// connected to be told.
var rebootNotice = time.Second

// screenState is the display's way of telling the screen's state (SetScreenState); nil without a screen.
var (
	screenStateMu sync.Mutex
	screenState   func() (state string, night bool)
)

// SetScreenState gives the add-on API the display's way of telling the screen's state, as the display
// opens.
func SetScreenState(f func() (state string, night bool)) {
	screenStateMu.Lock()
	screenState = f
	screenStateMu.Unlock()
}

// deviceWatch is stage 4's looks at the device, under its own mu.
type deviceWatch struct {
	mu       sync.Mutex
	muted    bool
	told     addonapi.DeviceState // the state last told
	toldAt   time.Time            // when, for the Wi-Fi signal's own pace
	toldOnce bool
	wifi     addonapi.WiFi // the Wi-Fi as last looked at
	wifiAt   time.Time
	locale   addonapi.Locale

	// look and alarms each hold one look and its telling together, so a look that started earlier
	// never tells after a later one, which would leave the add-ons with the older state.
	look, alarms sync.Mutex
}

// startDevice wires stage 4 to the device, once, for the one host that serves.
func (h *Host) startDevice() {
	m := mute.Get()
	if on, err := m.Muted(); err == nil {
		h.watch.mu.Lock()
		h.watch.muted = on
		h.watch.mu.Unlock()
	}
	m.Changed.Listen(func(on bool) {
		h.watch.mu.Lock()
		h.watch.muted = on
		h.watch.mu.Unlock()
		// Not on the mute's own goroutine: a look may ask the Wi-Fi driver.
		safe.Go("add-on device state", h.lookNow)
	})
	activity.Finished.Listen(func(r activity.Report) { h.srv.Turn(turnReport(r)) })
	detect.NearMissed.Listen(func(l detect.NearMissLine) {
		// The phrase, as the turn event names the wake word; the id only where a model has none.
		h.srv.NearMiss(addonapi.NearMiss{WakeWord: cmp.Or(l.Phrase, l.ID), Peak: round2(l.Peak), Cutoff: round2(l.Cutoff)})
	})
	buttons.Get().Events.Listen(h.buttonReport)
	alarm.Get().Changed.Listen(func(struct{}) { h.alarmsChanged() })
	timer.Get().Changed.Listen(func(struct{}) { h.alarmsChanged() })
	bootreason.BeforeReboot(func() {
		if h.srv.Shutdown("", addonapi.ShutdownReboot, rebootNotice) {
			time.Sleep(rebootNotice)
		}
	})
	h.watch.mu.Lock()
	h.watch.locale = deviceLocale()
	h.watch.mu.Unlock()
	safe.Go("add-on device state", func() {
		for range time.Tick(lookEvery) {
			h.lookNow()
		}
	})
}

// turnReport is a turn as the add-ons are told it.
func turnReport(r activity.Report) addonapi.TurnReport {
	out := addonapi.TurnReport{ID: r.ID, Trigger: string(r.Trigger), WakeWord: r.WakeWord, WakeScore: round2(r.Score),
		Ended: string(r.Ended), Reason: string(r.Reason), Error: r.Error, ListenMs: r.ListenMs, ThinkMs: r.ThinkMs,
		ReplyMs: r.ReplyMs}
	if r.Measured {
		c := math.Round(r.Clarity*10) / 10
		out.WakeClarity = &c
	}
	return out
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }

// buttonReport tells the add-ons granted buttons what Home Assistant is told of a press, and the add-on
// a claimed press was left to that it was (buttons.claim). Whether it was left to one was settled
// before any listener acted on it (buttons.Claimed), so this only asks which add-on holds the claim.
func (h *Host) buttonReport(e buttons.Event) {
	name, kind, ok := featbuttons.Reported(e)
	if !ok {
		return
	}
	claimant := ""
	if e.Name == buttons.Action && buttons.Claimed(e) {
		claimant = h.srv.ClaimedBy(name, kind)
	}
	h.srv.Button(addonapi.ButtonEvent{Button: name, Press: kind}, claimant)
}

// granted is whether any open add-on was granted c.
func (h *Host) granted(c string) bool { return h.srv.AnyGranted(c) }

// alarmsChanged tells the add-ons granted alarms.read the device's alarms and timers again.
func (h *Host) alarmsChanged() {
	if !h.granted(addonapi.CapAlarmsRead) {
		// Untold, so the list last sent is no longer the device's: the next one is sent whatever it is.
		h.srv.ForgetAlarms()
		return
	}
	safe.Go("add-on alarms", func() {
		h.watch.alarms.Lock()
		defer h.watch.alarms.Unlock()
		h.srv.AlarmsChanged(h.dev.Alarms())
	})
}

// lookNow looks at the device's state and locale, and tells what changed.
func (h *Host) lookNow() {
	h.watch.look.Lock()
	defer h.watch.look.Unlock()
	if l := deviceLocale(); l != h.lastLocale(l) {
		h.srv.LocaleChanged(l)
	}
	if !h.granted(addonapi.CapDeviceState) {
		// Untold, so the state last told may be stale by the time an add-on is granted it again, and
		// a change back to it would be taken for none: the first look then tells whatever it finds.
		h.watch.mu.Lock()
		h.watch.toldOnce = false
		h.watch.mu.Unlock()
		return
	}
	st := h.dev.DeviceState()
	now := time.Now()
	w := &h.watch
	w.mu.Lock()
	tell := !w.toldOnce || stateMoved(w.told, st, now.Sub(w.toldAt))
	if tell {
		w.told, w.toldAt, w.toldOnce = st, now, true
	}
	w.mu.Unlock()
	if tell {
		h.srv.DeviceStateChanged(st)
	}
}

// lastLocale swaps in the locale now, answering the one before.
func (h *Host) lastLocale(l addonapi.Locale) addonapi.Locale {
	h.watch.mu.Lock()
	defer h.watch.mu.Unlock()
	was := h.watch.locale
	h.watch.locale = l
	return was
}

// stateMoved is whether st is news after told, since sent ago: any field but the Wi-Fi signal changed,
// or the signal alone moved signalStep dB or more and signalEvery has passed.
func stateMoved(told, st addonapi.DeviceState, since time.Duration) bool {
	a, b := told, st
	a.WiFi.SignalDBm, b.WiFi.SignalDBm = nil, nil
	if a != b {
		return true
	}
	ts, ss := told.WiFi.SignalDBm, st.WiFi.SignalDBm
	switch {
	case (ts == nil) != (ss == nil):
		return since >= signalEvery
	case ts == nil:
		return false
	}
	d := *ts - *ss
	return (d >= signalStep || d <= -signalStep) && since >= signalEvery
}

// zoneName is the time zone in force, read once: a change of zone restarts the daemon (timezone.apply).
// A variable for tests.
var zoneName = sync.OnceValue(func() string { return timezone.Get().Current() })

// deviceLocale is the device's settings an add-on draws times, temperatures and text by.
func deviceLocale() addonapi.Locale {
	c := config.Get()
	units := addonapi.UnitsC
	if c.Home.Fahrenheit() {
		units = addonapi.UnitsF
	}
	size := 100
	if hasScreen() {
		size = layout.DefaultTextSize()
		if v := c.Screen.TextSize; v > 0 {
			size = min(max(v, config.TextSizeLeast), config.TextSizeMost)
		}
	}
	return addonapi.Locale{TimeZone: zoneName(), Clock24: c.Screen.Clock24, Units: units, TextSize: size}
}

// DeviceState is the device's state now (serve.DeviceReader).
func (d *device) DeviceState() addonapi.DeviceState {
	h := d.host
	c := config.Get()
	h.watch.mu.Lock()
	muted := h.watch.muted
	h.watch.mu.Unlock()
	st := addonapi.DeviceState{
		Muted:        muted,
		Volume:       round2(float64(media.Get().Volume()) / media.VolumeSteps),
		SpeakerMuted: media.Get().Muted(),
		DoNotDisturb: c.Home.DoNotDisturb,
		QuietHours:   config.Quiet(),
		Home:         api.Get().Connected(),
		WiFi:         h.wifiNow(),
	}
	screenStateMu.Lock()
	f := screenState
	screenStateMu.Unlock()
	if f != nil {
		st.Screen, st.Night = f()
	}
	return st
}

// wifiNow is the Wi-Fi as last looked at, looked at again when that was wifiEvery ago: joined when the
// interface has an address, and the signal the radio reports.
func (h *Host) wifiNow() addonapi.WiFi {
	w := &h.watch
	w.mu.Lock()
	if !w.wifiAt.IsZero() && time.Since(w.wifiAt) < wifiEvery {
		v := w.wifi
		w.mu.Unlock()
		return v
	}
	w.mu.Unlock()
	v := addonapi.WiFi{Connected: wifi.HasAddress()}
	if sig, _, _ := (metrics.Reader{}).Wifi(); sig.Known && v.Connected {
		dbm := int(math.Round(sig.Value))
		v.SignalDBm = &dbm
	}
	w.mu.Lock()
	w.wifi, w.wifiAt = v, time.Now()
	w.mu.Unlock()
	return v
}

// Alarms is the device's alarms and timers now (serve.DeviceReader), the soonest first.
func (d *device) Alarms() addonapi.Alarms {
	now := time.Now()
	a := alarm.Get()
	return deviceAlarms(now, a.Listing(now), a.View(now).Local)
}

// deviceAlarms is the listing as the add-ons are told it, with each alarm's days from the alarms saved.
func deviceAlarms(now time.Time, l alarm.Listing, saved []config.Alarm) addonapi.Alarms {
	days := map[string][]string{}
	for _, al := range saved {
		days[al.ID] = config.DayNames(al.Days)
	}
	out := addonapi.Alarms{Alarms: []addonapi.DeviceAlarm{}, Timers: []addonapi.DeviceTimer{}}
	for _, al := range l.Alarms {
		d := days[al.ID]
		if d == nil {
			d = []string{}
		}
		out.Alarms = append(out.Alarms, addonapi.DeviceAlarm{ID: al.ID, Time: al.Time, Days: d, On: al.On, Next: al.Next,
			Label: cutLabel(al.Label)})
	}
	// The soonest first: those that ring, by when, then those that do not.
	slices.SortStableFunc(out.Alarms, func(x, y addonapi.DeviceAlarm) int {
		switch {
		case x.Next == y.Next:
			return 0
		case x.Next == "":
			return 1
		case y.Next == "":
			return -1
		}
		return cmpTimes(x.Next, y.Next)
	})
	if len(out.Alarms) > addonapi.MaxListedAlarms {
		out.Alarms = out.Alarms[:addonapi.MaxListedAlarms]
	}
	for _, t := range l.Timers {
		dt := addonapi.DeviceTimer{ID: t.ID, Seconds: t.Total, Label: cutLabel(t.Label)}
		if t.Running {
			dt.Ends = now.Add(time.Duration(t.Left) * time.Second).Format(time.RFC3339)
		}
		out.Timers = append(out.Timers, dt)
	}
	slices.SortStableFunc(out.Timers, func(x, y addonapi.DeviceTimer) int {
		switch {
		case x.Ends == y.Ends:
			return 0
		case x.Ends == "":
			return 1
		case y.Ends == "":
			return -1
		}
		return cmpTimes(x.Ends, y.Ends)
	})
	if len(out.Timers) > addonapi.MaxListedTimers {
		out.Timers = out.Timers[:addonapi.MaxListedTimers]
	}
	return out
}

// cmpTimes orders two RFC 3339 times.
func cmpTimes(a, b string) int {
	ta, _ := time.Parse(time.RFC3339, a)
	tb, _ := time.Parse(time.RFC3339, b)
	return ta.Compare(tb)
}

// cutLabel is a label held to addonapi.MaxAlarmLabel characters.
func cutLabel(s string) string {
	r := []rune(s)
	if len(r) <= addonapi.MaxAlarmLabel {
		return s
	}
	return string(r[:addonapi.MaxAlarmLabel])
}

// Stopping tells an add-on it is about to be stopped, why, and in how long (addons.Stopper).
func (h *Host) Stopping(id, why string, in time.Duration) bool { return h.srv.Shutdown(id, why, in) }

var _ serve.DeviceReader = (*device)(nil)
