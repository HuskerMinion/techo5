package echod

import "github.com/spf13/cobra"

// boardTools are the tools only some builds have, added by their own files.
var boardTools []func() *cobra.Command

func newToolsCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "tools",
		Short: "Hardware diagnostics run on the device",
		Long: "Direct access to the Echo Dot's audio and LED hardware, for characterising it\n" +
			"and for checking a unit after install.",
	}
	c.AddCommand(newMicCmd(), newLEDCmd(), newClockCmd(), newInfoCmd(), newButtonsCmd(), newI2CCmd(), newMuteCmd(),
		newMixerCmd(), newPlayCmd(), newWakeCmd(), newVoiceCmd(), newMediaCmd(), newEchoCmd(),
		newRemountCmd(), newKernelCmd(), newVendorWakeCmd(), newVendorWakeAdoptCmd(), newVendorWakeTestCmd(), newSecurityCheckCmd())
	for _, tool := range boardTools {
		c.AddCommand(tool())
	}
	return c
}
