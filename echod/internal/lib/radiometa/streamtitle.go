package radiometa

import "strings"

// A station playing on the device itself can name its songs in its own stream (the StreamTitle that
// feature/media reads): "Artist - Title", the way every internet radio player shows it. Between songs
// stations put other words there, as they do in RDS radio text: the programme, a slogan, the news.
// Those are shown too, as a line with no artist; only an empty title, or the station's bare name, is
// nothing to show.

// FromStreamTitle is what a station's StreamTitle says is on; ok is false when it says nothing. station
// is the station's name in the list: a title that starts with it followed by a colon or a dash
// ("ESKA Warszawa: Artist - Title", "Radio 357 - a slogan") is what comes after it.
func FromStreamTitle(raw, station string) (now Now, ok bool) {
	s := strings.TrimSpace(strings.TrimPrefix(raw, "\ufeff"))
	station = strings.TrimSpace(station)
	if station != "" && len(s) >= len(station) && strings.EqualFold(s[:len(station)], station) {
		rest := strings.TrimLeft(s[len(station):], " ")
		for _, sep := range []string{":", "-", "–", "|"} {
			if r, found := strings.CutPrefix(rest, sep); found {
				s = strings.TrimSpace(r)
				break
			}
		}
		if rest == "" {
			s = ""
		}
	}
	if s == "" {
		return Now{}, false
	}
	artist, title, found := strings.Cut(s, " - ")
	artist, title = strings.TrimSpace(artist), strings.TrimSpace(title)
	if !found || artist == "" || title == "" {
		return Now{Title: strings.Trim(s, " -")}, strings.Trim(s, " -") != ""
	}
	return Now{Artist: artist, Title: title}, true
}
