//go:build dot

package clockdisplay

// dotBuild: the Echo Dot 4th gen with clock runs the Echo Dot 4th gen's build (-tags dot,cannoli,brownie),
// and only its readout, found at run time, tells the two apart. The feature is on every Dot build and
// does nothing where no readout is found.
const dotBuild = true
