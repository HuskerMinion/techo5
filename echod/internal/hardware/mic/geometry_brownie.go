//go:build dot && cannoli && brownie

package mic

import "github.com/HuskerMinion/techo5/echod/internal/lib/array"

// arrayGeometry is unknown on the Echo Dot 4th gen: it has four microphones (Fire OS's
// /vendor/etc/audio-algorithms holds Tap_AEC_mic1..4.cfg) but, unlike the Echo Dot 5th gen, no codebook
// giving their shape. Nil until measured (cmd/beamcal, as geometry_cannoli.go was): no direction and no
// beam, so the default mixing is the average (config/mixing_brownie.go).
var arrayGeometry array.Geometry
