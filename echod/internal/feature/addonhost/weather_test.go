package addonhost

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
)

func TestWeatherReportNotAvailable(t *testing.T) {
	b, _ := json.Marshal(weatherReport(home.Forecasted{}, false))
	if string(b) != `{"available":false}` {
		t.Errorf("%s", b)
	}
}

// What the source did not give is left out, never zero; no place, entity or key is in the answer.
func TestWeatherReportLeavesOutWhatIsUnknown(t *testing.T) {
	at := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	temp := 20.46
	f := home.Forecasted{Source: home.SourceDevice, Fetched: at, PrecipUnit: "mm", Condition: "rainy", Temp: &temp,
		Today: &hass.Day{When: at, High: 24, HasHigh: true, Rain: -1},
		Hours: []hass.Day{
			{When: at.Add(time.Hour), Condition: "rainy", High: 19, HasHigh: true, Rain: 60, Precip: 0.4, HasPrecip: true},
			{When: at.Add(2 * time.Hour), Rain: -1},
		}}
	w := weatherReport(f, true)
	b, _ := json.Marshal(w)
	got := string(b)
	for _, want := range []string{`"available":true`, `"units":"C"`, `"source":"device"`, `"current":{"condition":"rainy","temperature":20.5}`,
		`"today":{"high":24}`, `"precipitation":{"amount":0.4,"unit":"mm"}`, `"rain_chance":60`} {
		if !strings.Contains(got, want) {
			t.Errorf("%s lacks %s", got, want)
		}
	}
	if strings.Contains(got, `"low"`) || strings.Contains(got, `"humidity"`) || strings.Contains(got, `{"time":"`+at.Add(2*time.Hour).Local().Format(time.RFC3339)+`","temperature"`) {
		t.Errorf("an unknown field was given: %s", got)
	}
	if len(w.Hours) != 2 || w.Hours[1].Temperature != nil || w.Hours[1].RainChance != nil || w.Hours[1].Precipitation != nil {
		t.Errorf("hours = %+v", w.Hours)
	}
}

// An amount without a unit is not given: a number alone would be guessed at.
func TestWeatherReportPrecipitationNeedsAUnit(t *testing.T) {
	at := time.Now()
	f := home.Forecasted{Source: home.SourceHomeAssistant, Fahrenheit: true, Fetched: at,
		Hours: []hass.Day{{When: at.Add(time.Hour), Precip: 1, HasPrecip: true, Rain: -1}}}
	w := weatherReport(f, true)
	if w.Units != "F" || w.Hours[0].Precipitation != nil || w.Current != nil || w.Today != nil {
		t.Errorf("w = %+v", w)
	}
}
