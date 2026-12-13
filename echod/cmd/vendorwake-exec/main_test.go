package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/sandbox"
)

func TestParseTestFlagsDefaults(t *testing.T) {
	t.Setenv("VENDORWAKE_TRACE", "")
	t.Setenv("VENDORWAKE_SECCOMP_LOG", "")

	var stderr bytes.Buffer
	opts, err := parseTestFlags([]string{"--store", "/data/misc/techo5", "--wav", "/tmp/test.wav"}, &stderr)
	if err != nil {
		t.Fatalf("parseTestFlags failed: %v", err)
	}
	if opts.memoryLimitBytes != sandbox.DefaultMemoryLimitBytes {
		t.Errorf("memoryLimitBytes = %d, want %d", opts.memoryLimitBytes, sandbox.DefaultMemoryLimitBytes)
	}
	if opts.noMemoryLimit {
		t.Error("noMemoryLimit = true by default, want false")
	}
	if opts.trace {
		t.Error("trace = true by default, want false")
	}
	if opts.uid != sandbox.DefaultUID {
		t.Errorf("uid = %d, want %d", opts.uid, sandbox.DefaultUID)
	}
}

func TestParseTestFlagsASLimitAndTrace(t *testing.T) {
	t.Run("as-limit-mb zero disables RLIMIT_AS", func(t *testing.T) {
		t.Setenv("VENDORWAKE_TRACE", "")
		var stderr bytes.Buffer
		opts, err := parseTestFlags([]string{
			"--store", "/s",
			"--wav", "/w.wav",
			"--as-limit-mb", "0",
		}, &stderr)
		if err != nil {
			t.Fatalf("parseTestFlags failed: %v", err)
		}
		if !opts.noMemoryLimit || opts.memoryLimitBytes != 0 {
			t.Fatalf("got noMemoryLimit=%v memoryLimitBytes=%d, want true and 0",
				opts.noMemoryLimit, opts.memoryLimitBytes)
		}
	})

	t.Run("as-limit-mb custom value", func(t *testing.T) {
		t.Setenv("VENDORWAKE_TRACE", "")
		var stderr bytes.Buffer
		opts, err := parseTestFlags([]string{
			"--store", "/s",
			"--wav", "/w.wav",
			"--as-limit-mb", "256",
		}, &stderr)
		if err != nil {
			t.Fatalf("parseTestFlags failed: %v", err)
		}
		want := uint64(256 * 1024 * 1024)
		if opts.noMemoryLimit || opts.memoryLimitBytes != want {
			t.Fatalf("got noMemoryLimit=%v memoryLimitBytes=%d, want false and %d",
				opts.noMemoryLimit, opts.memoryLimitBytes, want)
		}
	})

	t.Run("as-limit-mb negative rejected", func(t *testing.T) {
		var stderr bytes.Buffer
		_, err := parseTestFlags([]string{
			"--store", "/s",
			"--wav", "/w.wav",
			"--as-limit-mb", "-1",
		}, &stderr)
		if err == nil || !strings.Contains(err.Error(), "--as-limit-mb must be >= 0") {
			t.Fatalf("err = %v, want >= 0 error", err)
		}
	})

	t.Run("as-limit-mb above max rejected", func(t *testing.T) {
		var stderr bytes.Buffer
		_, err := parseTestFlags([]string{
			"--store", "/s",
			"--wav", "/w.wav",
			"--as-limit-mb", "4096",
		}, &stderr)
		if err == nil || !strings.Contains(err.Error(), "exceeds maximum") {
			t.Fatalf("err = %v, want exceeds maximum error", err)
		}
	})

	t.Run("trace flag enables trace", func(t *testing.T) {
		t.Setenv("VENDORWAKE_TRACE", "")
		var stderr bytes.Buffer
		opts, err := parseTestFlags([]string{
			"--store", "/s",
			"--wav", "/w.wav",
			"--trace",
		}, &stderr)
		if err != nil {
			t.Fatalf("parseTestFlags failed: %v", err)
		}
		if !opts.trace {
			t.Fatal("opts.trace = false with --trace, want true")
		}
	})

	t.Run("VENDORWAKE_TRACE env enables trace", func(t *testing.T) {
		t.Setenv("VENDORWAKE_TRACE", "1")
		var stderr bytes.Buffer
		opts, err := parseTestFlags([]string{
			"--store", "/s",
			"--wav", "/w.wav",
		}, &stderr)
		if err != nil {
			t.Fatalf("parseTestFlags failed: %v", err)
		}
		if !opts.trace {
			t.Fatal("opts.trace = false with VENDORWAKE_TRACE=1, want true")
		}
	})

	t.Run("no flag to disable seccomp exists", func(t *testing.T) {
		var stderr bytes.Buffer
		_, err := parseTestFlags([]string{
			"--store", "/s",
			"--wav", "/w.wav",
			"--no-seccomp-test",
		}, &stderr)
		if err == nil {
			t.Fatal("--no-seccomp-test unexpectedly accepted; seccomp must never be disableable")
		}
	})
}
