//go:build !unix

package libraries

import "errors"

// freeBytes is unsupported outside Unix; tests on other platforms pass Options.FreeSpace.
func freeBytes(dir string) (int64, error) {
	return 0, errors.New("libraries: filesystem free space is unavailable on this platform")
}
