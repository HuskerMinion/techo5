package addonapi

import "context"

// Add-on weather ("weather1"): an add-on with the weather.read capability reads the forecast the device
// already has, for a home face or any other add-on that shows the weather, with or without Home
// Assistant. It is read only: nothing is fetched for it and nothing is given of where the device is.

// LevelWeather1 is the catalog requires level for reading the weather (weather.get).
const LevelWeather1 = "weather1"

// CapWeatherRead lets an add-on read the device's current weather and forecast: weather.get, and the
// weather event each time the forecast changes. An ordinary line on the consent screen.
const CapWeatherRead = "weather.read"

// OpWeatherGet is weather.get's op: the weather now.
const OpWeatherGet = "weather.get"

// EventWeather (weather.read) is the weather again, all of it, after the device's forecast changed. At most
// about one is sent each WeatherEventEvery seconds, and one the same as the last is not sent again.
const EventWeather = "weather"

// WeatherEventEvery is the fewest seconds between two weather events.
const WeatherEventEvery = 60

// Where the forecast came from, Weather's Source.
const (
	WeatherHomeAssistant = "home_assistant"
	WeatherDevice        = "device"
)

// WeatherCurrent is the weather now. Condition is Home Assistant's condition name ("sunny", "clear-night",
// "partlycloudy", "cloudy", "rainy", "pouring", "snowy", "snowy-rainy", "fog", "lightning-rainy", "hail",
// ...). A field that is not known is left out.
type WeatherCurrent struct {
	Condition   string   `json:"condition,omitempty"`
	Temperature *float64 `json:"temperature,omitempty"`
	Humidity    *float64 `json:"humidity,omitempty"` // percent
}

// WeatherToday is today's high and low, and the chance of rain in percent. A field that is not known or not
// given is left out.
type WeatherToday struct {
	High       *float64 `json:"high,omitempty"`
	Low        *float64 `json:"low,omitempty"`
	RainChance *int     `json:"rain_chance,omitempty"`
}

// Precipitation is an amount of precipitation, liquid-equivalent: Unit is "mm" or "in".
type Precipitation struct {
	Amount float64 `json:"amount"`
	Unit   string  `json:"unit"`
}

// WeatherHour is one hour of the forecast. Time is RFC 3339, the device's time zone. A field that is not
// known is left out.
type WeatherHour struct {
	Time          string         `json:"time"`
	Temperature   *float64       `json:"temperature,omitempty"`
	Condition     string         `json:"condition,omitempty"`
	RainChance    *int           `json:"rain_chance,omitempty"`
	Precipitation *Precipitation `json:"precipitation,omitempty"`
}

// Weather is weather.get's answer and a weather event's data. Available is false, with nothing else,
// when the device has no forecast or the one it has is older than three hours. Units ("F" or "C") are those
// of every temperature in it. Updated is when the forecast was fetched (RFC 3339), Source which provider it
// came from (WeatherHomeAssistant or WeatherDevice): never the entity, the place, its coordinates or a key.
// Hours is the next three hourly entries from now, fewer where the source gives fewer.
type Weather struct {
	Available bool            `json:"available"`
	Units     string          `json:"units,omitempty"`
	Updated   string          `json:"updated,omitempty"`
	Source    string          `json:"source,omitempty"`
	Current   *WeatherCurrent `json:"current,omitempty"`
	Today     *WeatherToday   `json:"today,omitempty"`
	Hours     []WeatherHour   `json:"hours,omitempty"`
}

// WeatherGet is the weather now, with the weather.read capability (weather1). The weather event says it
// again each time the device's forecast changes; it arrives on Events (Event.Decode).
func (c *Client) WeatherGet(ctx context.Context) (Weather, error) {
	var w Weather
	err := c.Call(ctx, OpWeatherGet, None{}, &w)
	return w, err
}
