package echod

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// newVendorWakeAdoptCmd adopts Amazon's Pryon wake-word libraries, 32-bit bionic
// linker, and Alexa keyword models from the unit's own mounted Fire OS /system
// partition into the device store. Boot scripts call it once per boot; when the
// store already matches the mounted firmware build and locales, nothing is written.
//
// Note: because this subcommand lives inside echod, running it constructs
// echod's registered components via package init() before Cobra dispatches
// here. It runs once during boot before the daemon starts and has been verified
// on-device, so it remains in echod.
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
				// The same string the daemon hands the on-demand copy (vendorwake.TECHO5Build), so the two
				// agree and neither makes the other rewrite the manifest.
				TECHO5Build: layout.VersionString(),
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

// newVendorWakeTestCmd is a thin wrapper that execs the standalone
// vendorwake-exec binary's "test" subcommand.
//
// On-device tests should run `/usr/local/lib/techo5/vendorwake-exec test ...`
// directly instead of `echod tools vendor-wake-test`, because starting echod
// runs component init() functions (~200 MB RSS and hardware touches) before
// Cobra hands off to this wrapper.
func newVendorWakeTestCmd() *cobra.Command {
	var (
		storeDir   string
		helperPath string
		execPath   string
		wavPath    string
		locale     string
		uid        int
		verbose    bool
	)

	c := &cobra.Command{
		Use:   "vendor-wake-test",
		Short: "Wrapper that execs vendorwake-exec test to test the sandboxed Pryon helper",
		Long: "Thin wrapper that execs `vendorwake-exec test` with the provided flags.\n\n" +
			"IMPORTANT: For on-device testing, run `/usr/local/lib/techo5/vendorwake-exec test`\n" +
			"directly instead of `echod tools vendor-wake-test` so a second full echod\n" +
			"process (and its component init() hooks) is never started beside the daemon.\n\n" +
			"Must be run as root. For syscall discovery on Linux 4.14+, set\n" +
			"VENDORWAKE_SECCOMP_LOG=1; on older 3.x/4.9 kernels, use strace instead.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if os.Geteuid() != 0 {
				return errors.New("vendor-wake-test must be run as root to set up the sandbox")
			}
			if err := vendorwake.ValidateReservedID("--uid", uid); err != nil {
				return err
			}

			args := []string{
				"test",
				"--store", storeDir,
				"--helper", helperPath,
				"--wav", wavPath,
				"--locale", locale,
				"--uid", strconv.Itoa(uid),
			}
			if verbose {
				args = append(args, "--verbose")
			}
			return execVendorWakeTest(cmd, execPath, args)
		},
	}

	c.Flags().StringVar(&storeDir, "store", "", "store directory containing vendor-wake/")
	c.Flags().StringVar(&helperPath, "helper", vendorwake.DefaultHelperPath, "path to the shipped pryon_stream binary")
	c.Flags().StringVar(&execPath, "exec", vendorwake.DefaultExecPath, "path to the standalone vendorwake-exec binary")
	c.Flags().StringVar(&wavPath, "wav", "", "path to a 16 kHz mono 16-bit PCM WAV file")
	c.Flags().StringVar(&locale, "locale", "en-US", "keyword model locale inside vendor-wake/")
	c.Flags().IntVar(&uid, "uid", vendorwake.DefaultUID, fmt.Sprintf("unprivileged numeric UID/GID for the sandboxed helper (%d-%d)", vendorwake.ReservedUIDMin, vendorwake.ReservedUIDMax))
	c.Flags().BoolVar(&verbose, "verbose", false, "forward Pryon library logs to stderr")
	_ = c.MarkFlagRequired("store")
	_ = c.MarkFlagRequired("wav")
	return c
}
