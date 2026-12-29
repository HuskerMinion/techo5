//go:build dot && cannoli && !brownie && !churro

package diag

import "github.com/HuskerMinion/techo5/echod/internal/hardware/metrics"

// boardTempZone is the Echo Dot 5th gen's board thermistor nearest the room (#885). It tracks
// ambient temperature at a per-unit offset above the room and runs slightly high for about 100
// minutes after playback; ap_ntc2 reads flat on this board and is ignored.
const (
	boardTempZone = "ap_ntc0"
	boardTempName = "Board temperature (near room)"
)

// boardTempThere is always true: every Dot 5 has the thermistor.
func boardTempThere(metrics.Reader) bool { return true }
