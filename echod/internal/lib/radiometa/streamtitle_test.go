package radiometa

import "testing"

func TestFromStreamTitle(t *testing.T) {
	for _, c := range []struct {
		raw, station  string
		artist, title string
	}{
		{"Bleachers - Merry Christmas, Please Don't Call", "Radio Nowy Świat", "Bleachers", "Merry Christmas, Please Don't Call"},
		{"ESKA Warszawa: Vito Bambino - Mimo Najlepszych Chęci", "Eska Warszawa", "Vito Bambino", "Mimo Najlepszych Chęci"},
		{"\ufeffSARSA - CZY BĘDZIEMY SIĘ PAMIĘTAĆ?", "ZET Same Hity", "SARSA", "CZY BĘDZIEMY SIĘ PAMIĘTAĆ?"},
		{"LMFAO, LAUREN BENNETT, GOONROCK - PARTY ROCK ANTHEM", "ZET Dance", "LMFAO, LAUREN BENNETT, GOONROCK", "PARTY ROCK ANTHEM"},
		{"Artist - Title - Remix", "X", "Artist", "Title - Remix"},
		{"Radio 357 - Najlepszy radiowy adres na świecie!", "Radio 357", "", "Najlepszy radiowy adres na świecie!"},
		{"", "RMF FM", "", ""},
		{"RMF FM", "RMF FM", "", ""},
		{"rmf fm ", "RMF FM", "", ""},
		{"Najlepsza muzyka", "Station", "", "Najlepsza muzyka"},
		{" - Title", "Station", "", "Title"},
		{"Artist - ", "Station", "", "Artist"},
		{"Station: ", "Station", "", ""},
		{"Station – Poranek", "Station", "", "Poranek"},
		{"Stationary - Song", "Station", "Stationary", "Song"},
	} {
		now, ok := FromStreamTitle(c.raw, c.station)
		if now.Artist != c.artist || now.Title != c.title || ok != (c.title != "") {
			t.Errorf("%q on %q: %q - %q %v, want %q - %q", c.raw, c.station, now.Artist, now.Title, ok, c.artist, c.title)
		}
	}
}
