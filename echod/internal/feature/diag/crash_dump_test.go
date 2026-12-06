package diag

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An arm64 4.9 oops as a pstore record has it: the excerpt keeps the crash line, PC and LR, the registers
// and the call trace, and leaves out the raw memory (the stack dump and the memory around the registers).
func TestCrashExcerptLeavesTheMemoryDumpsOut(t *testing.T) {
	oops := strings.Join([]string{
		"[ 7080.100] Unable to handle kernel NULL pointer dereference at virtual address 00000010",
		"[ 7080.100] PC is at mtk_spi_interrupt+0x5c/0x218",
		"[ 7080.100] LR is at handle_irq_event_percpu+0x5c/0x2a8",
		"[ 7080.100] pc : [<ffffff80085d0a3c>] lr : [<ffffff80080fbc6c>] pstate: 600001c5",
		"[ 7080.100] sp : ffffffc0f3e3bd50",
		"[ 7080.100] x29: ffffffc0f3e3bd50 x28: ffffffc0f2c94000 ",
		"[ 7080.100] X29: 0xffffffc0f3e3bd50:",
		"[ 7080.100] bd50  f3e3bda0 ffffffc0 080fbc6c ffffff80 0a1b2c3d 00004e5f 00000000 00000000",
		"[ 7080.100] Stack: (0xffffffc0f3e3bd50 to 0xffffffc0f3e40000)",
		"[ 7080.100] bd40: ffffffc0f3e3bda0 ffffff80080fbc6c ffffffc0f2c94000 0000000000000001",
		"[ 7080.100] Call trace:",
		"[ 7080.100] [<ffffff80085d0a3c>] mtk_spi_interrupt+0x5c/0x218",
		"[ 7080.100] [<ffffff80080fbc6c>] handle_irq_event_percpu+0x5c/0x2a8",
		"[ 7080.100] Code: f9400260 b4000140 f9400a73 f9400673 (b9401260)",
		"[ 7080.120] Kernel panic - not syncing: Fatal exception in interrupt",
	}, "\n") + "\n"
	withCrashDir(t, map[string]string{"00003-bbbbbbbb-dmesg-ramoops-0": oops})
	got := crashList()
	for _, want := range []string{"Unable to handle kernel", "PC is at mtk_spi_interrupt", "LR is at", "x29: ffffffc0f3e3bd50",
		"Call trace:", "mtk_spi_interrupt+0x5c/0x218", "Code: f9400260", "Kernel panic"} {
		if !strings.Contains(got, want) {
			t.Errorf("excerpt lacks %q:\n%s", want, got)
		}
	}
	for _, leak := range []string{"Stack: (", "bd40:", "bd50  f3e3bda0", "0a1b2c3d"} {
		if strings.Contains(got, leak) {
			t.Errorf("excerpt has the memory dump %q:\n%s", leak, got)
		}
	}
}

// Only regular files in the folder are listed or read, and a big one only as far as its end.
func TestCrashListReadsOnlyRegularFilesAndTheirEnd(t *testing.T) {
	dir := withCrashDir(t, nil)
	big := strings.Repeat("[ 1.0] filler line of a big console record\n", crashRead/40+100)
	big += "[ 9.0] Kernel panic - not syncing: at the end\n"
	if err := os.WriteFile(filepath.Join(dir, "00004-cccccccc-console-ramoops"), []byte(big), 0o644); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(outside, []byte("Kernel panic - from a file somewhere else\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "00005-dddddddd-console-ramoops")); err != nil {
		t.Fatal(err)
	}
	got := crashList()
	if strings.Contains(got, "00005-dddddddd") || strings.Contains(got, "somewhere else") {
		t.Errorf("a link was listed or read:\n%s", got)
	}
	if !strings.Contains(got, "at the end") {
		t.Errorf("the end of a big record was not read:\n%s", got)
	}
	if b := readEnd(filepath.Join(dir, "00004-cccccccc-console-ramoops"), crashRead); len(b) > crashRead {
		t.Errorf("read %d bytes, want at most %d", len(b), crashRead)
	}
}
