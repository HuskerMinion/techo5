package locale

// MeteoAlarmWarning is a MeteoAlarm warning's name in lang, from its awareness level (2 yellow,
// 3 orange, 4 red) and type (1 wind ... 13 rain-flood, as home's alertKinds number them), for the
// clock's badge and the alert page's title. False when lang has no name for it: the issuing
// service's own words are shown then.
func MeteoAlarmWarning(lang string, level, kind int) (string, bool) {
	if level < 2 || level > 4 {
		return "", false
	}
	s := meteoAlarmWarnings[lang][kind][level-2]
	return s, s != ""
}

// meteoAlarmWarnings are the names by language and type: yellow, orange and red. Each is a whole
// name rather than words put together, since in some languages the level agrees with the noun
// ("allerta gialla", "allerta rossa"). A language not listed keeps the service's words, which for
// Italy read in English order ("Giallo Nebbia Allerta").
var meteoAlarmWarnings = map[string]map[int][3]string{
	"it": {
		1:  {"Allerta gialla per vento", "Allerta arancione per vento", "Allerta rossa per vento"},
		2:  {"Allerta gialla per neve e ghiaccio", "Allerta arancione per neve e ghiaccio", "Allerta rossa per neve e ghiaccio"},
		3:  {"Allerta gialla per temporali", "Allerta arancione per temporali", "Allerta rossa per temporali"},
		4:  {"Allerta gialla per nebbia", "Allerta arancione per nebbia", "Allerta rossa per nebbia"},
		5:  {"Allerta gialla per caldo", "Allerta arancione per caldo", "Allerta rossa per caldo"},
		6:  {"Allerta gialla per freddo", "Allerta arancione per freddo", "Allerta rossa per freddo"},
		7:  {"Allerta gialla per mareggiate", "Allerta arancione per mareggiate", "Allerta rossa per mareggiate"},
		8:  {"Allerta gialla per incendi boschivi", "Allerta arancione per incendi boschivi", "Allerta rossa per incendi boschivi"},
		9:  {"Allerta gialla per valanghe", "Allerta arancione per valanghe", "Allerta rossa per valanghe"},
		10: {"Allerta gialla per pioggia", "Allerta arancione per pioggia", "Allerta rossa per pioggia"},
		12: {"Allerta gialla per alluvioni", "Allerta arancione per alluvioni", "Allerta rossa per alluvioni"},
		13: {"Allerta gialla per pioggia e alluvioni", "Allerta arancione per pioggia e alluvioni", "Allerta rossa per pioggia e alluvioni"},
	},
}
