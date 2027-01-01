//go:build !arm && !arm64

package asp

// process3 uses the per-sample interleaved split on wide out-of-order architectures (amd64), where
// overlapping independent band chains beats sequential passes.
func (s *vendorSplit) process3(x []float32, g float64, b0, b1, b2, b3 []float64) {
	s.process3Interleaved(x, g, b0, b1, b2, b3)
}
