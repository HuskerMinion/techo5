//go:build dot && !donut

package portal

import "embed"

// hotspotFiles are none on a Dot that opens no hotspot (here_dot.go): it says only the notice.
var hotspotFiles embed.FS

// hasHotspotClips is whether this build carries the hotspot's clips.
func hasHotspotClips() bool { return false }
