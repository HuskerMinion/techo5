//go:build !linux

package echod

import (
	"fmt"
	"os/exec"

	"github.com/spf13/cobra"
)

func execVendorWakeTest(cmd *cobra.Command, execPath string, args []string) error {
	c := exec.CommandContext(cmd.Context(), execPath, args...)
	c.Stdin = cmd.InOrStdin()
	c.Stdout = cmd.OutOrStdout()
	c.Stderr = cmd.ErrOrStderr()
	if err := c.Run(); err != nil {
		return fmt.Errorf("run %s: %w", execPath, err)
	}
	return nil
}
