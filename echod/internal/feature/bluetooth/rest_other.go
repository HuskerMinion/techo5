//go:build dot || panel

package bluetooth

// restWhilePlaying is BlueZ's (rest_bluez.go): the Dots' own scanner listens a tenth of the time, and the
// Panel app's is Android's, so here the proxy scans on while the speaker plays.
func (b *Proxy) restWhilePlaying() {}
