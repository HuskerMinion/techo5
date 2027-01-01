//go:build panel

package addons

// start is how one add-on's program runs on a Panel: as a wasm module inside echod, since Android
// does not let the app run a file it downloaded (wasm_panel.go). A variable, for tests, which fake
// it.
var start = runWasm
