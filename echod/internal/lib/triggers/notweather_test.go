package triggers

import "testing"

// NotWeather's words count as words, not inside a place's name: "in here" in Hereford and "room" in
// Broomfield took the forecast away from real weather questions. Plurals, a room's name with "room" at
// its end (bedroom, bathroom, sunroom: #900) and German compounds still count.
func TestNotWeatherMatchesWords(t *testing.T) {
	for lang, heard := range map[string][]string{
		"en": {"what's the weather in Hereford", "weather in Broomfield", "will it rain in Officer, Victoria",
			"what's the forecast for Kitchener", "temperature in Fridgeville", "temperature in Broomfield",
			"weather in Officer", "is it going to snow in Hereford"},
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
			"how cold is the freezer", "what's the temperature in the kitchen?",
			"what's the temperature in the bedroom", "how cold is it in the bathroom", "temperature in the sunroom",
			"what's the temperature in the kitchenette", "how warm are the bedrooms"},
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
		h, w         string
		left, plural bool
		want         bool
	}{
		{"in here", "in here", true, false, true},
		{"weather in hereford", "in here", true, false, false},
		{"broomfield", "room", false, true, false},
		{"the bedroom", "room", false, true, true},
		{"the bedroom", "room", true, true, false},
		{"the rooms", "room", true, true, true},
		{"the rooms", "room", true, false, false},
		{"room room", "room", true, false, true},
		{"broom room", "room", true, false, true},
		{"kitchener", "kitchen", false, true, false},
		{"wetter im hausruck", "im haus", true, false, false},
		{"es im haus?", "im haus", true, false, true},
	} {
		if got := hasWord(c.h, c.w, c.left, c.plural); got != c.want {
			t.Errorf("hasWord(%q, %q, %v, %v) = %v, want %v", c.h, c.w, c.left, c.plural, got, c.want)
		}
	}
}
