//go:build !dot

package display

import (
	"cmp"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/firstrun"
)

// The night's two settings in Home Assistant, beside Screen and Auto brightness: its hours, and what
// it does to the screen. Both are on the screen too, under Display.

// nightHoursText is a window as Home Assistant lists it. In 24-hour time whatever the screen's clock
// says, so the list does not change under an automation when somebody changes the clock format.
func nightHoursText(v string) string {
	from, to, ok := nightWindow(v)
	if !ok {
		return "Never"
	}
	return quarterText(from) + " – " + quarterText(to)
}

// nightCustom is the Night hours choice for hours that are none of the presets, set with Night starts
// and Night ends.
const nightCustom = "Custom"

// nightByHA is the Night hours choice that leaves the night to Home Assistant's Night mode switch.
const nightByHA = "Controlled by Home Assistant"

// nightHoursLabel is what the Night hours select shows: the preset, Custom, or Home Assistant's.
func nightHoursLabel(v string) string {
	if config.Get().Screen.NightByHA {
		return nightByHA
	}
	for _, p := range nightPresets {
		if p == v {
			return nightHoursText(p)
		}
	}
	if _, _, ok := nightWindow(v); ok {
		return nightCustom
	}
	return nightHoursText("")
}

// quarterText is minutes since midnight as 24-hour time, "19:30".
func quarterText(m int) string { return fmt.Sprintf("%02d:%02d", m/60, m%60) }

// quarters are the times Night starts and Night ends offer: every quarter hour of the day.
var quarters = func() []string {
	out := make([]string, 0, 96)
	for m := 0; m < 24*60; m += 15 {
		out = append(out, quarterText(m))
	}
	return out
}()

func nightHoursSelect(d *Display) *esphome.Select {
	s := &esphome.Select{
		Base: esphome.Base{
			ObjectID: "screen_night_hours",
			Name:     "Night hours",
			Icon:     "mdi:weather-night",
			Category: esphome.CategoryConfig,
		},
	}
	for _, p := range nightPresets {
		s.Options = append(s.Options, nightHoursText(p))
	}
	s.Options = append(s.Options, nightCustom, nightByHA)
	s.OnCommand = func(v string) {
		if v == nightByHA {
			d.setNightByHA(true)
			return
		}
		for _, p := range nightPresets {
			if nightHoursText(p) == v {
				d.setNight(p)
				return
			}
		}
		// Custom goes back to the hours that are set; they are changed with Night starts and Night ends.
		d.setNightByHA(false)
	}
	return s
}

// nightNow is whether it is night: the hours, unless Home Assistant has the night (Night hours set to
// Controlled by Home Assistant), and the Night mode switch over either. With hours set, the switch
// holds until they next start or end the night, and no longer than a day; left to Home Assistant, it
// holds until it is turned again. With Home Assistant gone for a while (haGoneFor) nobody turns it, and the
// hours set before stand in until it is back; with none ever set the switch goes on holding (#1486).
func nightNow(now time.Time) bool {
	sc := config.Get().Screen
	_, _, set := nightWindow(sc.Night) // not nightHoursSet: a Spot's default hours are nobody's choice
	if haGone() && sc.NightByHA && set {
		return config.InNights(nightHoursSet(), sc.NightWeekend, now)
	}
	hours := !sc.NightByHA && config.InNights(nightHoursSet(), sc.NightWeekend, now)
	if sc.NightOverride != "on" && sc.NightOverride != "off" {
		return hours
	}
	if !sc.NightByHA {
		at := time.Unix(sc.NightOverrideAt, 0)
		if now.Before(at) || now.Sub(at) > 24*time.Hour || !now.Before(nextNightChange(nightHoursSet(), sc.NightWeekend, at)) {
			return hours // the hours have started or ended the night since the switch was turned
		}
	}
	return sc.NightOverride == "on"
}

// haGoneFor is how long Home Assistant has to have been away for the night hours to stand in for it: longer
// than it takes to restart or update.
const haGoneFor = 5 * time.Minute

