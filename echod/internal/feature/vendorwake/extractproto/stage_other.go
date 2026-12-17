//go:build !unix

package extractproto

import (
	"fmt"
	"os"
)

func openFileExclusiveNoFollow(path string, perm os.FileMode) (*os.File, error) {
	return nil, fmt.Errorf("%w: O_NOFOLLOW staging is only supported on Unix", ErrProtocol)
}
