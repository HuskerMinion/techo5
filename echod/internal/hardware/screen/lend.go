//go:build !dot && !panel

package screen

// Lend stops Present reaching the panel while another process of the device's own draws on it, and
// with false takes it back, so the next Present paints every page whole. Unlike Yield it grants
// nothing: the other process runs as root already. Painting black on the way out still happens.
func (d *Device) Lend(lent bool) {
	d.yieldMu.Lock()
	defer d.yieldMu.Unlock()
	if lent == d.lent {
		return
	}
	// A present in flight finishes before the panel changes hands.
	_ = d.settle()
	d.lent = lent
	if !lent {
		d.shadow = nil
		d.stale = make([]bool, max(d.pages, 1))
		for i := range d.stale {
			d.stale[i] = true
		}
	}
}
