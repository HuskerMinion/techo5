package media

import "net/url"

// Shown is an address as the log and an error may carry it: no user:password and no query, which is
// where Home Assistant's signed paths (authSig) and media servers' tokens go. An address that does not
// parse is shown as that, not as itself.
func Shown(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "(an address that does not parse)"
	}
	u.User = nil
	if u.RawQuery != "" {
		u.RawQuery = "…"
	}
	u.Fragment = ""
	return u.String()
}

// ShownErr is err's words with the addresses in them as Shown says them: the one asked for, raw, and one a
// Go error names itself, which after a redirect is another.
func ShownErr(err error, raw string) string { return safeErr(err, raw) }
