//go:build dot || spot || panel

package mic

// fallbackDevice is the board's own capture device: only the Show build (device_cronos.go) has a mainline
// cronos to tell apart.
func fallbackDevice(bool) int { return CaptureDevice }
