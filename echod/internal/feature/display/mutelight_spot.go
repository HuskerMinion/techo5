//go:build spot

package display

// muteLightSaysIt: the Echo Spot draws its red muted ring around the screen over every face
// (render_spot.go), so Show Microphone off may hide the MICROPHONE OFF line over the clock.
var muteLightSaysIt = func() bool { return true }
