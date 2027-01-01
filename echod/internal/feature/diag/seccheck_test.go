//go:build !panel

package diag

import (
	"bytes"
	"compress/gzip"
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/seccheck"
)

func makeDiagSecRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	put := func(rel, body string) {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(full)
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	bl := seccheck.DefaultMainlineBaseline()
	var lines []string
	for sym, vals := range bl.RequiredEnabled {
		lines = append(lines, sym+"="+vals[0])
	}
	for _, sym := range bl.RequiredDisabled {
		lines = append(lines, "# "+sym+" is not set")
	}
	var gzBuf bytes.Buffer
	gz := gzip.NewWriter(&gzBuf)
	_, _ = gz.Write([]byte(strings.Join(lines, "\n") + "\n"))
	_ = gz.Close()

	put("proc/config.gz", gzBuf.String())
	put("proc/sys/kernel/osrelease", "6.18.56-techo5-donut\n")
	put("proc/cmdline", "console=ttyS0,921600n1 panic=10\n")
	put("proc/sys/kernel/dmesg_restrict", "1\n")
	put("proc/sys/kernel/kptr_restrict", "2\n")
	put("proc/sys/kernel/unprivileged_bpf_disabled", "2\n")
	put("proc/sys/kernel/sysrq", "0\n")
	put("proc/sys/kernel/ctrl-alt-del", "0\n")
	put("proc/sys/fs/protected_symlinks", "1\n")
	put("proc/sys/fs/protected_hardlinks", "1\n")
	put("proc/mounts", strings.Join([]string{
		"/dev/mmcblk0p12 / ext4 ro,noatime 0 0",
		"tmpfs /run tmpfs rw,mode=755 0 0",
		"tmpfs /tmp tmpfs rw 0 0",
		"tmpfs /var/log tmpfs rw,mode=755 0 0",
		"tmpfs /var/tmp tmpfs rw 0 0",
		"tmpfs /dev/shm tmpfs rw 0 0",
		"/dev/mmcblk0p16 /data ext4 rw,noatime,commit=60 0 0",
	}, "\n")+"\n")
	put("proc/swaps", "Filename Type Size Used Priority\n/dev/zram0 partition 131072 0 100\n")
	put("sys/block/zram0/backing_dev", "none\n")
	put("sys/block/mmcblk0/device/type", "MMC\n")
	put("sys/block/mmcblk0/stat", "1 0 2 0 1 0 4 0 0 0 0 0 0 0 0 0 0\n")
	put("proc/net/tcp", "  sl local rem st\n   0: 00000000:17A5 00000000:0000 0A\n")
	put("proc/net/udp", "  sl local rem st\n   0: 00000000:14E9 00000000:0000 07\n")
	return root
}

func TestSecurityCheckHASensorAndDiagnosticsBundleSection(t *testing.T) {
	root := makeDiagSecRoot(t)
	mkEnv := func() seccheck.Env {
		return seccheck.Env{
			Root:            root,
			Board:           "donut",
			RequireMainline: true,
		}
	}

	sc := newSecCheckWithEnv(mkEnv, false)
	if len(sc.entities()) != 1 || sc.sensor.ObjectID != "security_check" {
		t.Fatalf("entities = %v, want [security_check]", sc.entities())
	}

	t0 := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	sc.sample(t0)
	if got := sc.sensor.Get(); got != "pass" {
		t.Fatalf("sensor state = %q, want %q", got, "pass")
	}

	// Break dmesg_restrict: within the 10-minute throttle window it holds the prior sample, and
	// once the interval passes it publishes the failing item id.
	if err := os.WriteFile(filepath.Join(root, "proc/sys/kernel/dmesg_restrict"), []byte("0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sc.sample(t0.Add(time.Minute))
	if got := sc.sensor.Get(); got != "pass" {
		t.Fatalf("sensor updated before secCheckEvery: got %q", got)
	}
	sc.sample(t0.Add(secCheckEvery + time.Second))
	if got := sc.sensor.Get(); got != "fail: sysctl_kernel" {
		t.Fatalf("sensor state = %q, want %q", got, "fail: sysctl_kernel")
	}

	// Disabled (Android / Panel) builds offer no entity.
	disabled := newSecCheckWithEnv(mkEnv, true)
	if len(disabled.entities()) != 0 {
		t.Fatalf("disabled entities = %v, want empty", disabled.entities())
	}

	// Bundle() includes the "=== security check ===" section.
	prevBundleEnv := secBundleEnv
	secBundleEnv = mkEnv
	t.Cleanup(func() { secBundleEnv = prevBundleEnv })

	bundle := Bundle()
	if !strings.Contains(bundle, "=== security check ===") ||
		!strings.Contains(bundle, "FAIL sysctl_kernel") {
		t.Fatalf("Bundle() missing security check section:\n%s", bundle)
	}
}

func TestDiagSecCheckProbesDevMemOnlyOnceAcrossSamplesAndBundle(t *testing.T) {
	root := makeDiagSecRoot(t)
	if err := os.MkdirAll(filepath.Join(root, "dev"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "dev/mem"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "proc/iomem"), []byte("40000000-7fffffff : System RAM\n"), 0o444); err != nil {
		t.Fatal(err)
	}

	var devMemProbes atomic.Int32
	mkEnv := func() seccheck.Env {
		return seccheck.Env{
			Root:            root,
			Board:           "donut",
			RequireMainline: true,
			ProbeDevMem: func(string, int64) error {
				devMemProbes.Add(1)
				return os.ErrPermission
			},
		}
	}

	sc := newSecCheckWithEnv(mkEnv, false)
	prevBundleEnv := secBundleEnv
	secBundleEnv = mkEnv
	t.Cleanup(func() { secBundleEnv = prevBundleEnv })

	t0 := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	sc.sample(t0)
	sc.sample(t0.Add(secCheckEvery + time.Second))
	sc.sample(t0.Add(2*secCheckEvery + 2*time.Second))
	_ = Bundle()
	_ = Bundle()

	if got := devMemProbes.Load(); got != 1 {
		t.Fatalf("ProbeDevMem ran %d times across 3 samples + 2 bundles, want 1 (cached once per boot)", got)
	}

	// sampleAsync returns without blocking even when wpa_cli is slow, and updates sensor in background.
	blockCh := make(chan struct{})
	scAsync := newSecCheckWithEnv(func() seccheck.Env {
		env := mkEnv()
		env.QueryWPACLI = func(ctx context.Context) (string, error) {
			<-blockCh
			return "wpa_state=COMPLETED\nkey_mgmt=SAE\npairwise_cipher=CCMP\n", nil
		}
		return env
	}, false)
	start := time.Now()
	scAsync.sampleAsync(t0)
	if elapsed := time.Since(start); elapsed > 100*time.Millisecond {
		t.Fatalf("sampleAsync blocked for %v", elapsed)
	}
	close(blockCh)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && scAsync.sensor.Get() != "pass" {
		time.Sleep(5 * time.Millisecond)
	}
	if got := scAsync.sensor.Get(); got != "pass" {
		t.Fatalf("async sensor state = %q, want %q", got, "pass")
	}
}
