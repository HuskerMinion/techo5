//go:build panel

package addons

import (
	"path/filepath"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// On a Panel the daemon is an ordinary app: the app's files folder is the only place it may write,
// so everything add-ons keep lives there. Nothing is mounted (there is no root to mount with): the
// wasm host needs no scratch tmpfs, and RunDir is only where a Panel daemon would put runtime files
// if it had any.
var (
	Root   = filepath.Join(layout.StateDir, "techo5-addons")
	RunDir = filepath.Join(layout.StateDir, "run")

	// DevRoot is where the owner drops add-ons to try — a .wasm and its addon.json each in a folder
	// of its own — with no root, no adb of the system's, and no catalog entry (dev.go,
	// docs/addons-panel.md).
	DevRoot = filepath.Join(layout.StateDir, "addons-dev")
)
