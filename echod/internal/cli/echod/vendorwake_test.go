package echod

import (
	"bytes"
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
