package radiometa

import "strings"

// A station playing on the device itself can name its songs in its own stream (the StreamTitle that
// feature/media reads): "Artist - Title", the way every internet radio player shows it. Stations put
// other things there too, which are not a song: nothing, their own name, a slogan after their name.

// FromStreamTitle is the song a station's StreamTitle names; ok is false when it names none. station
// is the station's name in the list: a title that starts with it followed by a colon ("ESKA Warszawa:
// Artist - Title") is the song after it, and a title whose artist is the station ("Radio 357 - the
// best address on the radio") is no song.
func FromStreamTitle(raw, station string) (now Now, ok bool) {
	s := strings.TrimSpace(strings.TrimPrefix(raw, "\ufeff"))
	station = strings.TrimSpace(station)
	if station != "" && len(s) > len(station) && strings.EqualFold(s[:len(station)], station) {
		if rest, found := strings.CutPrefix(strings.TrimLeft(s[len(station):], " "), ":"); found {
			s = strings.TrimSpace(rest)
		}
	}
	artist, title, found := strings.Cut(s, " - ")
	artist, title = strings.TrimSpace(artist), strings.TrimSpace(title)
	if !found || artist == "" || title == "" || strings.EqualFold(artist, station) {
		return Now{}, false
	}
	return Now{Artist: artist, Title: title}, true
}
