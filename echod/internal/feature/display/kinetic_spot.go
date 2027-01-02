//go:build spot && !dot

package display

// The Spot's round screen keeps its lists stepping by notches: nothing follows the finger exactly.
func (d *Display) kinFollow(*int, func() int, int) bool { return false }

func (d *Display) cardLimit() int { c, _ := d.r.scrollLimits(); return c }

func (d *Display) pickLimit() int { _, p := d.r.scrollLimits(); return p }