// haSeen is when Home Assistant was last connected, as haGone saw it, or when that was first asked.
var haSeen struct {
	sync.Mutex
	at time.Time
}

// haHere and haClock are the connection and the time haGone goes by; tests replace them.
var (
	haHere  = firstrun.HomeConnected
	haClock = time.Now
)

// haGone is whether Home Assistant has been away for haGoneFor. It is asked at every frame, which is what
// keeps haSeen; it goes by its own clock, as the wall's can be set meanwhile.
func haGone() bool {
	haSeen.Lock()
	defer haSeen.Unlock()
	now := haClock()
	if haHere() || haSeen.at.IsZero() {
		haSeen.at = now
	}
	return now.Sub(haSeen.at) >= haGoneFor
}

// nextNightChange is the first time after at that the hours, the weekend's among them, start or end the
// night; a day on when there are no hours. By the clock on the wall, as the hours are: midnight plus a
// duration is an hour off on the two days a year the clocks change.
func nextNightChange(nights, weekend string, at time.Time) time.Time {
	next := at.Add(48 * time.Hour)
	found := false
	for _, t := range config.NightChanges(nights, weekend, at) {
		if t.After(at) && t.Before(next) {
			next, found = t, true
		}
	}
	if !found {
		return at.Add(24 * time.Hour)
	}
	return next
}

// nightModeSwitch is Night mode in Home Assistant: on while it is night, and turned on or off to start
// or end the night now, from an automation as easily as from the dashboard.
func nightModeSwitch(d *Display) *esphome.Switch {
	sw := &esphome.Switch{
		Base: esphome.Base{
			ObjectID: "screen_night_mode",
			Name:     "Night mode",
			Icon:     "mdi:weather-night",
		},
	}
	sw.OnCommand = func(on bool) {
		v := "off"
		if on {
			v = "on"
		}
		if err := config.Set().Screen().NightOverride(v, time.Now().Unix()); err != nil {
			slog.Error("saving night mode failed", "err", err)
			return
		}
		slog.Info("screen: night mode", "on", on)
		if on {
			d.startNightNow()
		}
		d.showNightMode(nightNow(time.Now()))
		d.wake()
	}
	return sw
}

// nightIdle is how long the panel stays lit after a finger or a turn during the night.
const nightIdle = 90 * time.Second

// startNightNow is the night asked for: the grace a touch or a turn gives the screen before the night
// takes it (nightIdle) is for a night that begins while somebody is using it, not for one somebody
// just turned on. An automation turning the night on from a tap on this screen's own dashboard (a
// light's tile, say) would otherwise see that tap hold the night back.
func (d *Display) startNightNow() {
	d.mu.Lock()
	d.touchedAt, d.viewAt = time.Time{}, time.Time{}
	d.mu.Unlock()
}

// showNightMode keeps the Night mode switch saying whether it is night, which the hours change on
// their own.
func (d *Display) showNightMode(in bool) {
	if d.nightMode == nil {
		return
	}
	// The frame and the switch's own command both publish; one at a time, or the older answer can land
	// last and stay, since an unchanged answer is not sent again.
	d.nightPubMu.Lock()
	defer d.nightPubMu.Unlock()
	d.mu.Lock()
	changed := d.nightShown != in || !d.nightSeen
	d.nightShown, d.nightSeen = in, true
	d.mu.Unlock()
	if changed {
		d.nightMode.Set(in)
	}
}

// nightLeftToHA is the settings sheet choosing Controlled by Home Assistant.
func (d *Display) nightLeftToHA() { d.setNightByHA(true) }

// setNightByHA leaves the night to Home Assistant, or gives it back to the hours. Either way the
// switch starts over, off, so the night is what was just chosen.
func (d *Display) setNightByHA(v bool) {
	if err := config.Set().Screen().NightByHA(v); err != nil {
		slog.Error("saving the night hours failed", "err", err)
		return
	}
	if err := config.Set().Screen().NightOverride("", 0); err != nil {
		slog.Error("saving night mode failed", "err", err)
	}
	slog.Info("screen: night left to Home Assistant", "on", v)
	d.nightHoursChanged()
	d.showNightMode(nightNow(time.Now()))
	d.wake()
}

