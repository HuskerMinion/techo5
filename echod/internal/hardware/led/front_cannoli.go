//go:build dot && cannoli && !churro && !laser

package led

// Front is the segment in the middle of the front of the ring, on the Echo Dot 4th and 5th gen.
const Front = 5.0

func HasFront() bool { return true }
