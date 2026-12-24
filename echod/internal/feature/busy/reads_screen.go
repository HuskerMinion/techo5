//go:build !dot

package busy

// readsMarker: every device with a screen runs the same boot.sh, whose network keeper reads the marker
// before it reboots, and so does its kernel loop.
const readsMarker = true
