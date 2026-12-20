//go:build dot && cannoli && brownie

package layout

const boardBrownie = "brownie"

// buildBoard is the Echo Dot 4th gen (B7W64E, Fire OS's ro.product.device "brownie") whatever the unit
// says: its build runs on nothing else. It is built on the Echo Dot 5th gen's (-tags dot,cannoli,brownie):
// the same MediaTek audio front end (eTDM1 microphones and eTDM2 speaker at 96 kHz, UL9 and DL2), Wi-Fi
// and Bluetooth chip (MT7663) and LED ring driver, on an MT8512 with Linux 4.9 rather than an MT8519
// with 5.4. Where the two differ, a file of its own says so.
func buildBoard() (board, model, name string) {
	return boardBrownie, "Echo Dot 4 (brownie)", "Echo Dot"
}

// Cannoli is whether this build is the Echo Dot 5th gen's family, which the Echo Dot 4th gen's is.
func Cannoli() bool { return true }

// Brownie is whether this is the Echo Dot 4th gen: always, on its own build.
func Brownie() bool { return true }

// Churro is whether this is the Echo Pop 1st gen, which has a build of its own (board_churro.go): never
// on this one.
func Churro() bool { return false }

// Laser is whether this is the Echo 4th gen, which has a build of its own (board_laser.go): never here.
func Laser() bool { return false }
