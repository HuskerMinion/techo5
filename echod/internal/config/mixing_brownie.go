//go:build dot && cannoli && brownie

package config

// DefaultMixing on the Echo Dot 4th gen: the four microphones averaged. The superdirective beam the
// Echo Dot 5th gen defaults to needs the array's measured geometry, and this one's is not measured yet
// (hardware/mic/geometry_brownie.go).
const DefaultMixing = MixAll
