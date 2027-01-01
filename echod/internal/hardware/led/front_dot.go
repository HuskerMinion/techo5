//go:build dot && !churro && !laser

package led

import "github.com/HuskerMinion/techo5/echod/internal/layout"

// Front is the middle of the front, in segments. Fire OS's active-start animation ends there on the Echo Dot
// 2nd to 5th gen and the Echo 2nd gen.
const Front = 5.0

// HasFront is whether the ring has a front: not on the Echo Input, which has one LED.
func HasFront() bool { return !layout.Cupcake() }
