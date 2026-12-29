//go:build !churro

package led

// arcFirst is the segment a meter fills from: 11, so the arc grows across the front of the device.
const arcFirst = 11

// Lights is how many lights of their own Home Assistant is offered: one per segment.
const Lights = Segments
