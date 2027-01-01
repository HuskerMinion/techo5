package echod

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake"
	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/rangefeed"
	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/upload"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

const maxVendorWakeURLBytes = 2048

// Package hooks overridden in tests.
var (
	vendorWakeBoard   = func() string { return layout.Board }
	openVendorWakeURL = func(ctx context.Context, rawURL string, allowLoopback bool) (*rangefeed.Job, func(), error) {
		job, tr, err := rangefeed.OpenHTTPWithLoopback(ctx, rawURL, upload.SourceOptions(), allowLoopback)
		if err != nil {
			return nil, nil, err
		}
		return job, tr.Close, nil
	}
)

// newVendorWakeCmd groups on-device vendor wake-word engine management commands.
func newVendorWakeCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "vendor-wake",
		Short: "Manage Amazon's wake-word engine on this device",
	}
	c.AddCommand(newVendorWakeAdoptURLCmd())
	return c
}

// newVendorWakeAdoptURLCmd streams a Fire OS system image over HTTP Range
// requests (normally over an SSH reverse tunnel to 127.0.0.1 with --via-ssh-tunnel)
// and runs the same upload.Run adoption job that the setup page uses.
func newVendorWakeAdoptURLCmd() *cobra.Command {
	var (
		fromURL      string
		fromURLFile  string
		viaSSHTunnel bool
		storeDir     string
		board        string
		locales      []string
	)

	c := &cobra.Command{
		Use:   "adopt",
		Short: "Adopt Amazon's wake-word engine from a Fire OS backup served over HTTP",
		Long: "Reads only the needed ranges of a Fire OS system image from a temporary\n" +
			"HTTP Range server (by default over an SSH reverse tunnel started by\n" +
			"tools/install-athena.py with --via-ssh-tunnel and --from-url -), verifies\n" +
			"the board, and adopts Amazon's Pryon wake-word libraries and Alexa models\n" +
			"into the device store. Refuses to run while another adoption job is active\n" +
			"on the setup page or CLI.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			rawURL, err := readVendorWakeURL(fromURL, fromURLFile, cmd.InOrStdin())
			if err != nil {
				return err
			}
			if _, ok := upload.BoardFor(board); !ok {
				return fmt.Errorf("unsupported board %q", board)
			}

			vendorwake.TECHO5Build = layout.VersionString()

			baseCtx := cmd.Context()
			if baseCtx == nil {
				baseCtx = context.Background()
			}
			sigCtx, stopSig := signal.NotifyContext(baseCtx, os.Interrupt, syscall.SIGTERM)
			defer stopSig()
			ctx, cancel := context.WithTimeout(sigCtx, rangefeed.DefaultJobTimeout)
			defer cancel()

			job, closeFn, err := openVendorWakeURL(ctx, rawURL, viaSSHTunnel)
			if err != nil {
				return formatVendorWakeAdoptErr(err)
			}
			if closeFn != nil {
				defer closeFn()
			}

			out := cmd.OutOrStdout()
			var lastMsg string
			res, err := upload.RunWithHooks(ctx, job, board, storeDir, locales, upload.Hooks{
				OnProgress: func(p rangefeed.Progress) {
					msg := strings.TrimSpace(p.Message)
					if msg == "" || msg == lastMsg {
						return
					}
					lastMsg = msg
					fmt.Fprintln(out, msg)
				},
			})
			if err != nil {
				return formatVendorWakeAdoptErr(err)
			}
			fmt.Fprintf(out, "vendor-wake: adopted %d files, %d bytes, locales %s, build %s, pryon_sha256 %s, linker_sha256 %s\n",
				res.Files, res.Bytes, strings.Join(res.Locales, ","), res.BuildID, res.PryonSHA256, res.LinkerSHA256)
			if res.UnseenBuild {
				fmt.Fprintf(out, "vendor-wake: warning: libpryon.so/linker build not seen before (pryon_sha256=%s linker_sha256=%s)\n",
					res.PryonSHA256, res.LinkerSHA256)
			}
			return nil
		},
	}

	c.Flags().StringVar(&fromURL, "from-url", "", "http:// URL of the Fire OS system image (/<token>/<file>), or '-' to read from stdin")
	c.Flags().StringVar(&fromURLFile, "from-url-file", "", "path to a 0600 file containing the http:// URL")
	c.Flags().BoolVar(&viaSSHTunnel, "via-ssh-tunnel", false, "allow http://127.0.0.1:<port>/... reached via an SSH reverse tunnel")
	c.Flags().StringVar(&storeDir, "store", vendorwake.StoreDir, "writable device store directory")
	c.Flags().StringVar(&board, "board", vendorWakeBoard(), "target Echo board name (defaults to this device)")
	c.Flags().StringSliceVar(&locales, "locales", nil, "extra comma-separated locales to adopt alongside en-US")
	return c
}

func readVendorWakeURL(fromURL, fromURLFile string, stdin io.Reader) (string, error) {
	if fromURL != "" && fromURLFile != "" {
		return "", errors.New("cannot specify both --from-url and --from-url-file")
	}
	if fromURL == "" && fromURLFile == "" {
		return "", errors.New("--from-url or --from-url-file is required")
	}
	if fromURLFile != "" {
		return readVendorWakeURLFile(fromURLFile)
	}
	if fromURL == "-" {
		return readVendorWakeURLStream(stdin, "stdin")
	}
	return fromURL, nil
}

