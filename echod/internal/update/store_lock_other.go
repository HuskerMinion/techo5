//go:build !linux

package update

import (
	"errors"
	"os"
	"os/exec"
	"time"
)

var ErrMoveInProgress = errors.New("update: a move to Linux 6.18 is in progress; updates wait until it finishes")

func GateUp() bool { return false }

func lockStore() (func(), error) { return func() {}, nil }

func LockStore() (*os.File, func(), error) { return nil, func() {}, nil }

func withLock(cmd *exec.Cmd) *exec.Cmd { return cmd }

func lockStoreWait(time.Duration) (func(), error) { return func() {}, nil }
