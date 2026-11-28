package config

// VideoPick is the picker for a Video Assistant server (feature/vapick, docs/video-search-pick-plan.md):
// when a voice search finds several videos, this screen shows the list and a tap on one goes back to the
// server, which plays it here through the ordinary play_video path. The device knows nothing about the
// library behind it: it shows what the server searched for and obeys a tap by handing it back.
type VideoPick struct {
	// On lets the show_pick action put the list on this screen at all. Off, the action is refused.
	On bool `json:"on,omitempty"`

	// URL is the server's own address, as typed: http://va.local:8099. Searches, posters and plays
	// all go there; nothing else on the network is asked.
	URL string `json:"url,omitempty"`

	// Token is the server's API token (vat_…), sent as a bearer on every call. It is the owner's own
	// secret for that server: it never leaves the device and never goes anywhere but URL.
	Token string `json:"token,omitempty"`

	// PlayerID is which player this device is on the server: POST /api/play names it, so the server
	// resolves the stream for this device's profile and plays it here.
	PlayerID int `json:"player_id,omitempty"`
}

type VideoPickWriter struct{ st *Store }

// Set says whether the picker is on and where the server is. The strings are kept as they come: the
// feature trims and checks them when it uses them, so a half-typed address saved by mistake stays as it
// was typed rather than disappearing.
func (w VideoPickWriter) Set(on bool, url, token string, playerID int) error {
	return w.st.Update(func(c *Config) {
		c.VideoPick.On = on
		c.VideoPick.URL = url
		c.VideoPick.Token = token
		c.VideoPick.PlayerID = playerID
	})
}
