//go:build dot && laser

package led

// Front is the middle of the front, in segments. Fire OS's active-start animation ends on ledmod_11, which
// laserFrame puts halfway between segments 6 and 7.
const Front = 6.5

// HasFront is whether the ring has a front.
func HasFront() bool { return true }
