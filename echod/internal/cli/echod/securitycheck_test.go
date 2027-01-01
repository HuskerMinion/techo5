package echod

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/lib/seccheck"
)

func populateCLIHealthyRoot(t *testing.T) (string, string) {
	t.Helper()
	root := t.TempDir()
	put := func(rel, body string, mode os.FileMode) {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(full, mode); err != nil {
			t.Fatal(err)
		}
	}

	bl := seccheck.DefaultMainlineBaseline()
	var cfgLines []string
	for sym, vals := range bl.RequiredEnabled {
		cfgLines = append(cfgLines, sym+"="+vals[0])
	}
	for _, sym := range bl.RequiredDisabled {
		cfgLines = append(cfgLines, "# "+sym+" is not set")
	}
	cfgBytes := []byte(strings.Join(cfgLines, "\n") + "\n")
	sum := sha256.Sum256(cfgBytes)
	cfgSHA := hex.EncodeToString(sum[:])

	var gzBuf bytes.Buffer
	gz := gzip.NewWriter(&gzBuf)
	_, _ = gz.Write(cfgBytes)
	_ = gz.Close()
	put("proc/config.gz", gzBuf.String(), 0o444)
	put("proc/sys/kernel/osrelease", "6.18.56-techo5-donut\n", 0o444)
	put("proc/cmdline", "console=ttyS0,921600n1 panic=10\n", 0o444)
	put("proc/sys/kernel/dmesg_restrict", "1\n", 0o644)
	put("proc/sys/kernel/kptr_restrict", "2\n", 0o644)
	put("proc/sys/kernel/unprivileged_bpf_disabled", "2\n", 0o644)
	put("proc/sys/kernel/sysrq", "0\n", 0o644)
	put("proc/sys/kernel/ctrl-alt-del", "0\n", 0o644)
	put("proc/sys/fs/protected_symlinks", "1\n", 0o644)
	put("proc/sys/fs/protected_hardlinks", "1\n", 0o644)
	put("proc/mounts", strings.Join([]string{
		"/dev/mmcblk0p12 / ext4 ro,noatime 0 0",
		"tmpfs /run tmpfs rw,mode=755 0 0",
		"tmpfs /tmp tmpfs rw 0 0",
		"tmpfs /var/log tmpfs rw,mode=755 0 0",
		"tmpfs /var/tmp tmpfs rw 0 0",
		"tmpfs /dev/shm tmpfs rw 0 0",
		"/dev/mmcblk0p16 /data ext4 rw,noatime,commit=60 0 0",
	}, "\n")+"\n", 0o444)
	put("proc/swaps", "Filename Type Size Used Priority\n/dev/zram0 partition 131072 0 100\n", 0o444)
	put("sys/block/zram0/backing_dev", "none\n", 0o444)
	put("sys/block/mmcblk0/device/type", "MMC\n", 0o444)
	put("sys/block/mmcblk0/stat", "10 0 80 1 5 0 40 1 0 1 2 0 0 0 0 0 0\n", 0o444)
	put("proc/net/tcp", "  sl local_address rem_address st\n   0: 00000000:17A5 00000000:0000 0A\n", 0o444)
	put("proc/net/udp", "  sl local_address rem_address st\n   0: 00000000:14E9 00000000:0000 07\n", 0o444)
	put("usr/share/techo5/security/baseline-donut.json", `{
  "board": "donut",
  "soc": "mt8516",
  "kernel_series": "6.18",
  "required_enabled": {"CONFIG_IKCONFIG": "y", "CONFIG_IKCONFIG_PROC": "y"},
  "required_disabled": ["CONFIG_DEBUG_FS"]
}`, 0o644)
	return root, cfgSHA
}

