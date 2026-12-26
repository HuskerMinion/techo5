//go:build dot || panel

package busy

// readsMarker: the Dots have a boot script of their own (techo5-dot), which reads no marker, and the
// Panel is an Android app: no boot script, and no /run to write it in.
const readsMarker = false
