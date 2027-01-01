//go:build !dot || !cannoli || brownie || churro

package mic

// commandCenter: every other board has the one stream. The Echo Dot 4th gen offers the beam too, but the
// center microphone has not been measured against it there.
const commandCenter = false
