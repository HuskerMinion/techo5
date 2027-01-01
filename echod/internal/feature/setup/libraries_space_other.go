//go:build !unix && !panel

package setup

import "errors"

// freeDataBytes is unavailable outside Unix.
func freeDataBytes() (int64, error) {
	return 0, errors.New("setup: filesystem free space is unavailable on this platform")
}
