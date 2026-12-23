package serve

import (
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
	s.weather.changed(w, weatherEvery, s.Now, func(v addonapi.Weather) {
		s.emitWith(addonapi.CapWeatherRead, addonapi.EventWeather, v)
	})
}

// ForgetWeather drops the weather last sent, for a device that stops telling it while no add-on is granted
// weather.read: the first weather once one is is sent whatever it is.
func (s *Server) ForgetWeather() {
	s.weather.forget()
}
