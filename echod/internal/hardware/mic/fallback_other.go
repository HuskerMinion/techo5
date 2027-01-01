//go:build dot || panel

package mic

// fallbackDevice is the board's own capture device: the Show build (device_cronos.go) and the Spot's
// (device_spot.go) have a mainline kernel to tell apart.
func fallbackDevice(bool) int { return CaptureDevice }
