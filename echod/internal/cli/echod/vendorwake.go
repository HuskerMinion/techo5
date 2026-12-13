package echod

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake"
)

// newVendorWakeAdoptCmd adopts Amazon's Pryon wake-word libraries, 32-bit bionic
// linker, and Alexa keyword models from the unit's own mounted Fire OS /system
// partition into the device store. Boot scripts call it once per boot; when the
// store already matches the mounted firmware build and locales, nothing is written.
func newVendorWakeAdoptCmd() *cobra.Command {
	var (
		systemDir string
		storeDir  string
		locales   []string
		dryRun    bool
	)

	c := &cobra.Command{
		Use:   "vendor-wake-adopt",
		Short: "Adopt Pryon libraries and Alexa models from the unit's own Fire OS /system",
		Long: "Copies libpryon.so, its 32-bit ARM DT_NEEDED library closure, the 32-bit bionic\n" +
			"linker, and the ALEXA keyword models from a read-only Fire OS /system mount into\n" +
			"<store>/vendor-wake as a mini root for the sandboxed helper.\n\n" +
			"Nothing is read from or written outside --system and --store, and nothing is\n" +
			"rewritten when the existing manifest and file checksums already match.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			res, err := vendorwake.Adopt(vendorwake.Options{
				SystemDir: systemDir,
				StoreDir:  storeDir,
				Locales:   locales,
				DryRun:    dryRun,
			})
			if err != nil {
				return err
			}

			out := cmd.OutOrStdout()
			if !res.Found {
				fmt.Fprintln(out, "no Pryon in this firmware")
				return nil
			}

			action := "adopted"
			switch {
			case res.UpToDate:
				action = "up to date"
			case res.DryRun:
				action = "dry-run (would adopt)"
			}
			fmt.Fprintf(out, "vendor-wake: %s: %d files, %d bytes, locales %s, build %s\n",
				action, res.Files, res.Bytes, strings.Join(res.Locales, ","), res.BuildID)
			return nil
		},
	}

	c.Flags().StringVar(&systemDir, "system", "", "mounted Fire OS /system directory (read-only)")
	c.Flags().StringVar(&storeDir, "store", "", "writable device store directory")
	c.Flags().StringSliceVar(&locales, "locales", nil, "extra comma-separated locales to adopt alongside en-US")
	c.Flags().BoolVar(&dryRun, "dry-run", false, "plan and verify without writing to --store")
	_ = c.MarkFlagRequired("system")
	_ = c.MarkFlagRequired("store")
	return c
}
