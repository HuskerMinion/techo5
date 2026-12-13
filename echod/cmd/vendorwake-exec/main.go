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
	"syscall"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/sandbox"
)

func main() {
	if len(os.Args) == 1 {
		if err := sandbox.ExecChild(); err != nil {
			fmt.Fprintf(os.Stderr, "vendorwake-exec: %v\n", err)
			os.Exit(1)
		}
		return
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
	fmt.Fprintln(w, "  vendorwake-exec test --store DIR --wav FILE [--helper PATH] [--locale LOCALE] [--uid UID] [--verbose]")
	fmt.Fprintln(w, "      Stream a 16 kHz mono 16-bit PCM WAV file through the sandboxed Pryon helper.")
}

func runTest(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("vendorwake-exec test", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		storeDir   string
		helperPath string
		execPath   string
		wavPath    string
		locale     string
		uid        int
		verbose    bool
	)

	fs.StringVar(&storeDir, "store", "", "store directory containing vendor-wake/ (required)")
	fs.StringVar(&helperPath, "helper", sandbox.DefaultHelperPath, "path to the shipped pryon_stream binary")
	fs.StringVar(&execPath, "exec", "", "path to vendorwake-exec binary (defaults to this executable)")
	fs.StringVar(&wavPath, "wav", "", "path to a 16 kHz mono 16-bit PCM WAV file (required)")
	fs.StringVar(&locale, "locale", "en-US", "keyword model locale inside vendor-wake/")
	fs.IntVar(&uid, "uid", sandbox.DefaultUID, fmt.Sprintf("unprivileged numeric UID/GID for the sandboxed helper (%d-%d)", sandbox.ReservedUIDMin, sandbox.ReservedUIDMax))
	fs.BoolVar(&verbose, "verbose", false, "forward Pryon library logs to stderr")

	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: vendorwake-exec test --store DIR --wav FILE [--helper PATH] [--locale LOCALE] [--uid UID] [--verbose]")
		fmt.Fprintln(stderr, "")
		fmt.Fprintln(stderr, "Spawns the sandboxed pryon_stream helper using adopted files from --store,")
		fmt.Fprintln(stderr, "streams a 16 kHz mono 16-bit PCM WAV file in 20 ms chunks faster than real time,")
		fmt.Fprintln(stderr, "and prints each detection with its timestamp in the file. Must be run as root.")
		fmt.Fprintln(stderr, "")
		fmt.Fprintln(stderr, "For syscall discovery on Linux 4.14+, set VENDORWAKE_SECCOMP_LOG=1 to log")
		fmt.Fprintln(stderr, "disallowed syscalls via SECCOMP_RET_LOG. On older 3.x/4.9 kernels,")
		fmt.Fprintln(stderr, "SECCOMP_RET_LOG is unsupported and refused; use strace instead.")
		fmt.Fprintln(stderr, "")
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected positional arguments: %v", fs.Args())
	}
	if os.Geteuid() != 0 {
		return errors.New("must be run as root to set up the sandbox")
	}
	if storeDir == "" {
		return errors.New("--store is required")
	}
	if wavPath == "" {
		return errors.New("--wav is required")
	}
	if err := sandbox.ValidateReservedID("--uid", uid); err != nil {
		return err
	}

	if execPath == "" {
		if self, err := os.Executable(); err == nil && self != "" {
			execPath = self
		} else {
			execPath = sandbox.DefaultExecPath
		}
	}

	seccompLog := os.Getenv("VENDORWAKE_SECCOMP_LOG") == "1"
	if seccompLog {
		fmt.Fprintln(stderr, "warning: VENDORWAKE_SECCOMP_LOG=1 enabled; seccomp will log and allow unlisted syscalls")
	}

	manifest, err := sandbox.DefaultManifest(locale)
	if err != nil {
		return err
	}

	samples, err := sandbox.ReadWAVPCM16(wavPath)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	helper, err := sandbox.Spawn(ctx, sandbox.Config{
		Store:      storeDir,
		HelperPath: helperPath,
		ExecPath:   execPath,
		Manifest:   manifest,
		UID:        uid,
		GID:        uid,
		Verbose:    verbose,
		SeccompLog: seccompLog,
	})
	if err != nil {
		return err
	}

	durationSec := float64(len(samples)) / float64(sandbox.SampleRate)
	fmt.Fprintf(stdout, "%s: %d samples (%.2fs at %d Hz), locale %s, uid %d\n",
		wavPath, len(samples), durationSec, sandbox.SampleRate, locale, uid)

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
			fmt.Fprintf(stdout, "  %-9s keyword=%q type=%d begin=%.3fs end=%.3fs (samples %d..%d)\n",
				kind, det.Keyword, det.Type, beginSec, endSec, det.Begin, det.End)
		}
	}()

	var writeErr error
	for off := 0; off < len(samples); off += sandbox.FrameSamples {
		end := off + sandbox.FrameSamples
		if end > len(samples) {
			end = len(samples)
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
