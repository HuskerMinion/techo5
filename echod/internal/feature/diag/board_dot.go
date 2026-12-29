//go:build dot

package diag

import "github.com/HuskerMinion/techo5/echod/internal/layout"

// radioHere and luxHere are whether the board has a radio temperature and a room brightness to read.
// The Echo Dot 3's Wi-Fi chip reports no temperature and it has no light sensor, so neither is put up
// there: an entity that can never have a value looks like a fault. The Echo Dot 5th gen has both: its
// TSL2540's counts made into lux here (metrics, lux_tsl2540.go) and its MT7663's wifi_temp zone.
//
// The Echo Plus 2nd gen has the Dot 3's Wi-Fi chip, and its driver offers no temperature either.
func radioHere() bool { return !layout.Donut() && !layout.Lidar() }

// The Echo Pop has no light sensor either; lidar exposes raw visible and IR counts from its TSL2540
// instead of calibrated lux (sensors_lidar.go).
func luxHere() bool { return !layout.Donut() && !layout.Churro() && !layout.Lidar() }
