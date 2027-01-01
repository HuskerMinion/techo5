//go:build !dot || churro

package led

// Front is the middle of the front, in segments, where HasFront is true.
const Front = 0.0

// HasFront is whether the ring has a front.
func HasFront() bool { return false }
