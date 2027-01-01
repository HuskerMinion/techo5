//go:build (!dot && !spot && !panel) || donut || cannoli || lidar

package mic

import "github.com/HuskerMinion/techo5/echod/internal/lib/echoref"

func init() {
	onProvider = func() {
		pairedHardRef.Store(true)
		echoref.Use(false)
		echoref.Rejoin()
	}
}
