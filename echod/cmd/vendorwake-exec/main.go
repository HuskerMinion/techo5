// Command vendorwake-exec is the tiny standalone sandbox launcher and on-device
// test runner for the 32-bit ARM bionic pryon_stream wake-word helper.
//
// With no arguments, it reads a validated JSON ChildConfig from inherited fd 3,
// sets up the read-only chroot, namespaces, rlimits, unprivileged UID/GID, and
// ARM seccomp allow-list filter, and execs /pryon_stream.
//
// With the "test" subcommand, it streams a 16 kHz mono 16-bit PCM WAV file
// through the sandboxed helper without loading echod's hardware components.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake"
	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/sandbox"
)

func main() {
	if len(os.Args) == 1 {
		// ExecChild only comes back when the helper could not be started: on success it is the helper.
		err := sandbox.ExecChild()
		fmt.Fprintf(os.Stderr, "vendorwake-exec: %v\n", err)
		os.Exit(1)
	}

	switch os.Args[1] {
	case "test":
		if err := runTest(os.Args[2:], os.Stdout, os.Stderr); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				os.Exit(0)
			}
			fmt.Fprintf(os.Stderr, "vendorwake-exec test: %v\n", err)
			os.Exit(1)
		}
	case "adopt":
		if err := runAdopt(os.Args[2:], os.Stdout); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				os.Exit(0)
			}
			fmt.Fprintf(os.Stderr, "vendorwake-exec adopt: %v\n", err)
			os.Exit(1)
		}
	case "extract":
		if err := runExtract(os.Args[2:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				os.Exit(0)
			}
			fmt.Fprintf(os.Stderr, "vendorwake-exec extract: %v\n", err)
			os.Exit(1)
		}
	case "-h", "--help", "help":
		printUsage(os.Stdout)
	default:
		fmt.Fprintf(os.Stderr, "vendorwake-exec: unknown subcommand %q\n\n", os.Args[1])
		printUsage(os.Stderr)
		os.Exit(2)
	}
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage:")
	fmt.Fprintln(w, "  vendorwake-exec")
	fmt.Fprintln(w, "      Internal sandbox launcher (reads config from inherited fd 3, execs /pryon_stream).")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "  vendorwake-exec test --store DIR --wav FILE [--helper PATH] [--locale LOCALE] [--uid UID] [--as-limit-mb MB] [--trace] [--verbose]")
	fmt.Fprintln(w, "      Stream a 16 kHz mono 16-bit PCM WAV file through the sandboxed Pryon helper.")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "  vendorwake-exec adopt --system DIR --store DIR [--davs DIR] [--locales L1,L2] [--words W1,W2] [--dry-run]")
	fmt.Fprintln(w, "      Copy the engine from a read-only Fire OS /system into <store>/vendor-wake (as echod tools")
	fmt.Fprintln(w, "      vendor-wake-adopt does, without starting a second echod beside the daemon).")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "  vendorwake-exec extract")
	fmt.Fprintln(w, "      Internal confined parser child (reads range requests on fd 3, streams staged files on fd 4).")
}

