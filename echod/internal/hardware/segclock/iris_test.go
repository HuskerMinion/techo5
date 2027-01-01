//go:build iris

package segclock

import (
	"maps"
	"testing"
)

// irisLit gives a clock whose writes land in the map returned: the registers that are lit.
func irisLit(t *testing.T) (*Clock, map[byte]byte) {
	t.Helper()
	was := irisWrite
	t.Cleanup(func() { irisWrite = was })
	lit := map[byte]byte{}
	irisWrite = func(reg, val byte) error {
		if val == 0 {
			delete(lit, reg)
		} else {
			lit[reg] = val
		}
		return nil
	}
	return &Clock{alt: &irisClock{}}, lit
}

func want(level byte, regs ...byte) map[byte]byte {
	m := map[byte]byte{}
	for _, r := range regs {
		m[r] = level
	}
	return m
}

// plain is a face with nothing but what the caller adds: -1 is none for these.
func plain(f Face) Face {
	f.Weekday, f.WeatherIcon, f.WeatherIcon2, f.PM = -1, -1, -1, -1
	return f
}

func TestIrisFaceLightsItsRegisters(t *testing.T) {
	sunday, rain := plain(Face{}), plain(Face{})
	sunday.Weekday = 0
	rain.WeatherIcon, rain.WeatherIcon2 = WeatherIconsFor("pouring")
	rain.Rain = IsRain("pouring")
	am, pm := plain(Face{}), plain(Face{})
	am.PM, pm.PM = 0, 1

	for _, c := range []struct {
		name string
		face Face
		want map[byte]byte
	}{
		{"nothing", plain(Face{}), want(9)},
		{"a 1 in the last place, with the colon", plain(Face{Text: "1", Colon: true}), want(9, 0x44, 0x54, 0x4a, 0x5a)},
		{"the alarm dot", plain(Face{Alarm: true}), want(9, 0x6a)},
		{"Sunday", sunday, want(9, 0x69)},
		{"AM", am, want(9, 0x3a)},
		{"PM", pm, want(9, 0x2a)},
		{"pouring: rain and the warning", rain, want(9, 0x0a, 0x0b)},
		{"minus 1 °C", plain(Face{Temperature: "1", Negative: true, Celsius: true}), want(9, 0x48, 0x58, 0x5c, 0x1c)},
		{"101 °F", plain(Face{Temperature: " 1", Hundred: true}), want(9, 0x48, 0x58, 0x3c, 0x4c, 0x2c)},
		{"humidity", plain(Face{Humidity: "11"}), want(9, 0x45, 0x55, 0x46, 0x56, 0x6c)},
	} {
		clock, lit := irisLit(t)
		if err := clock.ShowFace(c.face, 9); err != nil {
			t.Fatal(err)
		}
		if !maps.Equal(lit, c.want) {
			t.Errorf("%s: lit %x, want %x", c.name, lit, c.want)
		}
	}
}

// What the face before lit and this one does not goes dark, and Off leaves nothing lit.
func TestIrisFaceReplacesTheOneBefore(t *testing.T) {
	clock, lit := irisLit(t)
	f := plain(Face{Text: "1234", Colon: true, Alarm: true, Temperature: "21", Humidity: "40", Rain: true, Thunder: true})
	f.Weekday, f.PM = 3, 1
	for _, face := range []Face{f, plain(Face{Alarm: true})} {
		if err := clock.ShowFace(face, 9); err != nil {
			t.Fatal(err)
		}
	}
	if !maps.Equal(lit, want(9, 0x6a)) {
		t.Errorf("after the second face %x is lit, want the alarm dot alone", lit)
	}
	_ = clock.ShowFace(f, 9)
	_ = clock.Off()
	if len(lit) != 0 {
		t.Errorf("Off left %x lit", lit)
	}
}

// A Frame of the four-digit readout has no weekday, weather or AM and PM: none may light.
func TestIrisFrameLightsOnlyTheTime(t *testing.T) {
	clock, lit := irisLit(t)
	if err := clock.Show(Face{Text: "   1", Alarm: true}.Frame(200)); err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(lit, want(200, 0x44, 0x54, 0x6a)) {
		t.Errorf("lit %x, want the 1 and the alarm dot", lit)
	}
}

// Home Assistant's conditions by day and by night are the same icon.
func TestIrisWeatherIcons(t *testing.T) {
	for _, c := range []struct {
		condition     string
		one, two      int
		rain, thunder bool
	}{
		{"sunny", wxSunny, -1, false, false},
		{"clear-night", wxSunny, -1, false, false},
		{"partlycloudy", wxSunny, wxCloudy, false, false},
		{"partlycloudy-night", wxSunny, wxCloudy, false, false},
		{"rainy", -1, -1, true, false},
		{"lightning-rainy", -1, -1, true, true},
		{"unknown", -1, -1, false, false},
		{"", -1, -1, false, false},
	} {
		one, two := WeatherIconsFor(c.condition)
		if one != c.one || two != c.two || IsRain(c.condition) != c.rain || IsThunder(c.condition) != c.thunder {
			t.Errorf("%q: icons %d and %d, rain %v, thunder %v", c.condition, one, two, IsRain(c.condition), IsThunder(c.condition))
		}
	}
}
