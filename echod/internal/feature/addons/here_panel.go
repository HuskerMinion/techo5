//go:build panel

package addons

// Here is true on a TECHO5 Panel: Android does not let an app that targets Android 10 or later run
// a file it downloaded, so add-ons cannot run there as programs — but they run as wasm modules
// inside echod, under wazero, speaking the same API over their standard input and output. The
// containment the Echo gets from the kernel (its own user, its bounded address space) comes from
// the runtime instead: a hard memory cap, no filesystem, no sockets. docs/addons-panel.md.
const Here = true

// wasmHost is true where add-ons run as wasm modules inside the daemon rather than as programs of
// their own: the keep loop bridges the module's stdio to the API instead of exec'ing a binary, and
// the firewall and the per-add-on user are not in play.
const wasmHost = true

// family is no family: no catalog entry names the Panel yet. A catalog add-on is offered to a
// family that runs programs; when the catalog learns a wasm artifact kind (COORDINATION-android-
// addons.md), the Panel's family will be named there. Until then the Panel runs what the owner
// drops in the dev folder (dev.go).
const family = ""
