//go:build !linux

package diag

import "errors"

func rebootForFSCheck() error {
	return errors.New("reboot is only supported on Linux")
}
