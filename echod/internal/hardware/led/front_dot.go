//go:build dot && !cannoli

package led

import "github.com/HuskerMinion/techo5/echod/internal/layout"

// Front is the segment in the middle of the front of the ring, on the Echo Dot 2nd and 3rd gen, the Echo 2nd gen
// and the Echo Plus 2nd gen.
const Front = 11.0

// HasFront is whether the ring has a front: not on the Echo Input, which has one LED.
func HasFront() bool { return !layout.Cupcake() }
