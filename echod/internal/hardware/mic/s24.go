//go:build !spot && !panel

package mic

import "math"

// putS24 writes a sample in [-1, 1) as S24_3LE, held to full scale.
func putS24(b []byte, v float32) {
	s := int32(math.Round(float64(v) * (1 << 23)))
	s = min(max(s, -1<<23), 1<<23-1)
	b[0], b[1], b[2] = byte(s), byte(s>>8), byte(s>>16)
}
