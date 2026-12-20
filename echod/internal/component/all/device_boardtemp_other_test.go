//go:build dot && (!cannoli || brownie || churro || laser)

package all

// boardTemp is empty off the Echo Dot 5th gen: only its ap_ntc0 follows the room (#885).
func boardTemp() []string { return nil }
