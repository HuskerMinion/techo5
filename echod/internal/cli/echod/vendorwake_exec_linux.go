//go:build linux

package echod

import (
	"fmt"
	"os"
	"syscall"

	"github.com/spf13/cobra"
)

// execVendorWakeTest replaces the current echod process with vendorwake-exec
// so echod's ~200 MB address space is released immediately.
func execVendorWakeTest(_ *cobra.Command, execPath string, args []string) error {
	argv := append([]string{execPath}, args...)
	if err := syscall.Exec(execPath, argv, os.Environ()); err != nil {
		return fmt.Errorf("exec %s: %w", execPath, err)
	}
	return nil
}
