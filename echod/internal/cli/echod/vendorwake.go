package echod

import (
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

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

// newVendorWakeExecCmd is the hidden re-exec entry point that sets up the
// read-only chroot, namespaces, rlimits, unprivileged UID/GID, and seccomp
// filter before exec'ing /pryon_stream. It is invoked only by vendorwake.Spawn.
func newVendorWakeExecCmd() *cobra.Command {
	return &cobra.Command{
		Use:    "vendor-wake-exec",
		Short:  "Internal sandbox launcher for pryon_stream",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			return vendorwake.ExecChild()
		},
	}
}

// newVendorWakeTestCmd streams a 16 kHz mono 16-bit PCM WAV file through the
// sandboxed pryon_stream helper and prints every detection and summary count.
func newVendorWakeTestCmd() *cobra.Command {
	var (
		storeDir   string
		helperPath string
		wavPath    string
		locale     string
		uid        int
		verbose    bool
	)

	c := &cobra.Command{
		Use:   "vendor-wake-test",
		Short: "Stream a 16 kHz mono 16-bit WAV file through the sandboxed Pryon helper",
		Long: "Spawns the sandboxed pryon_stream helper using adopted files from --store,\n" +
			"streams a 16 kHz mono 16-bit PCM WAV file in 20 ms chunks faster than real time,\n" +
			"and prints each detection with its timestamp in the file. Must be run as root.\n\n" +
			"For syscall discovery on Linux 4.14+, set VENDORWAKE_SECCOMP_LOG=1 to log\n" +
			"disallowed syscalls via SECCOMP_RET_LOG. On older 3.x/4.9 kernels, SECCOMP_RET_LOG\n" +
			"is unsupported and refused; use strace for syscall discovery instead.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if os.Geteuid() != 0 {
				return errors.New("vendor-wake-test must be run as root to set up the sandbox")
			}
			if err := vendorwake.ValidateReservedID("--uid", uid); err != nil {
				return err
			}

			seccompLog := os.Getenv("VENDORWAKE_SECCOMP_LOG") == "1"
			if seccompLog {
				fmt.Fprintln(cmd.ErrOrStderr(), "warning: VENDORWAKE_SECCOMP_LOG=1 enabled; seccomp will log and allow unlisted syscalls")
			}

			manifest, err := vendorwake.DefaultManifest(locale)
			if err != nil {
				return err
			}

			samples, err := vendorwake.ReadWAVPCM16(wavPath)
			if err != nil {
				return err
			}

			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()

			helper, err := vendorwake.Spawn(ctx, vendorwake.Config{
				Store:      storeDir,
				HelperPath: helperPath,
				Manifest:   manifest,
				UID:        uid,
				GID:        uid,
				Verbose:    verbose,
				SeccompLog: seccompLog,
			})
			if err != nil {
				return err
			}

			out := cmd.OutOrStdout()
			durationSec := float64(len(samples)) / float64(vendorwake.SampleRate)
			fmt.Fprintf(out, "%s: %d samples (%.2fs at %d Hz), locale %s, uid %d\n",
				wavPath, len(samples), durationSec, vendorwake.SampleRate, locale, uid)

			var (
				accepts    int
				nearMisses int
				other      int
				readerDone = make(chan struct{})
			)
			go func() {
				defer close(readerDone)
				for det := range helper.Lines() {
					kind := fmt.Sprintf("type=%d", det.Type)
					switch det.Type {
					case 2:
						kind = "ACCEPT"
						accepts++
					case 0:
						kind = "NEAR-MISS"
						nearMisses++
					default:
						other++
					}
					beginSec := float64(det.Begin) / float64(vendorwake.SampleRate)
					endSec := float64(det.End) / float64(vendorwake.SampleRate)
					fmt.Fprintf(out, "  %-9s keyword=%q type=%d begin=%.3fs end=%.3fs (samples %d..%d)\n",
						kind, det.Keyword, det.Type, beginSec, endSec, det.Begin, det.End)
				}
			}()

			var writeErr error
			for off := 0; off < len(samples); off += vendorwake.FrameSamples {
				end := off + vendorwake.FrameSamples
				if end > len(samples) {
					end = len(samples)
				}
				if err := helper.Write(samples[off:end]); err != nil {
					writeErr = fmt.Errorf("write audio at %.2fs: %w", float64(off)/float64(vendorwake.SampleRate), err)
					break
				}
			}

			closeErr := helper.Close()
			<-readerDone

			fmt.Fprintf(out, "summary: %d accept(s), %d near-miss(es)", accepts, nearMisses)
			if other > 0 {
				fmt.Fprintf(out, ", %d other", other)
			}
			fmt.Fprintf(out, " over %.2fs\n", durationSec)

			if writeErr != nil {
				return writeErr
			}
			return closeErr
		},
	}

	c.Flags().StringVar(&storeDir, "store", "", "store directory containing vendor-wake/")
	c.Flags().StringVar(&helperPath, "helper", vendorwake.DefaultHelperPath, "path to the shipped pryon_stream binary")
	c.Flags().StringVar(&wavPath, "wav", "", "path to a 16 kHz mono 16-bit PCM WAV file")
	c.Flags().StringVar(&locale, "locale", "en-US", "keyword model locale inside vendor-wake/")
	c.Flags().IntVar(&uid, "uid", vendorwake.DefaultUID, fmt.Sprintf("unprivileged numeric UID/GID for the sandboxed helper (%d-%d)", vendorwake.ReservedUIDMin, vendorwake.ReservedUIDMax))
	c.Flags().BoolVar(&verbose, "verbose", false, "forward Pryon library logs to stderr")
	_ = c.MarkFlagRequired("store")
	_ = c.MarkFlagRequired("wav")
	return c
}
