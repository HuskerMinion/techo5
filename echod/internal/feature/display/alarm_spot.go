//go:build spot

package display

// alarmPress is a tap on an alarm panel's tile whose card sets no tap of its own. The Spot has no
// alarm sheet for now (its round sheets are separate), so the tap does nothing.
func (d *Display) alarmPress(*dashTile) {}
