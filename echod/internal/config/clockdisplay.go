package config

import "errors"

// ClockDisplay is the LED clock of the Echo Dot 4th and 5th gen with clock (feature/clockdisplay). Its
// 12 or 24 hours are the screen's (Screen.Clock24), which is the one clock setting every build has.
type ClockDisplay struct {
	// Off is the readout turned off. On is the default: a clock is what the device was bought as.
	Off bool `json:"off,omitempty"`

	// Brightness is how bright the lit segments are, 1 to 100 percent of the driver's full scale; 0 is
	// DefaultClockBrightness. With adaptive brightness it is the most the room's light lets it reach.
	Brightness int `json:"brightness,omitempty"`

	// AdaptiveOff is adaptive brightness turned off: the readout then stays at Brightness whatever the
	// room's light. On is the default.
	AdaptiveOff bool `json:"adaptive_off,omitempty"`

	// NoAlarmDot keeps the alarm dot of the Echo Dot 5th gen with clock dark. Lit for an alarm due within
	// a day is the default.
	NoAlarmDot bool `json:"no_alarm_dot,omitempty"`

	// Style is the digits of the Echo Dot 5th gen with clock, one of segclock.Styles. Empty is the default.
	Style string `json:"style,omitempty"`
}

// DefaultClockBrightness is the readout's brightness before anyone has chosen one, in percent: 102 of the
// driver's 255.
const DefaultClockBrightness = 40

// Level is the brightness in percent, the default when none is set or the one set is out of range.
func (d ClockDisplay) Level() int {
	if d.Brightness < 1 || d.Brightness > 100 {
		return DefaultClockBrightness
	}
	return d.Brightness
}

type ClockDisplayWriter struct{ st *Store }

func (w ClockDisplayWriter) On(v bool) error {
	return w.st.Update(func(c *Config) { c.ClockDisplay.Off = !v })
}

// Brightness sets the brightness; one outside 1 to 100 is refused rather than stored.
func (w ClockDisplayWriter) Brightness(v int) error {
	if v < 1 || v > 100 {
		return errClockBrightness
	}
	return w.st.Update(func(c *Config) { c.ClockDisplay.Brightness = v })
}

func (w ClockDisplayWriter) Adaptive(v bool) error {
	return w.st.Update(func(c *Config) { c.ClockDisplay.AdaptiveOff = !v })
}

func (w ClockDisplayWriter) AlarmDot(v bool) error {
	return w.st.Update(func(c *Config) { c.ClockDisplay.NoAlarmDot = !v })
}

func (w ClockDisplayWriter) Style(v string) error {
	return w.st.Update(func(c *Config) { c.ClockDisplay.Style = v })
}

var errClockBrightness = errors.New("config: the clock display's brightness is 1 to 100 percent")
