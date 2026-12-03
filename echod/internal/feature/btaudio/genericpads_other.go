//go:build linux && (dot || panel)

package btaudio

// genericPads: no game controllers on a Dot or a panel (inputs_other.go).
func genericPads() {}
