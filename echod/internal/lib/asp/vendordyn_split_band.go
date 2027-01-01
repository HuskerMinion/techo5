//go:build arm || arm64

package asp

// process3 uses the band-by-band split on ARM targets: keeping each LR4 pair in FP registers avoids
// heavy register spilling on in-order Cortex-A53/A55 cores (both 32-bit arm and 64-bit arm64).
func (s *vendorSplit) process3(x []float32, g float64, b0, b1, b2, b3 []float64) {
	s.process3Band(x, g, b0, b1, b2, b3)
}