func readVendorWakeURLFile(path string) (string, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return "", fmt.Errorf("open --from-url-file: %w", err)
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil {
		return "", fmt.Errorf("stat --from-url-file: %w", err)
	}
	if !fi.Mode().IsRegular() {
		return "", errors.New("--from-url-file must be a regular file")
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("--from-url-file %q must not be group- or world-accessible (got mode %04o, want 0600)", path, fi.Mode().Perm())
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return "", errors.New("--from-url-file: unable to verify file owner")
	}
	if int(st.Uid) != os.Geteuid() {
		return "", fmt.Errorf("--from-url-file %q must be owned by uid %d (got uid %d)", path, os.Geteuid(), st.Uid)
	}
	if fi.Size() > maxVendorWakeURLBytes {
		return "", fmt.Errorf("--from-url-file exceeds %d bytes", maxVendorWakeURLBytes)
	}
	return readVendorWakeURLStream(f, "--from-url-file")
}

func readVendorWakeURLStream(r io.Reader, source string) (string, error) {
	if r == nil {
		return "", fmt.Errorf("%s is empty", source)
	}
	data, err := io.ReadAll(io.LimitReader(r, maxVendorWakeURLBytes+1))
	if err != nil {
		return "", fmt.Errorf("read URL from %s: %w", source, err)
	}
	if len(data) > maxVendorWakeURLBytes {
		return "", fmt.Errorf("URL from %s exceeds %d bytes", source, maxVendorWakeURLBytes)
	}
	raw := strings.TrimSuffix(strings.TrimSuffix(string(data), "\n"), "\r")
	if raw == "" {
		return "", fmt.Errorf("no URL provided on %s", source)
	}
	if strings.ContainsAny(raw, "\r\n") {
		return "", fmt.Errorf("URL from %s must be a single line", source)
	}
	return raw, nil
}

func formatVendorWakeAdoptErr(err error) error {
	if err == nil {
		return nil
	}
	kind, got, want := upload.ClassifyError(err)
	switch kind {
	case upload.ErrKindBusy:
		return fmt.Errorf("another wake-engine adoption job is already running: %w", err)
	case upload.ErrKindNoEngine:
		return fmt.Errorf("no Amazon wake engine found in this file: %w", err)
	case upload.ErrKindWrongBoard:
		if got != "" && want != "" {
			return fmt.Errorf("this file is for %s, not %s: %w", got, want, err)
		}
		return fmt.Errorf("this file is for a different Echo model: %w", err)
	case upload.ErrKindAuth:
		return fmt.Errorf("the file server rejected the request: %w", err)
	case upload.ErrKindTimeout:
		return fmt.Errorf("timed out reading the file from the host: %w", err)
	case upload.ErrKindCanceled:
		return fmt.Errorf("adoption canceled: %w", err)
	case upload.ErrKindTooLarge:
		return fmt.Errorf("file or read limit exceeded: %w", err)
	case upload.ErrKindIncremental:
		return fmt.Errorf("incremental update file cannot be used; a full Fire OS system image is needed: %w", err)
	case upload.ErrKindEncrypted:
		return fmt.Errorf("encrypted image cannot be read: %w", err)
	case upload.ErrKindLowResources:
		return fmt.Errorf("insufficient memory or temporary space for adoption: %w", err)
	default:
		return err
	}
}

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
		davsDir   string
		storeDir  string
		locales   []string
		words     []string
		dryRun    bool
	)

	c := &cobra.Command{
		Use:   "vendor-wake-adopt",
		Short: "Adopt Pryon libraries and Alexa models from the unit's own Fire OS /system",
		Long: "Copies libpryon.so, its 32-bit ARM DT_NEEDED library closure, the 32-bit bionic\n" +
			"linker, and the ALEXA keyword models from a read-only Fire OS /system mount into\n" +
			"<store>/vendor-wake as a mini root for the sandboxed helper.\n\n" +
			"Where that system has no Alexa in any language, the models Fire OS downloaded\n" +
			"(--davs) are read instead. Nothing is written outside --store, and nothing is\n" +
			"rewritten when the existing manifest and file checksums already match.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			res, err := vendorwake.Adopt(vendorwake.Options{
				SystemDir: systemDir,
				DavsDir:   davsDir,
				StoreDir:  storeDir,
				Locales:   locales,
				Words:     words,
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

			if !res.DryRun {
				if err := vendorwake.RecordFoundWords(storeDir, res.FoundWords); err != nil {
					fmt.Fprintf(out, "vendor-wake: warning: could not record the words found: %v\n", err)
				}
			}
			action := "adopted"
			switch {
			case res.UpToDate:
				action = "up to date"
			case res.DryRun:
				action = "dry-run (would adopt)"
			}
			fmt.Fprintf(out, "vendor-wake: %s: %d files, %d bytes, locales %s, words %s, found words %s, build %s, pryon_sha256 %s, linker_sha256 %s\n",
				action, res.Files, res.Bytes, strings.Join(res.Locales, ","), strings.Join(res.Words, ","), strings.Join(res.FoundWords.Words(), ","), res.BuildID, res.PryonSHA256, res.LinkerSHA256)
			if res.UnseenBuild {
				fmt.Fprintf(out, "vendor-wake: warning: libpryon.so/linker build not seen before (pryon_sha256=%s linker_sha256=%s)\n",
					res.PryonSHA256, res.LinkerSHA256)
			}
			return nil
		},
	}

	c.Flags().StringVar(&systemDir, "system", "", "mounted Fire OS /system directory (read-only)")
	c.Flags().StringVar(&davsDir, "davs", vendorwake.DavsDir, "Fire OS's downloads, read for Alexa when --system has none (empty: don't look)")
	c.Flags().StringVar(&storeDir, "store", "", "writable device store directory")
	c.Flags().StringSliceVar(&locales, "locales", nil, "extra comma-separated locales to adopt alongside en-US")
	c.Flags().StringSliceVar(&words, "words", nil, "comma-separated words besides Alexa to copy (keyword folder names such as COMPUTER); the words the store holds are kept")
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
