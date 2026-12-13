//go:build !linux

package sandbox

import (
	"context"
	"errors"
)

var errUnsupportedOS = errors.New("vendor-wake sandbox is only supported on Linux")

// Helper is a stub on non-Linux hosts so CLI packages compile cleanly everywhere.
type Helper struct{}

// Spawn always returns errUnsupportedOS on non-Linux platforms.
func Spawn(_ context.Context, _ Config) (*Helper, error) {
	return nil, errUnsupportedOS
}

// ExecChild always returns errUnsupportedOS on non-Linux platforms.
func ExecChild() error {
	return errUnsupportedOS
}

// CheckSeccompLogAvailable always returns errUnsupportedOS on non-Linux platforms.
func CheckSeccompLogAvailable() error {
	return errUnsupportedOS
}

// Write always returns errUnsupportedOS on non-Linux platforms.
func (*Helper) Write(_ []int16) error { return errUnsupportedOS }

// Lines returns a nil channel on non-Linux platforms.
func (*Helper) Lines() <-chan Detection { return nil }

// DroppedLines returns 0 on non-Linux platforms.
func (*Helper) DroppedLines() uint64 { return 0 }

// DroppedInvalidKeywords returns 0 on non-Linux platforms.
func (*Helper) DroppedInvalidKeywords() uint64 { return 0 }

// Err returns errUnsupportedOS on non-Linux platforms.
func (*Helper) Err() error { return errUnsupportedOS }

// Close returns nil on non-Linux platforms.
func (*Helper) Close() error { return nil }
