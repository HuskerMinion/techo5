package config

// Lavalink is a Lavalink server with the youtube-source plugin, which the voice assistant plays songs
// from YouTube Music through: "play something chill". The server searches, and hands this device the
// audio over the plugin's stream route (lib/lavalink).
type Lavalink struct {
	URL      string `json:"url,omitempty"` // http://192.168.1.20:2333
	Password string `json:"password,omitempty"`
}

// Set is whether there is enough to ask the server anything.
func (l Lavalink) Set() bool { return l.URL != "" && l.Password != "" }

type LavalinkWriter struct{ st *Store }

// Server sets the address, and the password when one is given: nil leaves the saved one, so a form
// that shows it empty does not clear it by being saved.
func (w LavalinkWriter) Server(url string, password *string) error {
	return w.st.Update(func(c *Config) {
		c.Lavalink.URL = url
		if password != nil {
			c.Lavalink.Password = *password
		}
	})
}
