//go:build dot && cannoli && brownie && !laser

package layout

import (
	"os"
	"strings"
)

const (
	boardBrownie = "brownie"

	// ganacheTypeID is the product id (/proc/idme/device_type_id) of the Echo Dot 4th gen with clock, read
	// off a unit on 2026-12-21, and ganacheTree how its device tree's compatible begins.
	ganacheTypeID = "A2H4LV5GIZ1JFT"
	ganacheTree   = "amzn,ganache-"
)

// WithClock is whether this is the Echo Dot 4th gen with clock (B7W644, ganache), which runs the same build
// and root filesystem as the one without, and has an installer and a boot image of its own.
func WithClock() bool { return withClock(os.ReadFile) }

func withClock(readFile func(string) ([]byte, error)) bool {
	id, _ := readIDME("device_type_id", readFile)
	if strings.Trim(string(id), "\x00 \t\r\n") == ganacheTypeID {
		return true
	}
	tree, _ := readFile("/proc/device-tree/compatible")
	for _, name := range strings.Split(string(tree), "\x00") {
		if strings.HasPrefix(name, ganacheTree) {
			return true
		}
	}
	return false
}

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

// Lidar is whether this is the Echo Plus 2nd gen, which has a build of its own (board_lidar.go): never
// on this one.
func Lidar() bool { return false }
