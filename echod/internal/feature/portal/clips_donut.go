//go:build dot && donut

package portal

import "embed"

// hotspotFiles are the clips of the hotspot itself (device.go): only the Dot 3's build opens one, so
// only it carries them, about 0.95 MB.
//
//go:embed say/hotspot/*.ulaw
var hotspotFiles embed.FS

// hasHotspotClips is whether this build carries the hotspot's clips.
func hasHotspotClips() bool { return true }
