//go:build linux

package diag

import "github.com/HuskerMinion/techo5/echod/internal/lib/bootreason"

func rebootForFSCheck() error {
	return bootreason.Reboot(bootreason.Restart)
}
