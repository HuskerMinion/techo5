package openmeteo

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Every WMO code lands on a condition the screen can draw, and night is night.
func TestConditionNamesWhatTheScreenDraws(t *testing.T) {
	known := map[string]bool{"sunny": true, "clear-night": true, "partlycloudy": true, "cloudy": true, "rainy": true,
		"pouring": true, "lightning-rainy": true, "snowy": true, "snowy-rainy": true, "hail": true, "fog": true, "exceptional": true}
	for _, code := range []int{0, 1, 2, 3, 45, 48, 51, 53, 55, 56, 57, 61, 63, 65, 66, 67, 71, 73, 75, 77, 80, 81, 82, 85, 86, 95, 96, 99} {
		for _, day := range []bool{true, false} {
			if c := Condition(code, day); !known[c] || c == "exceptional" {
				t.Errorf("code %d day %v: %q", code, day, c)
			}
		}
	}
	if Condition(0, false) != "clear-night" || Condition(0, true) != "sunny" {
		t.Error("a clear night is not a clear day")
	}
}

// The forecast is read the way Open-Meteo sends it, a missing chance of rain as unknown.
func TestForecastReadsTheAnswer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("temperature_unit") != "fahrenheit" {
			t.Errorf("asked in %q", r.URL.Query().Get("temperature_unit"))
		}
		if r.URL.Query().Get("precipitation_unit") != "inch" || !strings.Contains(r.URL.Query().Get("hourly"), "precipitation_probability") {
			t.Errorf("asked for precipitation_unit=%q hourly=%q", r.URL.Query().Get("precipitation_unit"), r.URL.Query().Get("hourly"))
		}
		_, _ = w.Write([]byte(`{"current":{"temperature_2m":44.8,"weather_code":51,"is_day":0,"relative_humidity_2m":81},
		 "hourly":{"time":["2026-09-29T10:00","2026-09-29T11:00","2026-09-29T12:00"],"temperature_2m":[44,45.5,46],
		 "weather_code":[61,3,null],"is_day":[1,1,1],"precipitation_probability":[70,null,10],"precipitation":[0.04,null,0]},
		 "daily":{"time":["2026-09-29","2026-09-30"],"weather_code":[81,85],"temperature_2m_max":[54.1,40],
		 "temperature_2m_min":[41,35.7],"precipitation_probability_max":[41,null]}}`))
	}))
	defer srv.Close()
	old := forecastURL
	forecastURL = srv.URL
	defer func() { forecastURL = old }()

	now, days, err := Forecast(context.Background(), 61.2, -149.9, true, 2)
	if err != nil {
		t.Fatal(err)
	}
	if now.Condition != "rainy" || now.Temp != 44.8 {
		t.Errorf("now = %+v", now)
	}
	if !now.HasHumid || now.Humidity != 81 || len(now.Hours) != 3 {
		t.Fatalf("humidity or hours: %+v", now)
	}
	if h := now.Hours[0]; h.Condition != "rainy" || h.Rain != 70 || !h.HasPrecip || h.Precip != 0.04 {
		t.Errorf("hour 0 = %+v", h)
	}
	if h := now.Hours[1]; h.Condition != "cloudy" || h.Rain != -1 || h.HasPrecip {
		t.Errorf("hour 1 (gaps left unknown) = %+v", h)
	}
	if h := now.Hours[2]; h.Condition != "" || h.Rain != 10 || !h.HasPrecip {
		t.Errorf("hour 2 = %+v", h)
	}
	if PrecipUnit(true) != "in" || PrecipUnit(false) != "mm" {
		t.Error("precipitation unit")
	}
	if len(days) != 2 || days[0].High != 54.1 || days[0].Rain != 41 || days[1].Condition != "snowy" || days[1].Rain != -1 {
		t.Errorf("days = %+v", days)
	}
}
