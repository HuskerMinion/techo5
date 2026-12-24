//go:build dot || spot

package tessera

// screenDPI is 0 on a device that is no Tessera screen.
func screenDPI() int { return 0 }
