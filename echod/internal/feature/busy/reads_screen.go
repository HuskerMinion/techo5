//go:build !dot && !panel

package busy

// readsMarker: every device with a screen that runs TECHO5's own system has the same boot.sh, whose
// network keeper reads the marker before it reboots, and so does its kernel loop.
const readsMarker = true
