package diag

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func withCrashDir(t *testing.T, files map[string]string) string {
	t.Helper()
	old := crashDir
	t.Cleanup(func() { crashDir = old })
	crashDir = filepath.Join(t.TempDir(), "crash")
	if err := os.MkdirAll(crashDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(crashDir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return crashDir
}

// The boot script copies pstore to /data/techo5-linux/crash; the bundle looked in StateDir/crash and
// said "(nothing)" on a Show 5 that had panicked (#917).
func TestTheBundleLooksWhereTheBootScriptKeepsCrashes(t *testing.T) {
	if crashDir != "/data/techo5-linux/crash" {
		t.Fatalf("crashDir = %q, want the boot script's /data/techo5-linux/crash", crashDir)
	}
}

func TestCrashListNamesRecordsNewestFirstAndQuotesThePanic(t *testing.T) {
	var panicLog strings.Builder
	for i := 0; i < 80; i++ {
		fmt.Fprintf(&panicLog, "[ %d.000] spi_data_read: line %d\n", 7000+i, i)
	}
	panicLog.WriteString("[ 7080.100] Unable to handle kernel NULL pointer dereference at virtual address 0000000000000010\n")
	panicLog.WriteString("[ 7080.101] pc : mtk_spi_interrupt+0x5c/0x218\n")
	panicLog.WriteString("[ 7080.120] Kernel panic - not syncing: Fatal exception in interrupt\n")
	withCrashDir(t, map[string]string{
		".count":                          "3\n",
		"20261020-120828-console-ramoops": "[ 2.5] WARNING: at fs/sysfs/dir.c\n[ 2.5] PC is at sysfs_warn_dup+0x60/0x80\n",
		"00002-aaaaaaaa-console-ramoops":  "[ 1.0] an ordinary restart\n",
		"00003-bbbbbbbb-dmesg-ramoops-0":  panicLog.String(),
		"00003-bbbbbbbb-console-ramoops":  "[ 1.0] the console of the same boot\n",
	})

	got := crashList()
	if strings.Contains(got, ".count") {
		t.Errorf("the boot script's counter is listed:\n%s", got)
	}
	first := strings.SplitN(got, "\n", 2)[0]
	if !strings.HasPrefix(first, "00003-bbbbbbbb-dmesg-ramoops-0") {
		t.Errorf("newest record is not first; first line %q", first)
	}
	if strings.Index(got, "00002-aaaaaaaa") > strings.Index(got, "20261020-120828") {
		t.Errorf("a numbered record should come before the date-named ones from before numbering:\n%s", got)
	}
	if !strings.Contains(got, "--- the newest crash, from 00003-bbbbbbbb-dmesg-ramoops-0 ---") {
		t.Fatalf("no crash excerpt:\n%s", got)
	}
	for _, want := range []string{"Unable to handle kernel", "mtk_spi_interrupt+0x5c", "Kernel panic", "line 79", "line 30"} {
		if !strings.Contains(got, want) {
			t.Errorf("excerpt lacks %q", want)
		}
	}
	if strings.Contains(got, "line 29\n") {
		t.Errorf("excerpt reaches further back than %d lines", crashExcerptBefore)
	}
	if strings.Contains(got, "sysfs_warn_dup") {
		t.Errorf("a WARNING was quoted as the crash:\n%s", got)
	}
}

func TestCrashListWithoutACrashOnlyNamesTheRecords(t *testing.T) {
	withCrashDir(t, map[string]string{
		"00001-aaaaaaaa-console-ramoops": "[ 1.0] an update restart\n[ 2.5] PC is at sysfs_warn_dup+0x60/0x80\n",
	})
	got := crashList()
	if !strings.HasPrefix(got, "00001-aaaaaaaa-console-ramoops (") || strings.Contains(got, "newest crash") {
		t.Errorf("crashList() =\n%s", got)
	}
}

func TestCrashListEmptyOrMissing(t *testing.T) {
	dir := withCrashDir(t, map[string]string{".count": "1\n"})
	if got := crashList(); got != "" {
		t.Errorf("only the counter: crashList() = %q, want empty", got)
	}
	crashDir = filepath.Join(dir, "absent")
	if got := crashList(); got != "" {
		t.Errorf("no folder: crashList() = %q, want empty", got)
	}
}
