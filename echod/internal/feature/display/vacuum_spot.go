//go:build spot

package display

// hasVacuumSheet is whether a vacuum's tile is something to press on by itself.
const hasVacuumSheet = false

// vacuumPress is a tap on a vacuum's tile whose card sets no tap of its own. The Spot has no
// vacuum sheet, so the tap does nothing.
func (d *Display) vacuumPress(*dashTile) {}
