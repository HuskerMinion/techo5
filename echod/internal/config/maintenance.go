package config

import "time"

// Maintenance is the small state the daemon's own housekeeping keeps across restarts
// (feature/maintenance). Nothing here is a setting the owner chooses.
type Maintenance struct {
	// LastTrim is when the daemon last attempted to trim /data's free space, in UTC.
	LastTrim time.Time `json:"last_trim,omitzero"`
}

type MaintenanceWriter struct{ st *Store }

func (w MaintenanceWriter) LastTrim(at time.Time) error {
	return w.st.Update(func(c *Config) { c.Maintenance.LastTrim = at.UTC() })
}
