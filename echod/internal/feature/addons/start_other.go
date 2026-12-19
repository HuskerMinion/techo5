//go:build !panel

package addons

// start is how one add-on's program runs: as a program of its own, spawned as its own user. On a
// Panel it is the wasm host instead (start_panel.go). A variable, for tests, which fake it.
var start = spawn

// The Linux path runs programs, not modules: there is nothing compiled to keep across restarts,
// nothing to free after an exit, and an add-on's memory ask is its own (resources.go).
func finishWasm(string)                     {}
func wasmNeedMB(memoryMB int, _ string) int { return memoryMB }
