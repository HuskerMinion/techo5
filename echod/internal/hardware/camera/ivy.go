//go:build !dot && !spot && !panel

package camera

import "github.com/HuskerMinion/techo5/echod/internal/layout"

// The Lenovo Smart Display 7 has MediaTek's camera nodes, as the Shows do, but another sensor, and
// nothing here has been set up for it, so a request for a picture is refused.
func init() {
	if layout.Ivy() {
		notSetUp = true
	}
}
