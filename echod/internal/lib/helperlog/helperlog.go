// Package helperlog gives the programs the daemon keeps running its log to write their errors to.
package helperlog

import (
	"os"
	"os/exec"
	"time"
)

// drain is how long after the program ends what it left in the pipe may still be read. Without a limit, a
// child of its own that kept the pipe open would keep Wait from returning.
const drain = time.Second

// stderr is the daemon's own, whatever file that is at the time. It is not an *os.File on purpose: given
// one, os/exec hands the program the file itself.
type stderr struct{}

func (stderr) Write(p []byte) (int, error) { return os.Stderr.Write(p) }

// Attach sends cmd's errors to the daemon's log through a pipe. Given os.Stderr itself, a program that
// runs for months goes on writing to the file it was started with after the log was moved aside
// (feature/maintenance moveLogAside), out of sight of a report, and keeps that file's space from being
// given back once it is deleted.
func Attach(cmd *exec.Cmd) {
	cmd.Stderr = stderr{}
	cmd.WaitDelay = drain
}
