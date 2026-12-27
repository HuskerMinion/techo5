//go:build !dot && !panel

package echod

import (
	"github.com/spf13/cobra"

	"github.com/HuskerMinion/techo5/echod/internal/feature/display"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/screen"
)

func init() {
	boardTools = append(boardTools, newBootSplashCmd)
}

// newBootSplashCmd puts the TECHO5 mark on the panel and exits (`techo5 tools boot-splash`). On the 6.18
// kernels the bootloader's logo is gone once the display driver starts, and the daemon opens the screen
// about 20 seconds later (#1264): boot.sh runs this in between.
func newBootSplashCmd() *cobra.Command {
	return &cobra.Command{
		Use:          "boot-splash",
		Short:        "Show the TECHO5 mark until the daemon draws",
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(*cobra.Command, []string) error {
			dev, err := screen.OpenStill()
			if err != nil {
				return err
			}
			defer dev.Close()
			display.BootStill(dev.Canvas())
			if err := dev.Present(); err != nil {
				return err
			}
			return dev.Settle()
		},
	}
}
