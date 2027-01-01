//go:build dot && lidar

package layout

import "os"

// idmeFallback reads an idme field from the eMMC: lidar runs a mainline kernel, which has no
// /proc/idme (idme_area.go).
func idmeFallback(name string) (string, bool) {
	b, err := os.ReadFile(idmeBootArea)
	if err != nil {
		return "", false
	}
	return parseIdme(b, name)
}
