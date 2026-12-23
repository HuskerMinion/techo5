package locale

import "testing"

func TestMeteoAlarmWarning(t *testing.T) {
	if got, ok := MeteoAlarmWarning("it", 2, 4); !ok || got != "Allerta gialla per nebbia" {
		t.Errorf("Italian yellow fog: %q %v", got, ok)
	}
	if got, ok := MeteoAlarmWarning("it", 4, 1); !ok || got != "Allerta rossa per vento" {
		t.Errorf("Italian red wind: %q %v", got, ok)
	}
	// No name: green, a level or type MeteoAlarm doesn't have, or a language with no names.
	for _, c := range []struct {
		lang        string
		level, kind int
	}{{"it", 1, 4}, {"it", 5, 4}, {"it", 2, 11}, {"it", 2, 0}, {"en", 2, 4}, {"de", 3, 1}, {"", 2, 4}} {
		if got, ok := MeteoAlarmWarning(c.lang, c.level, c.kind); ok || got != "" {
			t.Errorf("%q level %d type %d: %q, want none", c.lang, c.level, c.kind, got)
		}
	}
}

// Every language listed names every type at every level.
func TestMeteoAlarmWarningsComplete(t *testing.T) {
	kinds := []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 12, 13}
	for lang, names := range meteoAlarmWarnings {
		if len(names) != len(kinds) {
			t.Errorf("%s: %d types, want %d", lang, len(names), len(kinds))
		}
		for _, k := range kinds {
			for level := 2; level <= 4; level++ {
				if _, ok := MeteoAlarmWarning(lang, level, k); !ok {
					t.Errorf("%s: no name for level %d type %d", lang, level, k)
				}
			}
		}
	}
}
