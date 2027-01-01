//go:build dot && iris

package security

import (
	"errors"
	"os"
	"os/exec"
	"strings"
)

func init() {
	startSSH = irisStartSSH
}

// irisStartSSH is defaultStartSSH's: keys only (-s).
func irisStartSSH() error {
	adoptManaged()
	ensureDropbearSees(readKeys())
	if err := os.MkdirAll(hostKeys, 0o700); err != nil {
		return err
	}
	out, err := exec.Command("dropbear", "-R", "-s", "-p", "22", "-P", pidFile).CombinedOutput()
	if err != nil {
		return errors.New(strings.TrimSpace(err.Error() + ": " + string(out)))
	}
	return nil
}
