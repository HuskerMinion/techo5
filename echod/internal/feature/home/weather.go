package home

import (
	"log/slog"
	"slices"
	"strings"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/hastate"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
)

// The weather source: which weather entity the clock and the forecast page show. A new device shows
// Home Assistant's own forecast (config.DefaultWeather); a station of your own, a Tempest or any
// other weather.* entity, is picked on the device, from the "Weather source" select, or with the
// home_weather action, and stays picked.

// weatherNone is the option for no weather, as the select and the screen say it.
const weatherNone = "None"

// sourcesEvery is how often the list of weather entities is asked for again, with a token. Also when the
// screen's picker opens (RefreshWeatherSources), so an integration added in Home Assistant (#985) is
// offered on the screen and in Home Assistant's select within a minute, not hours later.
const sourcesEvery = time.Hour

func (f *Feature) buildWeatherSelect() {
	f.weatherSel = &esphome.Select{
		Base: esphome.Base{
			ObjectID: "weather_source",
			Name:     "Weather source",
			Icon:     "mdi:weather-partly-cloudy",
			Category: esphome.CategoryConfig,
		},
		Options:   weatherOptions(config.Get().Home),
		OnCommand: func(v string) { f.ChooseWeather(optionEntity(v)) },
	}
	f.weatherOpts = component.NewOptions(f.weatherSel)
}

// Entities is the weather source select, what the radio is playing and what is played to the device,
// plus the radar source's and the slideshow's own on a device with a screen to show them on, and the
// camera view's where it can play a camera's stream (cameraStreamHere).
func (f *Feature) Entities() []esphome.Entity {
	out := f.entities()
	if cameraStreamHere {
		return out
	}
	return slices.DeleteFunc(out, func(e esphome.Entity) bool { return e == f.cameraSoundSw || e == f.cameraLiveSw })
}

func (f *Feature) entities() []esphome.Entity {
	if hasScreen && !hasLyrics {
		return []esphome.Entity{f.weatherSel, f.followSel, f.radarSel, f.alertsSw, f.cameraSoundSw, f.cameraLiveSw, f.slideshowSel, f.slideshowOverlaySel, f.slideshowAtSel, f.slideshowIdleNum,
			f.slideshowEveryNum, f.slideshowShuffleSw, f.slideshowSubfoldersSw, f.slideshowArtSel, f.slideshowWholeSw, f.slideshowFolderTxt,
			f.slideshowSourceTxt, f.slideshowSourcesTxt, f.slideshowExcludeTxt, f.slideshowScanTxt,
			f.slideshowCaptionSw, f.slideshowWeatherSw, f.slideshowCountdownSw, f.slideshowMemoriesSw, f.immichFavoritesSw, f.immichPersonTxt, f.immichFromTxt, f.immichToTxt,
			f.radioStationTxt, f.radioArtistTxt, f.radioTitleTxt,
			f.nowSourceTxt, f.nowTitleTxt, f.nowArtistTxt, f.nowAlbumTxt, f.nowStateTxt}
	}
	if hasScreen {
		return []esphome.Entity{f.weatherSel, f.followSel, f.lyricsSw, f.radarSel, f.alertsSw, f.cameraSoundSw, f.cameraLiveSw, f.slideshowSel, f.slideshowOverlaySel, f.slideshowAtSel, f.slideshowIdleNum,
			f.slideshowEveryNum, f.slideshowShuffleSw, f.slideshowSubfoldersSw, f.slideshowArtSel, f.slideshowWholeSw, f.slideshowFolderTxt,
			f.slideshowSourceTxt, f.slideshowSourcesTxt, f.slideshowExcludeTxt, f.slideshowScanTxt,
			f.slideshowPairsSw, f.slideshowCaptionSw, f.slideshowWeatherSw, f.slideshowCountdownSw, f.slideshowMemoriesSw, f.immichFavoritesSw, f.immichPersonTxt, f.immichFromTxt, f.immichToTxt,
			f.radioStationTxt, f.radioArtistTxt, f.radioTitleTxt,
			f.nowSourceTxt, f.nowTitleTxt, f.nowArtistTxt, f.nowAlbumTxt, f.nowStateTxt}
	}
	return []esphome.Entity{f.weatherSel, f.radioStationTxt, f.radioArtistTxt, f.radioTitleTxt,
		f.nowSourceTxt, f.nowTitleTxt, f.nowArtistTxt, f.nowAlbumTxt, f.nowStateTxt}
}

// weatherOptions is what the select offers: none, Home Assistant's forecast (unless Home Assistant
// listed its weather entities without it), the one chosen, and every weather entity Home Assistant
// listed when it was last asked.
func weatherOptions(h config.Home) []string {
	opts := []string{weatherNone}
	if len(h.WeatherSources) == 0 || slices.Contains(h.WeatherSources, config.DefaultWeather) {
		opts = append(opts, config.DefaultWeather)
	}
	add := func(id string) {
		if id != "" && roomFor(opts, id) && !slices.Contains(opts, id) {
			opts = append(opts, id)
		}
	}
	add(h.WeatherEntity()) // first, so the cap never leaves it out (roomFor)
	for _, id := range h.WeatherSources {
		add(id)
	}
	return opts
}