// runAdopt is echod tools vendor-wake-adopt in the small launcher, for the copy made while the daemon
// runs (techo5-vendor-wake-adopt): echod's own start would take about 200 MB and its components beside
// the running daemon.
func runAdopt(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("adopt", flag.ContinueOnError)
	system := fs.String("system", "", "mounted Fire OS /system directory (read-only)")
	davs := fs.String("davs", vendorwake.DavsDir, "Fire OS's downloads, read for Alexa when --system has none (empty: don't look)")
	store := fs.String("store", "", "writable device store directory")
	locales := fs.String("locales", "", "extra comma-separated locales to adopt alongside en-US")
	words := fs.String("words", "", "comma-separated words besides Alexa to copy (keyword folder names such as COMPUTER); the words the store holds are kept")
	dryRun := fs.Bool("dry-run", false, "plan and verify without writing to --store")
	build := fs.String("techo5-build", os.Getenv("TECHO5_BUILD"), "TECHO5 build string for the manifest (default: $TECHO5_BUILD, which echod sets)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || *system == "" || *store == "" {
		return errors.New("needs --system and --store, and nothing else")
	}
	var ls []string
	for _, l := range strings.Split(*locales, ",") {
		if l = strings.TrimSpace(l); l != "" {
			ls = append(ls, l)
		}
	}
	var ws []string
	for _, w := range strings.Split(*words, ",") {
		if w = strings.TrimSpace(w); w != "" {
			ws = append(ws, w)
		}
	}
	res, err := vendorwake.Adopt(vendorwake.Options{SystemDir: *system, DavsDir: *davs, StoreDir: *store, Locales: ls, Words: ws, DryRun: *dryRun, TECHO5Build: *build})
	if err != nil {
		return err
	}
	if !res.Found {
		fmt.Fprintln(out, "no Pryon in this firmware")
		return nil
	}
	if !res.DryRun {
		// The setup page offers these to tick (the unit's own Fire OS, a Dot).
		if err := vendorwake.RecordFoundWords(*store, res.FoundWords); err != nil {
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
}

type testOptions struct {
	storeDir         string
	helperPath       string
	execPath         string
	wavPath          string
	locale           string
	uid              int
	memoryLimitBytes uint64
	noMemoryLimit    bool
	verbose          bool
	realtime         bool
	words            []string
	trace            bool
	seccompLog       bool
}

const (
	defaultASLimitMB = int(sandbox.DefaultMemoryLimitBytes / (1024 * 1024))
	maxASLimitMB     = int(sandbox.MaxMemoryLimitBytes / (1024 * 1024))
)

func parseTestFlags(args []string, stderr io.Writer) (testOptions, error) {
	fs := flag.NewFlagSet("vendorwake-exec test", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		opts      testOptions
		asLimitMB int
	)

	fs.StringVar(&opts.storeDir, "store", "", "store directory containing vendor-wake/ (required)")
	fs.StringVar(&opts.helperPath, "helper", sandbox.DefaultHelperPath, "path to the shipped pryon_stream binary")
	fs.StringVar(&opts.execPath, "exec", "", "path to vendorwake-exec binary (defaults to this executable)")
	fs.StringVar(&opts.wavPath, "wav", "", "path to a 16 kHz mono 16-bit PCM WAV file (required)")
	fs.StringVar(&opts.locale, "locale", "en-US", "keyword model locale inside vendor-wake/")
	wordsFlag := fs.String("words", "ALEXA", fmt.Sprintf("comma-separated words to run at once in the one helper (folder names such as ALEXA,COMPUTER; at most %d)", sandbox.MaxModelSets))
	fs.IntVar(&opts.uid, "uid", sandbox.DefaultUID, fmt.Sprintf("unprivileged numeric UID/GID for the sandboxed helper (%d-%d)", sandbox.ReservedUIDMin, sandbox.ReservedUIDMax))
	fs.IntVar(&asLimitMB, "as-limit-mb", defaultASLimitMB, fmt.Sprintf("RLIMIT_AS cap in MiB for pryon_stream (0 = no RLIMIT_AS, max %d)", maxASLimitMB))
	fs.BoolVar(&opts.trace, "trace", false, "enable sandbox launcher and helper step tracing on stderr (also VENDORWAKE_TRACE=1)")
	fs.BoolVar(&opts.verbose, "verbose", false, "forward Pryon library logs to stderr")
	fs.BoolVar(&opts.realtime, "realtime", false, "stream at real-time pace (20 ms per chunk) instead of as fast as the helper reads")

	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: vendorwake-exec test --store DIR --wav FILE [--helper PATH] [--locale LOCALE] [--words ALEXA,COMPUTER] [--uid UID] [--as-limit-mb MB] [--trace] [--verbose]")
		fmt.Fprintln(stderr, "")
		fmt.Fprintln(stderr, "Spawns the sandboxed pryon_stream helper using adopted files from --store,")
		fmt.Fprintln(stderr, "streams a 16 kHz mono 16-bit PCM WAV file in 20 ms chunks, faster than real time unless")
		fmt.Fprintln(stderr, "--realtime (Pryon drops words when fed fast: use --realtime for any measurement),")
		fmt.Fprintln(stderr, "and prints each detection with its timestamp in the file. Must be run as root.")
		fmt.Fprintln(stderr, "")
		fmt.Fprintln(stderr, "For syscall discovery on Linux 4.14+, set VENDORWAKE_SECCOMP_LOG=1 to log")
		fmt.Fprintln(stderr, "disallowed syscalls via SECCOMP_RET_LOG. On older 3.x/4.9 kernels,")
		fmt.Fprintln(stderr, "SECCOMP_RET_LOG is unsupported and refused; use strace instead.")
		fmt.Fprintln(stderr, "")
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		return testOptions{}, err
	}
	if fs.NArg() > 0 {
		return testOptions{}, fmt.Errorf("unexpected positional arguments: %v", fs.Args())
	}
	if opts.storeDir == "" {
		return testOptions{}, errors.New("--store is required")
	}
	if opts.wavPath == "" {
		return testOptions{}, errors.New("--wav is required")
	}
	for _, w := range strings.Split(*wordsFlag, ",") {
		if w = strings.TrimSpace(w); w != "" {
			opts.words = append(opts.words, w)
		}
	}
	if len(opts.words) == 0 || len(opts.words) > sandbox.MaxModelSets {
		return testOptions{}, fmt.Errorf("--words takes 1 to %d words, got %d", sandbox.MaxModelSets, len(opts.words))
	}
	if err := sandbox.ValidateReservedID("--uid", opts.uid); err != nil {
		return testOptions{}, err
	}
	if asLimitMB < 0 {
		return testOptions{}, fmt.Errorf("--as-limit-mb must be >= 0, got %d", asLimitMB)
	}
	if asLimitMB > maxASLimitMB {
		return testOptions{}, fmt.Errorf("--as-limit-mb %d exceeds maximum %d", asLimitMB, maxASLimitMB)
	}
	if asLimitMB == 0 {
		opts.noMemoryLimit = true
		opts.memoryLimitBytes = 0
	} else {
		opts.memoryLimitBytes = uint64(asLimitMB) * 1024 * 1024
	}

	opts.trace = opts.trace || os.Getenv("VENDORWAKE_TRACE") == "1"
	opts.seccompLog = os.Getenv("VENDORWAKE_SECCOMP_LOG") == "1"
	return opts, nil
}

func runTest(args []string, stdout, stderr io.Writer) error {
	opts, err := parseTestFlags(args, stderr)
	if err != nil {
		return err
	}
	if os.Geteuid() != 0 {
		return errors.New("must be run as root to set up the sandbox")
	}

	execPath := opts.execPath
	if execPath == "" {
		if self, err := os.Executable(); err == nil && self != "" {
			execPath = self
		} else {
			execPath = sandbox.DefaultExecPath
		}
	}

	if opts.seccompLog {
		fmt.Fprintln(stderr, "warning: VENDORWAKE_SECCOMP_LOG=1 enabled; seccomp will log and allow unlisted syscalls")
	}

	var manifests []string
	for _, w := range opts.words {
		m, err := sandbox.WordManifest(opts.locale, w)
		if err != nil {
			return err
		}
		manifests = append(manifests, m)
	}

	samples, err := sandbox.ReadWAVPCM16(opts.wavPath)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	helper, err := sandbox.Spawn(ctx, sandbox.Config{
		Store:            opts.storeDir,
		HelperPath:       opts.helperPath,
		ExecPath:         execPath,
		Manifest:         manifests[0],
		ExtraManifests:   manifests[1:],
		UID:              opts.uid,
		GID:              opts.uid,
		MemoryLimitBytes: opts.memoryLimitBytes,
		NoMemoryLimit:    opts.noMemoryLimit,
		Verbose:          opts.verbose,
		Trace:            opts.trace,
		SeccompLog:       opts.seccompLog,
	})
	if err != nil {
		return err
	}

	durationSec := float64(len(samples)) / float64(sandbox.SampleRate)
	fmt.Fprintf(stdout, "%s: %d samples (%.2fs at %d Hz), locale %s, words %s, uid %d\n",
		opts.wavPath, len(samples), durationSec, sandbox.SampleRate, opts.locale, strings.Join(opts.words, ","), opts.uid)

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
			beginSec := float64(det.Begin) / float64(sandbox.SampleRate)
			endSec := float64(det.End) / float64(sandbox.SampleRate)
			set := "?"
			if det.Set >= 0 && det.Set < len(opts.words) {
				set = opts.words[det.Set]
			}
			fmt.Fprintf(stdout, "  %-9s keyword=%q type=%d begin=%.3fs end=%.3fs (samples %d..%d) set=%s\n",
				kind, det.Keyword, det.Type, beginSec, endSec, det.Begin, det.End, set)
		}
	}()

	var writeErr error
	for off := 0; off < len(samples); off += sandbox.FrameSamples {
		end := off + sandbox.FrameSamples
		if end > len(samples) {
			end = len(samples)
		}
		if opts.realtime {
			time.Sleep(time.Duration(end-off) * time.Second / time.Duration(sandbox.SampleRate))
		}
		if err := helper.Write(samples[off:end]); err != nil {
			writeErr = fmt.Errorf("write audio at %.2fs: %w", float64(off)/float64(sandbox.SampleRate), err)
			break
		}
	}

	closeErr := helper.Close()
	<-readerDone

	fmt.Fprintf(stdout, "summary: %d accept(s), %d near-miss(es)", accepts, nearMisses)
	if other > 0 {
		fmt.Fprintf(stdout, ", %d other", other)
	}
	fmt.Fprintf(stdout, " over %.2fs\n", durationSec)

	if writeErr != nil {
		return writeErr
	}
	return closeErr
}
