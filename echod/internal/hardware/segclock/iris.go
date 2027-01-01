//go:build iris

package segclock

import (
	"os"
	"strings"
	"sync"
)

// The Lenovo Smart Clock Essential (Iris, CD-4N342Y) has an IS31FL3279 at I2C 0x34 that drives
// both the 7-segment clock and 5 RGB LEDs. The kernel exposes it as /dev/LED_Display_cdev,
// written with 2-byte commands {register, brightness}. The register encodes row (segment) in the
// upper nibble and column (position) in the lower: register = row<<4 | column.
//
// Clock digits use columns 1–4, rows 0–6 mapping to segments g,f,e,d,c,b,a:
//   row 0 = g (middle), row 1 = f (top-left), row 2 = e (bottom-left),
//   row 3 = d (bottom), row 4 = c (bottom-right), row 5 = b (top-right), row 6 = a (top)
//
// The colon is at registers 0x4a and 0x5a. The alarm dot is at 0x6a. The readout also has
// weekday indicators (column 9), weather icons (column 0xb), temperature digits (columns 7–8
// plus column 0xc for units), and humidity (columns 5–6).

const irisDevPath = "/dev/LED_Display_cdev"

// irisSegOrder maps techo5's segment bits (a=0 to g=6) to IS31FL3279 rows.
// techo5 font: bit 0=a(top), 1=b(top-right), 2=c(bot-right), 3=d(bot), 4=e(bot-left), 5=f(top-left), 6=g(mid)
// IS31FL3279:  row 6=a(top), 5=b(top-right), 4=c(bot-right), 3=d(bot), 2=e(bot-left), 1=f(top-left), 0=g(mid)
var irisSegOrder = [7]byte{6, 5, 4, 3, 2, 1, 0} // techo5 bit index → IS31FL3279 row

// irisDigitCols maps digit position 0–3 to IS31FL3279 column.
var irisDigitCols = [Digits]byte{1, 2, 3, 4}

// Auxiliary display columns on the IS31FL3279.
const (
	irisColHumid1 byte = 5   // humidity tens digit
	irisColHumid2 byte = 6   // humidity units digit
	irisColTemp1  byte = 7   // temperature tens digit
	irisColTemp2  byte = 8   // temperature units digit
	irisColDay    byte = 9   // weekday indicators (row 6 = Sunday, 5 = Monday, down to 0 = Saturday)
	irisColWx     byte = 0xb // weather icons (rows 0–6)
	irisColUnit   byte = 0xc // temperature unit segments
)

// Weather icon row indices in column 0xb.
const (
	wxSunny  = 5 // row 5 → 0x5b ☀
	wxCloudy = 6 // row 6 → 0x6b ☁
	wxSnowy  = 2 // row 2 → 0x2b ❄
	wxWindy  = 1 // row 1 → 0x1b 💨
	wxFog    = 4 // row 4 → 0x4b 🌫
	wxWarn   = 0 // row 0 → 0x0b ⚠
)

type wxPair struct{ icon1, icon2 int }

var conditionToIcon = map[string]wxPair{
	"sunny":           {wxSunny, -1},
	"clear":           {wxSunny, -1}, // clear-night, as stripDayNight leaves it
	"partlycloudy":    {wxSunny, wxCloudy},
	"cloudy":          {wxCloudy, -1},
	"rainy":           {-1, -1},     // rain uses dedicated 0x0a register
	"pouring":         {-1, wxWarn}, // rain + warn
	"snowy":           {wxSnowy, -1},
	"snowy-rainy":     {wxSnowy, wxCloudy},
	"windy":           {wxWindy, -1},
	"windy-variant":   {wxWindy, wxCloudy},
	"fog":             {wxFog, -1},
	"hail":            {wxSnowy, wxWarn},
	"lightning":       {wxCloudy, -1},
	"lightning-rainy": {-1, -1}, // rain + thunder
	"exceptional":     {wxWarn, -1},
}

// Thunder (0x1a) and Rain (0x0a) are in column 0xa, outside the weather column.
var conditionThunder = map[string]bool{
	"lightning": true, "lightning-rainy": true,
}

var conditionRain = map[string]bool{
	"rainy": true, "pouring": true, "lightning-rainy": true,
}

func stripDayNight(c string) string {
	c, _ = strings.CutSuffix(c, "-night")
	c, _ = strings.CutSuffix(c, "-day")
	return c
}

// WeatherIconsFor returns the IS31FL3279 weather rows for a HA condition.
func WeatherIconsFor(condition string) (int, int) {
	if p, ok := conditionToIcon[stripDayNight(condition)]; ok {
		return p.icon1, p.icon2
	}
	return -1, -1
}

