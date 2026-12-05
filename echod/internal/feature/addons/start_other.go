//go:build !panel

package addons

// start is how one add-on's program runs: as a program of its own, spawned as its own user. On a
// Panel it is the wasm host instead (start_panel.go). A variable, for tests, which fake it.
var start = spawn
