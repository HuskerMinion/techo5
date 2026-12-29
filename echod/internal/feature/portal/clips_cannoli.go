//go:build dot && (cannoli || lidar)

package portal

import "embed"

// hotspotFiles are none on the Echo Dot 5th gen and the Echo Plus 2nd gen, which open no hotspot
// (here_cannoli.go, here_lidar.go): they say only the notice.
var hotspotFiles embed.FS

// hasHotspotClips is whether this build carries the hotspot's clips.
func hasHotspotClips() bool { return false }