// IsThunder reports whether the condition should light the thunderstorm icon (0x1a).
func IsThunder(condition string) bool {
	return conditionThunder[stripDayNight(condition)]
}

// IsRain reports whether the condition should light the rain icon (0x0a).
func IsRain(condition string) bool {
	return conditionRain[stripDayNight(condition)]
}

// irisClock drives the Iris display through /dev/LED_Display_cdev.
type irisClock struct {
	mu   sync.Mutex
	last *Face
	// level is the current brightness, 0x00–0xff.
	level byte
	// shadow holds the last value written to each register so only changes hit the bus.
	shadow      [256]byte
	shadowValid bool
}

// findIris returns a Clock backed by the IS31FL3279 cdev, or nil if the device is absent.
func findIris() *Clock {
	if _, err := os.Stat(irisDevPath); err != nil {
		return nil
	}
	ic := &irisClock{level: 0xaa}
	ic.init()
	return &Clock{alt: ic}
}

func (ic *irisClock) init() {
	// Clear the entire display first: the stock Lenovo firmware leaves segments lit (AM/PM
	// indicators, weather icons, etc.) that this driver does not know about yet.
	for col := byte(0); col <= 0xc; col++ {
		for row := byte(0); row <= 6; row++ {
			irisWrite(row<<4|col, 0x00)
		}
	}
	irisWrite(0x0a, 0x00) // rain (col a, row 0)
	// Enable display — stock firmware (ledscreen) writes 0x5f, 0x6f.
	// 0x4f shares the address with LED5 Blue (row 4, col 0xf) — clear it
	// explicitly so a stale value from stock firmware or a prior run is gone.
	irisWrite(0x4f, 0x00)
	irisWrite(0x5f, 0xaa)
	irisWrite(0x6f, 0xaa)
	irisWrite(0x8f, 0xaa)
}

// irisWrite is a variable for the tests.
var irisWrite = func(reg, val byte) error {
	return os.WriteFile(irisDevPath, []byte{reg, val}, 0o644)
}

// irisSet writes a register only if its value differs from the shadow, then updates the shadow.
func (ic *irisClock) irisSet(reg, val byte) {
	if ic.shadowValid && ic.shadow[reg] == val {
		return
	}
	irisWrite(reg, val)
	ic.shadow[reg] = val
}

// showFace renders a Face on the Iris display.
func (ic *irisClock) showFace(f Face, level byte) error {
	ic.mu.Lock()
	defer ic.mu.Unlock()
	ic.level = level

	text := []rune(f.Text)
	if len(text) > Digits {
		text = text[len(text)-Digits:]
	}

	// Clock digits (columns 1–4).
	for d, col := range irisDigitCols {
		idx := d - (Digits - len(text))
		var segs uint8
		if idx >= 0 && idx < len(text) {
			segs = font[text[idx]]
		}
		for s := range 7 {
			row := irisSegOrder[s]
			if segs&(1<<s) != 0 {
				ic.irisSet(row<<4|col, level)
			} else {
				ic.irisSet(row<<4|col, 0x00)
			}
		}
	}

	// Colon.
	if f.Colon {
		ic.irisSet(0x4a, level)
		ic.irisSet(0x5a, level)
	} else {
		ic.irisSet(0x4a, 0x00)
		ic.irisSet(0x5a, 0x00)
	}

	// Alarm dot.
	if f.Alarm {
		ic.irisSet(0x6a, level)
	} else {
		ic.irisSet(0x6a, 0x00)
	}

	// Temperature digits (columns 7–8).
	ic.irisSetDigitPair(irisColTemp1, irisColTemp2, f.Temperature, level)

	// Temperature unit (column 0xc).
	celsiusOn := f.Temperature != "" && f.Celsius
	fahrenOn := f.Temperature != "" && !f.Celsius
	percentOn := f.Humidity != ""
	for row := byte(0); row <= 6; row++ {
		var v byte
		switch row {
		case 1:
			if celsiusOn {
				v = level
			}
		case 2:
			if fahrenOn {
				v = level
			}
		case 3, 4: // the two segments of the 1 before the digits
			if f.Temperature != "" && f.Hundred {
				v = level
			}
		case 5: // the minus sign
			if f.Temperature != "" && f.Negative {
				v = level
			}
		case 6:
			if percentOn {
				v = level
			}
		}
		ic.irisSet(row<<4|irisColUnit, v)
	}

	// Humidity digits (columns 5–6).
	ic.irisSetDigitPair(irisColHumid1, irisColHumid2, f.Humidity, level)

	// AM/PM.
	if f.PM == 1 {
		ic.irisSet(0x2a, level)
	} else {
		ic.irisSet(0x2a, 0x00)
	}
	if f.PM == 0 {
		ic.irisSet(0x3a, level)
	} else {
		ic.irisSet(0x3a, 0x00)
	}

	// Weekday (column 9).
	for row := byte(0); row <= 6; row++ {
		if f.Weekday >= 0 && row == byte(6-f.Weekday) {
			ic.irisSet(row<<4|irisColDay, level)
		} else {
			ic.irisSet(row<<4|irisColDay, 0x00)
		}
	}

	// Weather icons (column 0xb): up to two icons lit simultaneously.
	for row := byte(0); row <= 6; row++ {
		if (f.WeatherIcon >= 0 && row == byte(f.WeatherIcon)) ||
			(f.WeatherIcon2 >= 0 && row == byte(f.WeatherIcon2)) {
			ic.irisSet(row<<4|irisColWx, level)
		} else {
			ic.irisSet(row<<4|irisColWx, 0x00)
		}
	}
	// Thunderstorm (0x1a) and Rain (0x0a) — column 0xa, outside weather column.
	if f.Thunder {
		ic.irisSet(0x1a, level)
	} else {
		ic.irisSet(0x1a, 0x00)
	}
	if f.Rain {
		ic.irisSet(0x0a, level)
	} else {
		ic.irisSet(0x0a, 0x00)
	}

	ic.shadowValid = true
	ic.last = &f
	return nil
}

