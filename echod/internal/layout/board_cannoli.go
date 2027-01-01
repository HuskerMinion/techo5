//go:build dot && cannoli && !brownie && !churro

package layout

import (
	"os"
	"strings"
)

const (
	boardCannoli = "cannoli"

	// The Echo Dot 5th gen with clock's product id, and how its device tree's compatible begins.
	cheesecakeType = "A2DS1Q2TPDJ48U"
	cheesecakeTree = "amzn,cheesecake"
)

// WithClock is whether this is the Echo Dot 5th gen with clock (cheesecake), which runs the same build and
// root filesystem as the one without, on a boot image of its own.
func WithClock() bool { return withClock(os.ReadFile) }

func withClock(readFile func(string) ([]byte, error)) bool {
	if id, err := readIDME("device_type_id", readFile); err == nil && strings.TrimRight(string(id), "\x00\n") == cheesecakeType {
		return true
	}
	tree, _ := readFile("/proc/device-tree/compatible")
	for _, name := range strings.Split(string(tree), "\x00") {
		if strings.HasPrefix(name, cheesecakeTree) {
			return true
		}
	}
	return false
}

// buildBoard is the Echo Dot 5th gen whatever the unit says: its build runs on nothing else, and its
// factory product id is not one this package knows yet (no unit's /proc/idme/device_type_id has been
// read), so Fire OS's ro.product.device ("cannoli") is the only name it has, and the Linux image has no
// Fire OS to ask. The other Dots' names are not looked for here, nor this one on their build. The one with
// a clock is the same board to everything that asks, updates included, and only its model says otherwise.
func buildBoard() (board, model, name string) {
	if WithClock() {
		return boardCannoli, "Echo Dot 5 with clock (cheesecake)", "Echo Dot"
	}
	return boardCannoli, "Echo Dot 5 (cannoli)", "Echo Dot"
}

// Cannoli is whether this is the Echo Dot 5th gen: always, on its own build (-tags dot,cannoli).
func Cannoli() bool { return true }

// Brownie is whether this is the Echo Dot 4th gen, which has a build of its own (board_brownie.go).
func Brownie() bool { return false }

// Churro is whether this is the Echo Pop 1st gen, which has a build of its own (board_churro.go): never
// on this one.
func Churro() bool { return false }

// Lidar is whether this is the Echo Plus 2nd gen, which has a build of its own (board_lidar.go): never
// on this one.
func Lidar() bool { return false }
