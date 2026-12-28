//go:build churro

package led

// arcFirst is the segment a meter fills from. The Echo Pop's light is a bar whose LED 0, segments 0 and 1,
// is the leftmost seen from the front (techo5-dot#219), so it fills from there to the right. From a ring's
// segment 11 it began on the rightmost LED and went on from the left.
const arcFirst = 0

// Lights is how many lights of their own Home Assistant is offered: the bar's LEDs, left to right.
const Lights = barModules