func TestToolsSecurityCheckCLIPassAndFailAndJSON(t *testing.T) {
	root, cfgSHA := populateCLIHealthyRoot(t)

	var out bytes.Buffer
	cmd := newRoot()
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{
		"tools", "security-check",
		"--root", root,
		"--board", "donut",
		"--require-mainline",
		"--settle-gate",
		"--expected-config-sha256", cfgSHA,
		"--json",
	})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("expected PASS, got err=%v\nout:\n%s", err, out.String())
	}

	var rep seccheck.Report
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("decoding JSON output: %v\nraw:\n%s", err, out.String())
	}
	if !rep.Passed() || rep.ConfigSHA256 != cfgSHA {
		t.Fatalf("unexpected report: %+v", rep)
	}

	// Introduce an unexpected open adb port (5555/tcp) and verify settle-gate fails non-zero.
	_ = os.Remove(filepath.Join(root, "proc/net/tcp"))
	if err := os.WriteFile(filepath.Join(root, "proc/net/tcp"),
		[]byte("  sl local rem st\n   0: 00000000:15B3 00000000:0000 0A\n"), 0o444); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	cmdFail := newRoot()
	cmdFail.SetOut(&out)
	cmdFail.SetErr(&out)
	cmdFail.SetArgs([]string{"tools", "security-check", "--root", root, "--board", "donut", "--settle-gate"})
	err := cmdFail.Execute()
	if err == nil || !strings.Contains(err.Error(), "open_ports") {
		t.Fatalf("expected open_ports failure error, got %v\nout:\n%s", err, out.String())
	}
}

func TestCLISavedFlagsDotEcholocalAirPlayClassicAndSettleGateRequiresBaseline(t *testing.T) {
	root, _ := populateCLIHealthyRoot(t)

	// 1. Removing shipped baseline JSON makes --settle-gate fail instead of passing vacuously.
	if err := os.Remove(filepath.Join(root, "usr/share/techo5/security/baseline-donut.json")); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	cmd := newRoot()
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"tools", "security-check", "--root", root, "--board", "donut", "--settle-gate"})
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "kernel_config") {
		t.Fatalf("expected --settle-gate without baseline file to fail kernel_config, got err=%v\nout:\n%s", err, out.String())
	}

	// 2. Dot state at data/misc/echolocal/state.json with ssh=true and airplay_classic=true:
	// 22/tcp must pass, while AirPlay2Active must remain false even if run/techo5-airplay2-jump exists.
	stateDir := filepath.Join(root, "data/misc/echolocal")
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, "state.json"),
		[]byte(`{"security":{"ssh":true},"streaming":{"airplay":true,"airplay_classic":true}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "run"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "run/techo5-airplay2-jump"), []byte("TECHO5-IN 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sshOn, ap2On := savedSecurityFlags(root)
	if !sshOn {
		t.Fatalf("savedSecurityFlags missed ssh=true in data/misc/echolocal/state.json")
	}
	if ap2On {
		t.Fatalf("savedSecurityFlags returned AirPlay2Active=true despite airplay_classic=true")
	}
}

// --has-baseline: success for this board's baseline, the "no baseline" exit (3) only when none ships
// for it, which is the one answer that turns boot.sh's gate off.
func TestHasBaselineExitStatus(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "usr/share/techo5/security")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "baseline-cronos.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	exits := 0
	old := exitNoBaseline
	exitNoBaseline = func() { exits++ }
	t.Cleanup(func() { exitNoBaseline = old })

	for _, tc := range []struct {
		board string
		exits int
	}{{"cronos", 0}, {"crown", 1}} {
		exits = 0
		cmd := newRoot()
		cmd.SetOut(new(bytes.Buffer))
		cmd.SetErr(new(bytes.Buffer))
		cmd.SetArgs([]string{"tools", "security-check", "--has-baseline", "--root", root, "--board", tc.board})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("%s: %v", tc.board, err)
		}
		if exits != tc.exits {
			t.Errorf("%s: no-baseline exits %d, want %d", tc.board, exits, tc.exits)
		}
	}
	if noBaselineExit != 3 {
		t.Errorf("noBaselineExit = %d; boot.sh turns its gate off only on 3", noBaselineExit)
	}
}
