//go:build donut || cannoli || lidar

package mic

import "github.com/HuskerMinion/techo5/echod/internal/layout"

// pairedFollowsWithCardRef is what boardReferenceFollows says with the card's reference open: the Echo
// Input, which has no speaker of its own, is the one board left out.
func pairedFollowsWithCardRef() bool { return !layout.Cupcake() }