// nightEndSelect is Night starts (start true) or Night ends: one end of the night, to the quarter hour.
func nightEndSelect(d *Display, start bool) *esphome.Select {
	id, name, icon := "screen_night_end", "Night ends", "mdi:weather-sunset-up"
	if start {
		id, name, icon = "screen_night_start", "Night starts", "mdi:weather-sunset-down"
	}
	s := &esphome.Select{
		Base:    esphome.Base{ObjectID: id, Name: name, Icon: icon, Category: esphome.CategoryConfig},
		Options: quarters,
	}
	s.OnCommand = func(v string) {
		m, ok := quarterMinutes(v)
		if !ok {
			return
		}
		from, to := nightOrDefault()
		if start {
			from = m
		} else {
			to = m
		}
		if from == to {
			slog.Warn("night hours: the start and the end are the same time; not changed", "at", v)
			d.nightHoursChanged()
			return
		}
		d.setNight(config.FormatWindow(from, to))
	}
	return s
}

// sameAsNights is the weekend's choice of nights like every other.
const sameAsNights = "Same as other nights"

// weekendEndSelect is Weekend night starts or Weekend night ends: one end of the nights that end on a
// Saturday or a Sunday morning (config.NightBefore), or the same as every other night.
func weekendEndSelect(d *Display, start bool) *esphome.Select {
	id, name, icon := "screen_weekend_night_end", "Weekend night ends", "mdi:weather-sunset-up"
	if start {
		id, name, icon = "screen_weekend_night_start", "Weekend night starts", "mdi:weather-sunset-down"
	}
	s := &esphome.Select{
		Base:    esphome.Base{ObjectID: id, Name: name, Icon: icon, Category: esphome.CategoryConfig},
		Options: append([]string{sameAsNights}, quarters...),
	}
	s.OnCommand = func(v string) {
		if v == sameAsNights {
			d.setWeekendNight("")
			return
		}
		m, ok := quarterMinutes(v)
		if !ok {
			return
		}
		from, to := weekendOrNights()
		if start {
			from = m
		} else {
			to = m
		}
		if from == to {
			slog.Warn("weekend night hours: the start and the end are the same time; not changed", "at", v)
			d.nightHoursChanged()
			return
		}
		d.setWeekendNight(config.FormatWindow(from, to))
	}
	return s
}

// weekendOrNights is the weekend's hours, or the other nights' when it has none of its own, as the end
// to keep when only one end is being changed.
func weekendOrNights() (from, to int) {
	if f, t, ok := nightWindow(config.Get().Screen.NightWeekend); ok {
		return f, t
	}
	return nightOrDefault()
}

// setWeekendNight saves the weekend's night hours, empty for the same as every other night.
func (d *Display) setWeekendNight(v string) {
	if err := config.Set().Screen().NightWeekend(v); err != nil {
		slog.Error("saving the weekend night hours failed", "err", err)
		return
	}
	slog.Info("screen: weekend night hours", "hours", cmp.Or(v, "as other nights"))
	d.nightHoursChanged()
	d.wake()
}

// setWeekendNightHours is the action: the weekend's nights from start to end; both empty is the same as
// every other night.
func (d *Display) setWeekendNightHours(start, end string) error {
	start, end = strings.TrimSpace(start), strings.TrimSpace(end)
	if start == "" && end == "" {
		d.setWeekendNight("")
		return nil
	}
	from, to, ok := config.ParseWindow(start + "-" + end)
	if !ok {
		return fmt.Errorf("weekend night hours: %q to %q is not two different times like 23:30 and 09:30", start, end)
	}
	d.setWeekendNight(config.FormatWindow(from, to))
	return nil
}

// quarterMinutes reads "19:30" back into minutes since midnight.
func quarterMinutes(v string) (int, bool) {
	for i, q := range quarters {
		if q == v {
			return i * 15, true
		}
	}
	return 0, false
}

