package triggers

import "testing"

func TestLithuanianPhrases(t *testing.T) {
	for _, lang := range []string{"lt", MatchAll} {
		for _, heard := range []string{"Kokie orai rytoj?", "Kokia orų prognozė?", "Kiek laipsnių lauke?", "Ar lis rytoj?", "Kokia temperatura lauke?"} {
			if !AboutWeather(heard, lang) {
				t.Errorf("%q missed weather in %q", heard, lang)
			}
		}
		for _, heard := range []string{"Parodyk kritulių radarą", "Parodyk lietaus zemelapi"} {
			if !AboutWeather(heard, lang) || !AboutRadar(heard, lang) {
				t.Errorf("%q missed radar in %q", heard, lang)
			}
		}
	}
	for _, heard := range []string{"Nustatyk temperatūrą kambaryje", "Paleisk lietaus garsus", "Kokia Lietuvos sostinė?"} {
		if AboutWeather(heard, "lt") {
			t.Errorf("%q unexpectedly opened weather", heard)
		}
	}
	if !AboutGoingHome("Grįžk prie laikrodžio", "lt") || !AboutCamera("Parodyk kamerą", "lt") {
		t.Error("Lithuanian clock or camera page not recognized")
	}
}
