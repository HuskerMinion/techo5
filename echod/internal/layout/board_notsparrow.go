//go:build dot || spot || panel

package layout

// Sparrow is whether this is the Lenovo Smart Clock, which runs only the Show build (sparrow_screen.go).
func Sparrow() bool { return false }
