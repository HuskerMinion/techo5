//go:build !dot && !panel

package presence

// errCameraOff is nil on an Echo: its camera has no switch of its own to be off by.
var errCameraOff error
