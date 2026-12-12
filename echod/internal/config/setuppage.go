package config

// SetupPage is the setup page's own setting (feature/setup, docs/setup-page-design.md).
type SetupPage struct {
	// TailnetOnly keeps the page off the home network while the device is on a tailnet: every time it
	// opens it opens as Remote setup does, reachable from the tailnet only, and /setup answers 404 to
	// everything else. It counts only while the device is connected to its tailnet (web.TailnetOnlyActive),
	// so a device that is not on one is never locked out of its page. Off by default.
	TailnetOnly bool `json:"tailnet_only,omitempty"`
}

type SetupPageWriter struct{ st *Store }

func (w SetupPageWriter) TailnetOnly(v bool) error {
	return w.st.Update(func(c *Config) { c.SetupPage.TailnetOnly = v })
}
