//go:build linux

package update

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

// ErrMoveInProgress says the installer is moving this device between Linux 4.9 and 6.18. It holds
// the store's update lock and has written the gate file; every writer of the store waits until it
// finishes. It is not a failure of the update, which the normal schedule tries again later.
var ErrMoveInProgress = errors.New("update: a move to Linux 6.18 is in progress; updates wait until it finishes")

// gateName is the durable gate the installer writes first and removes last. The lock is released at
// every reboot; the gate covers the gaps between them.
const gateName = "migrating-618"

// lockName is the advisory lock every writer of the store takes (flock).
const lockName = ".update.lock"

// lockWait bounds the wait for another writer: past it the update fails closed.
var lockWait = 30 * time.Second

// heldLock is the open lock file while one update or rollback runs. It is set and cleared under the
// installing mutex, and handed to slotctl as descriptor 3 so a child keeps the lock if this process dies.
var heldLock *os.File

func gateUp(root string) bool {
	_, err := os.Lstat(filepath.Join(root, gateName))
	return err == nil
}

// GateUp reports whether a move to 6.18 is in progress.
func GateUp() bool { return storeRoot() != storeDir && gateUp(storeRoot()) }

// lockStore refuses while the gate is up, takes $S/.update.lock exclusively (waiting up to lockWait),
// and reads the gate again under the lock. The returned function releases the lock; the file stays
// open until then.
func lockStore() (func(), error) { return lockStoreWait(lockWait) }

// lockStoreWait is lockStore with its own bound on the wait.
func lockStoreWait(wait time.Duration) (func(), error) {
	root := storeRoot()
	if root == storeDir {
		// Not the Dot layout (/store/techo5 with its marker): the Show and Spot store is mounted
		// read-only while running, so the lock file cannot be made there. No gate, no lock.
		return func() {}, nil
	}
	if gateUp(root) {
		return nil, ErrMoveInProgress
	}
	f, err := os.OpenFile(filepath.Join(root, lockName), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("update: opening the update lock: %w", err)
	}
	deadline := time.Now().Add(wait)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if err != syscall.EWOULDBLOCK && err != syscall.EINTR {
			f.Close()
			return nil, fmt.Errorf("update: taking the update lock: %w", err)
		}
		if time.Now().After(deadline) {
			f.Close()
			return nil, errors.New("update: another writer holds the update lock; try again in a moment")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if gateUp(root) {
		syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
		return nil, ErrMoveInProgress
	}
	heldLock = f
	return func() {
		heldLock = nil
		syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
	}, nil
}

// LockStore is lockStore for another package's writers (the kernel restore commands). The file is
// returned so the caller can hand it to its children as descriptor 3.
func LockStore() (*os.File, func(), error) {
	rel, err := lockStore()
	if err != nil {
		return nil, nil, err
	}
	return heldLock, rel, nil // nil file on a layout with no lock
}

// withLock gives a slotctl child the lock as descriptor 3 (T5_LOCK_FD=3) while one is held.
func withLock(cmd *exec.Cmd) *exec.Cmd {
	if heldLock != nil {
		cmd.ExtraFiles = []*os.File{heldLock}
		cmd.Env = append(os.Environ(), "T5_LOCK_FD=3")
	}
	return cmd
}
