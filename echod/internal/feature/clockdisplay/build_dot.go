//go:build dot

package clockdisplay

// dotBuild: the Echo Dot 4th and 5th gen with clock run the builds of the ones without (-tags
// dot,cannoli,brownie and dot,cannoli), and only the readout, found at run time, tells them apart. The feature is on every Dot build and
// does nothing where no readout is found.
const dotBuild = true