// nightOrDefault is the night set, or 22:00 to 06:00 for a device with none, as the end to keep
// when only one end is being changed.
func nightOrDefault() (from, to int) {
	if f, t, ok := nightWindow(nightHoursSet()); ok {
		return f, t
	}
	return 22 * 60, 6 * 60
}

// setNight saves the night hours, shows them in Home Assistant, and lets the screen take them up.
// Choosing hours takes the night back from Home Assistant, and the switch it was run with starts over.
func (d *Display) setNight(v string) {
	if err := config.Set().Screen().Night(v); err != nil {
		slog.Error("saving the night hours failed", "err", err)
		return
	}
	slog.Info("screen: night hours", "hours", cmp.Or(v, "never"))
	if config.Get().Screen.NightByHA {
		d.setNightByHA(false) // shows the hours too
		return
	}
	d.nightHoursChanged()
	d.wake()
}

// setNightHours is the action: the night from start to end, "19:00" and "09:30"; both empty is none.
func (d *Display) setNightHours(start, end string) error {
	start, end = strings.TrimSpace(start), strings.TrimSpace(end)
	if start == "" && end == "" {
		d.setNight(nightNever)
		return nil
	}
	from, to, ok := config.ParseWindow(start + "-" + end)
	if !ok {
		return fmt.Errorf("night hours: %q to %q is not two different times like 19:00 and 09:30", start, end)
	}
	d.setNight(config.FormatWindow(from, to))
	return nil
}

func atNightSelect(d *Display) *esphome.Select {
	s := &esphome.Select{
		Base: esphome.Base{
			ObjectID: "screen_at_night",
			Name:     "Screen at night",
			Icon:     "mdi:lightbulb-night-outline",
			Category: esphome.CategoryConfig,
		},
		Options: atNightOptions,
	}
	s.OnCommand = func(v string) {
		for i, o := range atNightOptions {
			if o == v {
				d.setAtNight(i)
				return
			}
		}
	}
	return s
}

func nightStyleSelect(d *Display) *esphome.Select {
	s := &esphome.Select{
		Base: esphome.Base{
			ObjectID: "screen_night_clock_style",
			Name:     "Night clock style",
			Icon:     "mdi:clock-digital",
			Category: esphome.CategoryConfig,
		},
		Options: nightStyleOptions,
	}
	s.OnCommand = func(v string) {
		for i, o := range nightStyleOptions {
			if o == v {
				d.setNightStyle(i)
				return
			}
		}
	}
	return s
}

// setNightStyle saves the night clock's look and shows it at once, so it can be chosen while looking.
func (d *Display) setNightStyle(i int) {
	if i < 0 || i >= len(nightStyles) {
		return
	}
	if err := config.Set().Screen().NightClockStyle(nightStyles[i]); err != nil {
		slog.Error("saving the night clock style failed", "err", err)
		return
	}
	if d.nightStyle != nil {
		d.nightStyle.Set(nightStyleOptions[i])
	}
	d.wake()
}

func nightBrightnessSelect(d *Display) *esphome.Select {
	s := &esphome.Select{
		Base: esphome.Base{
			ObjectID: "screen_night_clock_digits",
			Name:     "Night clock digits",
			Icon:     "mdi:brightness-6",
			Category: esphome.CategoryConfig,
		},
		Options: nightBrightnessOptions,
	}
	s.OnCommand = func(v string) {
		for i, o := range nightBrightnessOptions {
			if o == v {
				d.setNightBrightness(i + 1)
				return
			}
		}
	}
	return s
}

// setNightBrightness saves the night clock's pixel brightness (1..5) and redraws at once without
// changing the screen's backlight.
func (d *Display) setNightBrightness(level int) {
	if level < nightBrightnessMin || level > nightBrightnessMax {
		return
	}
	if err := config.Set().Screen().NightClockBrightness(level); err != nil {
		slog.Error("saving the night clock brightness failed", "err", err)
		return
	}
	if d.nightBrightness != nil {
		d.nightBrightness.Set(nightBrightnessOptions[level-1])
	}
	d.wake()
}

