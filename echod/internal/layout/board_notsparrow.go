//go:build dot || spot || panel

package layout

// Sparrow is whether this is the Lenovo Smart Clock, which runs only the Show build (sparrow_screen.go).
func Sparrow() bool { return false }

// Ivy is whether this is the Lenovo Smart Display 7, which runs only the Show build (ivy.go).
func Ivy() bool { return false }

// Amber is whether this is the Lenovo Smart Display 8, which runs only the Show build (amber.go).
func Amber() bool { return false }