// optionEntity is the entity an option names, "" for none.
func optionEntity(v string) string {
	if v == weatherNone {
		return ""
	}
	return strings.TrimSpace(v)
}

// chosenOption is the select's value for a configuration.
func chosenOption(h config.Home) string {
	if e := h.WeatherEntity(); e != "" {
		return e
	}
	return weatherNone
}

// ChooseWeather shows a weather entity, "" for none. The default is saved as the default, so a later
// change of the default follows.
func (f *Feature) ChooseWeather(entity string) {
	var saved string
	switch entity {
	case "":
		saved = config.WeatherOff
	case config.DefaultWeather:
		saved = ""
	default:
		saved = entity
	}
	if saved == config.Get().Home.Weather {
		f.weatherSel.Set(chosenOption(config.Get().Home))
		return // see rewire
	}
	if err := config.Set().Home().Weather(saved); err != nil {
		slog.Warn("home: saving the weather source failed", "err", err)
		f.weatherSel.Set(chosenOption(config.Get().Home)) // as it was: a choice not saved is taken back
		return
	}
	slog.Info("home: weather source", "entity", entity)
	f.mu.Lock()
	f.forecast, f.hourly = nil, nil
	f.mu.Unlock()
	// An entity from the home_weather action may not be offered yet: a value outside the options
	// shows as unknown in Home Assistant. The reconnect below sends the new options.
	f.weatherOpts.Set(weatherOptions(config.Get().Home))
	f.weatherSel.Set(chosenOption(config.Get().Home))
	// A new entity's state is only sent once Home Assistant is asked for it again.
	f.rewire()
}

// NextWeather moves to the next option, for the settings sheet.
func (f *Feature) NextWeather() {
	opts := f.weatherOpts.Get()
	cur := chosenOption(config.Get().Home)
	i := slices.Index(opts, cur)
	f.ChooseWeather(optionEntity(opts[(i+1)%len(opts)]))
}

// WeatherSource is the chosen source as the sheet says it: its name when Home Assistant gave one.
func (f *Feature) WeatherSource() string { return f.weatherName(config.Get().Home.WeatherEntity()) }

// WeatherChoices is what the screen's weather list offers, as the select does: each source's entity
// ("" for none) and its name, with the index of the one in force, or -1.
func (f *Feature) WeatherChoices() (entities, names []string, cur int) {
	cur = -1
	chosen := chosenOption(config.Get().Home)
	for i, o := range f.weatherOpts.Get() {
		e := optionEntity(o)
		entities = append(entities, e)
		names = append(names, f.weatherName(e))
		if o == chosen {
			cur = i
		}
	}
	return entities, names, cur
}

// weatherName is a weather entity as the screen names it: its name when Home Assistant gave one.
func (f *Feature) weatherName(entity string) string {
	if entity == "" {
		return weatherNone
	}
	name, _ := hastate.Get().Value(entity, "friendly_name")
	if name == "" {
		f.mu.Lock()
		for _, e := range f.weathers {
			if e.ID == entity {
				name = e.Name
			}
		}
		f.mu.Unlock()
	}
	if entity == config.DefaultWeather && (name == "" || name == "Forecast Home") {
		return "Home Assistant forecast"
	}
	if name == "" {
		return entity
	}
	return name
}

// RefreshWeatherSources has the list of weather entities asked for again at the next round, which it
// starts now: the screen's picker is opening.
func (f *Feature) RefreshWeatherSources() {
	f.mu.Lock()
	recent := time.Since(f.weathersAt) < sourcesAgain
	if !recent {
		f.weathersAt = time.Time{}
	}
	f.mu.Unlock()
	if !recent {
		f.wake()
	}
}

// sourcesAgain is how soon the picker opening again asks for the list again: not on every open, which on
// a large Home Assistant would read every entity's state each time.
const sourcesAgain = 30 * time.Second

// refreshSources asks Home Assistant which weather entities it has, and offers them. A new list
// only reaches Home Assistant at the next connection, so one is asked for only when it changed.
func (f *Feature) refreshSources() {
	f.mu.Lock()
	due := time.Since(f.weathersAt) > sourcesEvery
	f.mu.Unlock()
	if !due || !hass.Get().Ready() {
		return
	}
	list, err := hass.Get().Entities("weather")
	if err != nil {
		slog.Warn("home: listing weather entities", "err", err)
		return
	}
	f.mu.Lock()
	f.weathers, f.weathersAt = list, time.Now()
	f.mu.Unlock()
	ids := sourceIDs(list)
	if !slices.Equal(ids, config.Get().Home.WeatherSources) {
		if err := config.Set().Home().WeatherSources(ids); err != nil {
			slog.Warn("home: saving the weather sources failed", "err", err)
		}
	}
	opts := weatherOptions(config.Get().Home)
	if !f.weatherOpts.Set(opts) {
		return
	}
	slog.Info("home: weather sources", "options", opts)
	f.rewire()
}

// sourceIDs is the weather entities' IDs in order, so a list Home Assistant gives in another order is
// the same list and the settings are not written again for it.
func sourceIDs(list []hass.Entity) []string {
	ids := make([]string, 0, len(list))
	for _, e := range list {
		ids = append(ids, e.ID)
	}
	slices.Sort(ids)
	return ids
}