// irisSetDigitPair writes a two-character digit string to two adjacent 7-segment columns,
// skipping registers whose value has not changed.
func (ic *irisClock) irisSetDigitPair(col1, col2 byte, text string, level byte) {
	cols := [2]byte{col1, col2}
	runes := []rune(text)
	if len(runes) == 1 {
		runes = []rune{' ', runes[0]}
	}
	for i, col := range cols {
		var segs uint8
		if i < len(runes) {
			segs = font[runes[i]]
		}
		for s := range 7 {
			row := irisSegOrder[s]
			if segs&(1<<s) != 0 {
				ic.irisSet(row<<4|col, level)
			} else {
				ic.irisSet(row<<4|col, 0x00)
			}
		}
	}
}

// show renders a raw LP5036-style Frame by reverse-engineering the Face from the known LED id
// layout and rendering it on the Iris display.
func (ic *irisClock) show(f Frame) error {
	allDark := true
	for _, v := range f {
		if v != 0 {
			allDark = false
			break
		}
	}
	if allDark {
		return ic.off()
	}

	var level byte
	text := make([]rune, Digits)
	for d := range Digits {
		at := digitIDs[d]
		var segs uint8
		for s := range 7 {
			if f[at+s] > 0 {
				segs |= 1 << s
				if f[at+s] > level {
					level = f[at+s]
				}
			}
		}
		found := false
		for r, bits := range font {
			if bits == segs {
				text[d] = r
				found = true
				break
			}
		}
		if !found {
			text[d] = ' '
		}
	}
	face := Face{
		Text:  string(text),
		Colon: f[colonIDs[0]] > 0 || f[colonIDs[1]] > 0,
		Alarm: f[AlarmDot] > 0,
		Timer: f[TimerDot] > 0,
		// A Frame has none of these.
		Weekday: -1, WeatherIcon: -1, WeatherIcon2: -1, PM: -1,
	}
	if level == 0 {
		level = 0xaa
	}
	return ic.showFace(face, level)
}

// off darkens the entire display: time, colon, alarm dot, and all auxiliary areas.
func (ic *irisClock) off() error {
	ic.mu.Lock()
	defer ic.mu.Unlock()
	allCols := []byte{1, 2, 3, 4, irisColHumid1, irisColHumid2, irisColTemp1, irisColTemp2, irisColDay, irisColWx, irisColUnit}
	for _, col := range allCols {
		for row := byte(0); row <= 6; row++ {
			irisWrite(row<<4|col, 0x00)
		}
	}
	irisWrite(0x0a, 0x00) // rain
	irisWrite(0x1a, 0x00) // thunderstorm
	irisWrite(0x2a, 0x00) // PM
	irisWrite(0x3a, 0x00) // AM
	irisWrite(0x4a, 0x00) // colon lower
	irisWrite(0x5a, 0x00) // colon upper
	irisWrite(0x6a, 0x00) // alarm
	ic.shadowValid = false
	ic.last = nil
	return nil
}
