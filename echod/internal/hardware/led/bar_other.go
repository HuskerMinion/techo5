//go:build !churro

package led

// barMotions is empty: this light is a ring, which the motions are drawn for.
var barMotions map[string]func(Palette) Frame
