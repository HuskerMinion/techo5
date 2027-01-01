package locale

// domainStateKeys are the catalog keys of the states only one domain has, or that mean something of
// their own there: "home" is a person at home, not a vacuum's or a select's.
var domainStateKeys = map[string]map[string]string{
	"person":         {"home": "tessera_home", "not_home": "tessera_away"},
	"device_tracker": {"home": "tessera_home", "not_home": "tessera_away"},
	"timer":          {"active": "tessera_active"},
}

// stateKeys are the catalog keys of the states Home Assistant's entities share, as a tile says them.
var stateKeys = map[string]string{
	"on": "tessera_on", "off": "tessera_off",
	"open": "tessera_open", "closed": "tessera_closed", "opening": "tessera_opening", "closing": "tessera_closing",
	"locked": "tessera_locked", "unlocked": "tessera_unlocked", "locking": "tessera_locking",
	"unlocking": "tessera_unlocking", "jammed": "tessera_jammed",
	"playing": "tessera_playing", "paused": "tessera_paused", "idle": "tessera_idle", "standby": "tessera_standby",
	"buffering": "tessera_buffering",
	"docked":    "tessera_docked", "cleaning": "tessera_cleaning", "returning": "tessera_returning",
	"mowing": "tessera_mowing", "error": "tessera_error",
	"disarmed": "tessera_disarmed", "armed_home": "tessera_armed_home", "armed_away": "tessera_armed_away",
	"armed_night": "tessera_armed_night", "armed_vacation": "tessera_armed_vacation",
	"armed_custom_bypass": "tessera_armed_custom_bypass", "arming": "tessera_arming",
	"disarming": "tessera_disarming", "pending": "tessera_pending", "triggered": "tessera_triggered",
	"above_horizon": "tessera_above_horizon", "below_horizon": "tessera_below_horizon",
}

// State is an entity's state in lang's words as a tile says it, the Tessera page's and the drawn
// dashboard's alike: a cover's "open" is "Offen" in German. A key lang leaves empty is English, as Text
// has it. false for a state the catalog has no word for, an integration's own, which a tile shows as
// Home Assistant sends it.
func State(lang, domain, state string) (string, bool) {
	if key, ok := domainStateKeys[domain][state]; ok {
		return Text(lang, key), true
	}
	if key, ok := stateKeys[state]; ok {
		return Text(lang, key), true
	}
	return "", false
}
