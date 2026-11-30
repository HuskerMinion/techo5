//go:build dot && cannoli

package portal

import "embed"

// hotspotFiles are none on the Echo Dot 5th gen, which opens no hotspot (here_cannoli.go): it says only
// the notice.
var hotspotFiles embed.FS

// hasHotspotClips is whether this build carries the hotspot's clips.
func hasHotspotClips() bool { return false }
