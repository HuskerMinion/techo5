package echod

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestVendorWakeAdoptCmdNoPryon(t *testing.T) {
	sys := t.TempDir()
	store := t.TempDir()

	var out bytes.Buffer
	cmd := newVendorWakeAdoptCmd()
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	cmd.SetArgs([]string{"--system", sys, "--store", store})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("vendor-wake-adopt failed when Pryon is absent: %v", err)
	}
	if got := strings.TrimSpace(out.String()); got != "no Pryon in this firmware" {
		t.Errorf("stdout = %q, want %q", got, "no Pryon in this firmware")
	}
}

func TestVendorWakeExecCmdRemoved(t *testing.T) {
	tools := newToolsCmd()
	for _, sub := range tools.Commands() {
		if sub.Name() == "vendor-wake-exec" {
			t.Fatalf("tools still registers hidden vendor-wake-exec subcommand; it must live only in cmd/vendorwake-exec")
		}
	}
}

func TestVendorWakeTestCmdRequiresRoot(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root")
	}

	cmd := newVendorWakeTestCmd()
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	cmd.SetArgs([]string{"--store", t.TempDir(), "--wav", "/nonexistent.wav"})

	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "root") {
		t.Fatalf("vendor-wake-test as non-root err = %v, want root required error", err)
	}
}