// setAtNight saves the choice, shows it in Home Assistant, and lets the night take it up at once.
func (d *Display) setAtNight(i int) {
	if i < 0 || i >= len(atNightChoices) {
		return
	}
	c := atNightChoices[i]
	if err := config.Set().Screen().AtNightDark(c.light, c.red, c.dark); err != nil {
		slog.Error("saving the night setting failed", "err", err)
		return
	}
	if d.atNight != nil {
		d.atNight.Set(atNightOptions[i])
	}
	if !c.light {
		// Back to going dark, or on the Spot to dimming: a glow still up would otherwise stay for the
		// rest of the night.
		d.mu.Lock()
		glowing := d.nightGlow || !d.glowUntil.IsZero()
		d.nightGlow = false
		d.glowUntil = time.Time{}
		if d.glowTimer != nil {
			d.glowTimer.Stop()
		}
		d.mu.Unlock()
		if glowing {
			d.relightNow()
		}
	} else if c.red {
		d.nightClockSoon()
	}
	d.wake()
}

// nightHoursChanged shows the hours chosen, on the screen or here, in Home Assistant.
func (d *Display) nightHoursChanged() {
	v := nightHoursSet()
	if d.nightHours != nil {
		d.nightHours.Set(nightHoursLabel(v))
	}
	if d.nightStart != nil {
		from, to, ok := nightWindow(v)
		if !ok {
			from, to = nightOrDefault()
		}
		d.nightStart.Set(quarterText(from - from%15))
		d.nightEnd.Set(quarterText(to - to%15))
	}
	if d.weekendStart != nil {
		from, to, ok := nightWindow(config.Get().Screen.NightWeekend)
		if !ok {
			d.weekendStart.Set(sameAsNights)
			d.weekendEnd.Set(sameAsNights)
		} else {
			d.weekendStart.Set(quarterText(from - from%15))
			d.weekendEnd.Set(quarterText(to - to%15))
		}
	}
}

// glowPreview is how long a step of the brightness row shows itself on the backlight at night, the
// settings still open, before the sheet's own light comes back (#840).
const glowPreview = 3 * time.Second

// glowStepsCount is the top of the 1..10 night light brightness scale on every screen.
const glowStepsCount = 10

// setGlow saves a 1..10 night light brightness, updates Home Assistant's number, and relights at once
// (holding the level on the backlight for glowPreview at night when preview is set, for the sheet's row).
func (d *Display) setGlow(v int, preview bool) {
	v = min(max(v, 1), glowStepsCount)
	if err := config.Set().Screen().NightLightLevel(v); err != nil {
		slog.Error("saving the night light brightness failed", "err", err)
		return
	}
	if d.glowLevel != nil {
		d.glowLevel.Set(float32(d.glowSetting()))
	}
	if preview && nightNow(time.Now()) {
		d.mu.Lock()
		d.glowUntil = time.Now().Add(glowPreview)
		if d.glowTimer == nil {
			d.glowTimer = time.AfterFunc(glowPreview, func() { d.relight(true) })
		} else {
			d.glowTimer.Reset(glowPreview)
		}
		d.mu.Unlock()
	}
	d.relightNow()
	d.wake()
}

// stepGlow moves the night light's brightness a step from the settings sheet (#840).
func (d *Display) stepGlow(delta int) {
	d.setGlow(glowLevelSet()+delta, true)
}

func glowNumber(d *Display) *esphome.Number {
	n := &esphome.Number{
		Base: esphome.Base{
			ObjectID: "screen_night_light_level",
			Name:     "Night light brightness",
			Icon:     "mdi:lightbulb-night",
			Category: esphome.CategoryConfig,
		},
		Min: 1, Max: glowStepsCount, Step: 1,
	}
	n.OnCommand = func(v float32) {
		d.setGlow(int(v), false)
	}
	return n
}
