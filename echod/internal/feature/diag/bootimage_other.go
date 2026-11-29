//go:build !dot

package diag

// Only the Dots' boot images are kept apart from the updates Home Assistant installs (bootimage_dot.go).
func bootImageOld() (known, old bool) { return false, false }
