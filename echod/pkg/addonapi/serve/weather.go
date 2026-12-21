package serve

import (
	"bytes"
	"encoding/json"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// Add-on weather ("weather1"): the forecast the device already has, read only. The device says its
// weather (WeatherChanged) each time the forecast may have changed; who is told, how often, and that a
// weather the same as the last sent is not sent again is worked out here, so the fake daemon's add-on is
// told exactly what a device's would be. Nothing is fetched, logged or written for it.

// WeatherReader is what the device answers weather.get with. A Device that is not one answers it
// unavailable.
type WeatherReader interface {
	// Weather is the weather and forecast now; Available false, and nothing else, when there is none or it
	// is stale.
	Weather() addonapi.Weather
}

// weatherEvery is how often the weather event may go: a change inside it is held and the latest sent when
// it has passed. A variable for tests.
var weatherEvery = addonapi.WeatherEventEvery * time.Second

// weatherFeed is the server's weather state, under its own mu.
type weatherFeed struct {
	mu   sync.Mutex
	last []byte // the weather last sent
	at   time.Time
	held *addonapi.Weather // the latest since, waiting for weatherEvery to pass
	wait *time.Timer
	gen  uint64 // the timer's own number: one that fired after it was stopped finds another and does nothing
}

// weatherGet is weather.get's answer.
func (s *Server) weatherGet() (any, error) {
	r, ok := s.Device.(WeatherReader)
	if !ok {
		return nil, addonapi.Errorf(addonapi.CodeUnavailable, "this device does not say the weather")
	}
	return r.Weather(), nil
}

// WeatherChanged is the device's weather after its forecast may have changed, for the add-ons granted
// weather.read: at most one each weatherEvery, the latest of that stretch, and none the same as the last
// sent.
func (s *Server) WeatherChanged(w addonapi.Weather) {
	b, err := json.Marshal(w)
	if err != nil {
		return
	}
	f := &s.weather
	now := s.Now()
	f.mu.Lock()
	if f.held == nil && bytes.Equal(b, f.last) {
		f.mu.Unlock()
		return
	}
	if f.wait == nil && (f.at.IsZero() || now.Sub(f.at) >= weatherEvery) {
		f.last, f.at = b, now
		f.mu.Unlock()
		s.emitWith(addonapi.CapWeatherRead, addonapi.EventWeather, w)
		return
	}
	held := w
	f.held = &held
	if f.wait == nil {
		f.gen++
		gen := f.gen
		f.wait = time.AfterFunc(max(weatherEvery-now.Sub(f.at), 0), func() { s.weatherFlush(gen) })
	}
	f.mu.Unlock()
}

// weatherFlush sends the weather held back for weatherEvery, unless it came back to what was sent.
func (s *Server) weatherFlush(gen uint64) {
	f := &s.weather
	f.mu.Lock()
	if f.wait == nil || f.gen != gen {
		// stopped by ForgetWeather after it fired, perhaps with another wait armed since: that one is not ours
		f.mu.Unlock()
		return
	}
	held := f.held
	f.held, f.wait = nil, nil
	if held == nil {
		f.mu.Unlock()
		return
	}
	b, err := json.Marshal(*held)
	if err != nil || bytes.Equal(b, f.last) {
		f.mu.Unlock()
		return
	}
	f.last, f.at = b, s.Now()
	f.mu.Unlock()
	s.emitWith(addonapi.CapWeatherRead, addonapi.EventWeather, *held)
}

// ForgetWeather drops the weather last sent, for a device that stops telling it while no add-on is granted
// weather.read: the first weather once one is is sent whatever it is.
func (s *Server) ForgetWeather() {
	f := &s.weather
	f.mu.Lock()
	defer f.mu.Unlock()
	f.last, f.at = nil, time.Time{}
	f.held = nil
	if f.wait != nil {
		f.wait.Stop()
		f.wait = nil
	}
}
