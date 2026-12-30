//go:build dot && lidar

package layout

const boardLidar = "lidar"

// buildBoard is the Echo Plus 2nd gen (codename lidar, MediaTek MT8516 on mainline Linux) whatever
// the unit says: its build (-tags dot,lidar) runs on nothing else.
//
// TODO: Read /proc/idme/device_type_id (or /proc/device-tree/idme/device_type_id/value) on a lidar
// unit if runtime IDME board identification is ever needed alongside this build tag.
func buildBoard() (board, model, name string) {
	return boardLidar, "Echo Plus 2 (lidar)", "Echo Plus"
}

// Cannoli is whether this build is the Echo Dot 5th gen's family: never on lidar.
func Cannoli() bool { return false }

// Brownie is whether this is the Echo Dot 4th gen: never on lidar.
func Brownie() bool { return false }

// Churro is whether this is the Echo Pop 1st gen: never on lidar.
func Churro() bool { return false }

// Lidar is whether this is the Echo Plus 2nd gen: always, on its own build (-tags dot,lidar).
func Lidar() bool { return true }
