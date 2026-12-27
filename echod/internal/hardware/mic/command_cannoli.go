//go:build dot && cannoli && !brownie && !churro

package mic

// commandCenter: on the Echo Dot 5th gen a turn hears the center microphone while the mix is the beam
// (command.go), which was measured on this board alone.
const commandCenter = true
