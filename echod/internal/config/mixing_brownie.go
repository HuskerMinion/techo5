//go:build dot && cannoli && brownie

package config

// DefaultMixing on the Echo Dot 4th gen: the four microphones averaged. The superdirective beam the
// Echo Dot 5th gen defaults to can be chosen here too, on the array's measured geometry
// (hardware/mic/geometry_brownie.go), but has not been measured against the average on this board.
const DefaultMixing = MixAll
