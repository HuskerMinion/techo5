package locale

// climate are a thermostat's words, in the screen's language: what it is now, the next page of
// presets, the range's two ends, Done, and the modes. Empty is English. The thermostat sheet says
// them, and the thermostat's tile says its mode with the same words, so the two keep in step.
var climate = map[string]map[string]string{
	"": {"now": "Now", "more": "More", "low": "Heat to", "high": "Cool to", "done": "Done",
		"off": "Off", "heat": "Heat", "cool": "Cool", "heat_cool": "Heat/Cool", "auto": "Auto", "dry": "Dry", "fan_only": "Fan"},
	"de": {"now": "Jetzt", "more": "Mehr", "low": "Heizen auf", "high": "Kühlen auf", "done": "Fertig",
		"off": "Aus", "heat": "Heizen", "cool": "Kühlen", "heat_cool": "Heizen/Kühlen", "auto": "Auto", "dry": "Trocknen", "fan_only": "Lüfter"},
	"es": {"now": "Ahora", "more": "Más", "low": "Calentar a", "high": "Enfriar a", "done": "Listo",
		"off": "Apagado", "heat": "Calor", "cool": "Frío", "heat_cool": "Calor/Frío", "auto": "Auto", "dry": "Seco", "fan_only": "Ventilador"},
	"fr": {"now": "Actuel", "more": "Plus", "low": "Chauffer à", "high": "Refroidir à", "done": "OK",
		"off": "Arrêt", "heat": "Chauffage", "cool": "Clim", "heat_cool": "Chaud/Froid", "auto": "Auto", "dry": "Déshumidif.", "fan_only": "Ventilation"},
	"it": {"now": "Ora", "more": "Altro", "low": "Riscalda a", "high": "Raffresca a", "done": "Fatto",
		"off": "Spento", "heat": "Caldo", "cool": "Freddo", "heat_cool": "Caldo/Freddo", "auto": "Auto", "dry": "Deumidifica", "fan_only": "Ventola"},
	"pt": {"now": "Agora", "more": "Mais", "low": "Aquecer até", "high": "Resfriar até", "done": "Pronto",
		"off": "Desligado", "heat": "Aquecer", "cool": "Resfriar", "heat_cool": "Aquecer/Resfriar", "auto": "Auto", "dry": "Desumidificar", "fan_only": "Ventilador"},
	"ru": {"now": "Сейчас", "more": "Ещё", "low": "Нагрев до", "high": "Охлаждение до", "done": "Готово",
		"off": "Выкл.", "heat": "Нагрев", "cool": "Охлаждение", "heat_cool": "Нагрев/Охл.", "auto": "Авто", "dry": "Осушение", "fan_only": "Вентилятор"},
}

// Climate is one of a thermostat's words in lang, or English where lang has none; false for a key
// neither has, such as a mode of an integration's own.
func Climate(lang, key string) (string, bool) {
	if s, ok := climate[lang][key]; ok {
		return s, true
	}
	s, ok := climate[""][key]
	return s, ok
}
