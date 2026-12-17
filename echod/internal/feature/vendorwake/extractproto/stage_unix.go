//go:build unix

package extractproto

import (
	"os"
	"syscall"
)

func openFileExclusiveNoFollow(path string, perm os.FileMode) (*os.File, error) {
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, perm)
}
