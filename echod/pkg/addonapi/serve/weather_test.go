package serve

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

type weatherDevice struct {
	*fakeDevice
	w addonapi.Weather
}

func (d weatherDevice) Weather() addonapi.Weather { return d.w }

func sampleWeather(temp float64) addonapi.Weather {
	hi, lo, rain := 71.0, 52.0, 30
	amount := 0.02
	return addonapi.Weather{Available: true, Units: "F", Updated: "2026-12-20T10:00:00-06:00", Source: addonapi.WeatherDevice,
		Current: &addonapi.WeatherCurrent{Condition: "partlycloudy", Temperature: &temp},
		Today:   &addonapi.WeatherToday{High: &hi, Low: &lo, RainChance: &rain},
		Hours: []addonapi.WeatherHour{{Time: "2026-12-20T11:00:00-06:00", Temperature: &temp, Condition: "rainy",
			Precipitation: &addonapi.Precipitation{Amount: amount, Unit: "in"}}}}
}

// weather.get needs weather.read, and the weather event goes only to an add-on granted it.
func TestWeatherNeedsItsCapability(t *testing.T) {
	r := newRig(t, voiceGrant(addonapi.CapTimers))
	r.s.Device = weatherDevice{fakeDevice: r.d, w: sampleWeather(60)}
	c := r.dial()
	if _, err := c.WeatherGet(ctx(t)); code(err) != addonapi.CodeDenied {
		t.Errorf("weather.get: %v", err)
	}
	r.s.WeatherChanged(sampleWeather(60))
	noEvent(t, c, addonapi.EventWeather, 30*time.Millisecond)
}

// A device that does not say the weather answers unavailable.
func TestWeatherUnavailableWithoutAReader(t *testing.T) {
	r := newRig(t, voiceGrant(addonapi.CapWeatherRead))
	c := r.dial()
	if _, err := c.WeatherGet(ctx(t)); code(err) != addonapi.CodeUnavailable {
		t.Errorf("weather.get: %v", err)
	}
}

// weather.get answers what the device has, fields not known left out, and none says only available false.
func TestWeatherGet(t *testing.T) {
	r := newRig(t, voiceGrant(addonapi.CapWeatherRead))
	d := weatherDevice{fakeDevice: r.d, w: sampleWeather(60)}
	r.s.Device = d
	c := r.dial()
	got, err := c.WeatherGet(ctx(t))
	if err != nil || !got.Available || got.Current == nil || *got.Current.Temperature != 60 || got.Today == nil || len(got.Hours) != 1 {
		t.Fatalf("weather.get: %+v %v", got, err)
	}
	r.s.Device = weatherDevice{fakeDevice: r.d}
	var raw json.RawMessage
	if err := c.Call(ctx(t), addonapi.OpWeatherGet, addonapi.None{}, &raw); err != nil || strings.TrimSpace(string(raw)) != `{"available":false}` {
		t.Errorf("without a forecast: %s %v", raw, err)
	}
}

// The weather event is sent at once the first time, a change inside the pause is held and the latest of
// them sent when it is over, and the same weather again is not sent.
func TestWeatherEventIsCoalesced(t *testing.T) {
	old := weatherEvery
	weatherEvery = 150 * time.Millisecond
	defer func() { weatherEvery = old }()
	r := newRig(t, voiceGrant(addonapi.CapWeatherRead))
	c := r.dial()
	start := time.Now()
	r.s.WeatherChanged(sampleWeather(60))
	var w addonapi.Weather
	if err := nextEvent(t, c, addonapi.EventWeather).Decode(&w); err != nil || *w.Current.Temperature != 60 {
		t.Fatalf("first: %+v %v", w, err)
	}
	r.s.WeatherChanged(sampleWeather(60)) // the same: nothing
	r.s.WeatherChanged(sampleWeather(61))
	r.s.WeatherChanged(sampleWeather(62))
	if err := nextEvent(t, c, addonapi.EventWeather).Decode(&w); err != nil || *w.Current.Temperature != 62 {
		t.Fatalf("held: %+v %v", w, err)
	}
	if time.Since(start) < 120*time.Millisecond {
		t.Errorf("the held weather was sent after %v", time.Since(start))
	}
	noEvent(t, c, addonapi.EventWeather, 250*time.Millisecond)

	// Forgotten, the same weather is sent again.
	r.s.ForgetWeather()
	r.s.WeatherChanged(sampleWeather(62))
	if err := nextEvent(t, c, addonapi.EventWeather).Decode(&w); err != nil || *w.Current.Temperature != 62 {
		t.Errorf("after forgetting: %+v %v", w, err)
	}
}

// A flush whose timer ForgetWeather stopped too late (it had fired and waited for the lock) finds another
// wait armed since and leaves it alone: the new held weather goes at its own time, not at once.
func TestAStaleWeatherFlushLeavesTheNextWaitAlone(t *testing.T) {
	old := weatherEvery
	weatherEvery = time.Hour
	defer func() { weatherEvery = old }()
	r := newRig(t, voiceGrant(addonapi.CapWeatherRead))
	c := r.dial()
	r.s.WeatherChanged(sampleWeather(60))
	if err := nextEvent(t, c, addonapi.EventWeather).Decode(new(addonapi.Weather)); err != nil {
		t.Fatal(err)
	}
	r.s.WeatherChanged(sampleWeather(61)) // held, a wait armed
	r.s.weather.mu.Lock()
	stale := r.s.weather.gen
	r.s.weather.mu.Unlock()
	r.s.ForgetWeather()
	r.s.WeatherChanged(sampleWeather(62)) // sent at once (forgotten)
	if err := nextEvent(t, c, addonapi.EventWeather).Decode(new(addonapi.Weather)); err != nil {
		t.Fatal(err)
	}
	r.s.WeatherChanged(sampleWeather(63))                                                       // held again, a new wait armed
	r.s.weather.flush(stale, r.s.Now, func(addonapi.Weather) { t.Error("the old timer sent") }) // the old timer's callback, late
	noEvent(t, c, addonapi.EventWeather, 150*time.Millisecond)
	r.s.weather.mu.Lock()
	defer r.s.weather.mu.Unlock()
	if r.s.weather.wait == nil || r.s.weather.held == nil {
		t.Fatal("the stale flush took the new wait's weather")
	}
}
