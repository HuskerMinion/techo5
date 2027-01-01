//go:build spot

package display

import (
	"image"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
)

// The Spot has no vacuum sheet: a vacuum's tile is nothing to press on unless its card sets a tap.
func TestTheSpotVacuumTileIsNotPressable(t *testing.T) {
	var tiles []dashTile
	(&paint{}).zone(&tiles, image.Rect(0, 0, 10, 10), dashboard.Tile{Entity: "vacuum.hall"})
	if len(tiles) != 0 {
		t.Errorf("a vacuum's tile answers a press: %+v", tiles)
	}
}
