//go:build dot && cannoli && churro

package config

// DefaultMixing on the Echo Pop: the three microphones averaged. Their positions have not been measured
// (no hardware/mic geometry for this board), so the beam the Echo Dot 5th gen defaults to has nothing to
// stand on.
const DefaultMixing = MixAll
