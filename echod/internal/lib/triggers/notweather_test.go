package triggers

import "testing"

// NotWeather's words count as words, not inside a place's name: "in here" in Hereford and "room" in
// Broomfield took the forecast away from real weather questions. Plurals and German compounds still count.
func TestNotWeatherMatchesWords(t *testing.T) {
	for lang, heard := range map[string][]string{
		"en": {"what's the weather in Hereford", "weather in Broomfield", "will it rain in Officer, Victoria",
			"what's the forecast for Kitchener", "temperature in Fridgeville"},
		"de": {"Wie ist das Wetter im Hausruck?"},
		"":   {"what's the weather in Hereford", "weather in Broomfield"},
	} {
		for _, h := range heard {
			if !AboutWeather(h, lang) {
				t.Errorf("%q under %q missed the forecast", h, lang)
			}
		}
	}
	for lang, heard := range map[string][]string{
		"en": {"play the sounds of rain", "what's the temperature in here", "temperature in the rooms upstairs",
			"how cold is the freezer", "what's the temperature in the kitchen?"},
		"de": {"Wie warm ist es im Wohnzimmer?", "Wie warm ist es im Haus?", "Zimmertemperatur bitte"},
		"":   {"what's the temperature in here", "Wie warm ist es im Wohnzimmer?"},
	} {
		for _, h := range heard {
			if AboutWeather(h, lang) {
				t.Errorf("%q under %q opened the forecast", h, lang)
			}
		}
	}
}

func TestHasWord(t *testing.T) {
	for _, c := range []struct {
		h, w   string
		plural bool
		want   bool
	}{
		{"in here", "in here", false, true},
		{"weather in hereford", "in here", false, false},
		{"broomfield", "room", true, false},
		{"the rooms", "room", true, true},
		{"the rooms", "room", false, false},
		{"room room", "room", false, true},
		{"broom room", "room", false, true},
		{"wetter im hausruck", "im haus", false, false},
		{"es im haus?", "im haus", false, true},
	} {
		if got := hasWord(c.h, c.w, c.plural); got != c.want {
			t.Errorf("hasWord(%q, %q, %v) = %v, want %v", c.h, c.w, c.plural, got, c.want)
		}
	}
}
