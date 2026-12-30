//go:build dot && !cannoli && !lidar

package portal

import "embed"

// hotspotFiles are the clips of the hotspot itself (device.go), about 0.84 MB: on the Dots that open one,
// the Dot 3 and the Input (dot,donut) and the Dot 2 and the Echo 2nd gen (dot). Not on the Dot 5th gen
// or the Echo Plus 2nd gen.
//
//go:embed say/hotspot/*.ulaw
var hotspotFiles embed.FS

// hasHotspotClips is whether this build carries the hotspot's clips.
func hasHotspotClips() bool { return true }
