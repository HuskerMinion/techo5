//go:build dot && cannoli && brownie && laser

package diag

import "github.com/HuskerMinion/techo5/echod/internal/hardware/metrics"

// boardTempZone is the Echo 4th gen's TMP112 on the board. Idle, it read 7 to 9 degrees above the room
// on one unit and followed the heating, but not a slow rise of the room over a night: a board
// temperature, not a room one. therm1_s reads the same whatever happens and is ignored.
const (
	boardTempZone = "tmp_112_i2c2_4b_s"
	boardTempName = "Board temperature"
)

// boardTempThere asks the sensor itself: the kernel makes a zone for every sensor a board version could
// have, and those that aren't fitted fail to read. One Amazon device tree has an AS6200 instead.
func boardTempThere(r metrics.Reader) bool { return r.ThermalZone(boardTempZone).Known }
