//go:build panel

package improv

// OnScreen is false on the panel: Android's own Wi-Fi settings choose its network.
const OnScreen = false

// Open does nothing on the panel.
func Open() {}

// Close does nothing on the panel.
func Close() {}

// Now is always off on the panel.
func Now() Status { return Status{} }
