//go:build linux && dot && lidar

package multicall

import (
	"os"

	"github.com/HuskerMinion/techo5/echod/cmd/internal/ext4fs"
)

// The Echo Plus 2nd gen's slotctl runs `echod ext4fs` before U-Boot is told of a new slot, and boot.sh to grow the file system.
var boardNames = []string{"ext4fs"}

func addBoardPrograms(m map[string]Main) {
	m["ext4fs"] = func(args []string) int { return ext4fs.Main(args, os.Stderr) }
}
