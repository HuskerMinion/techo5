package seccheck

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

func writeFile(t *testing.T, root, rel, content string, mode os.FileMode) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(full)
	if err := os.WriteFile(full, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	// Enforce exact mode ignoring process umask.
	if err := os.Chmod(full, mode); err != nil {
		t.Fatal(err)
	}
}

func writeGzipFile(t *testing.T, root, rel string, payload []byte) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := gz.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(full)
	if err := os.WriteFile(full, buf.Bytes(), 0o444); err != nil {
		t.Fatal(err)
	}
}

func healthyKernelConfigText() string {
	b := DefaultMainlineBaseline()
	var lines []string
	for sym, vals := range b.RequiredEnabled {
		lines = append(lines, sym+"="+vals[0])
	}
	for _, sym := range b.RequiredDisabled {
		lines = append(lines, "# "+sym+" is not set")
	}
	lines = append(lines, `CONFIG_LOCALVERSION="-techo5-donut"`)
	return strings.Join(lines, "\n") + "\n"
}

// buildHealthyFixture populates a synthetic Linux 6.18 Echo root filesystem under t.TempDir()
// where every security and eMMC check passes.
func buildHealthyFixture(t *testing.T) (string, Env, string) {
	t.Helper()
	root := t.TempDir()

	cfgBytes := []byte(healthyKernelConfigText())
	sum := sha256.Sum256(cfgBytes)
	cfgSHA := hex.EncodeToString(sum[:])

	writeFile(t, root, "proc/sys/kernel/osrelease", "6.18.56-techo5-donut\n", 0o444)
	writeGzipFile(t, root, "proc/config.gz", cfgBytes)

	baselineJSON := `{
  "board": "donut",
  "soc": "mt8516",
  "kernel_series": "6.18",
  "required_enabled": {
    "CONFIG_IKCONFIG": "y",
    "CONFIG_IKCONFIG_PROC": "y",
    "CONFIG_STACKPROTECTOR_STRONG": "y",
    "CONFIG_FORTIFY_SOURCE": "y",
    "CONFIG_HARDENED_USERCOPY": "y",
    "CONFIG_STRICT_KERNEL_RWX": "y",
    "CONFIG_STRICT_MODULE_RWX": "y",
    "CONFIG_INIT_ON_ALLOC_DEFAULT_ON": "y",
    "CONFIG_STRICT_DEVMEM": "y",
    "CONFIG_SECURITY_DMESG_RESTRICT": "y",
    "CONFIG_BPF_UNPRIV_DEFAULT_OFF": "y",
    "CONFIG_EXT4_FS": "y",
    "CONFIG_TMPFS": "y",
    "CONFIG_ZRAM": "y",
    "CONFIG_MMC_BLOCK": "y"
  },
  "required_values": {
    "CONFIG_LOCALVERSION": "\"-techo5-donut\""
  },
  "required_disabled": [
    "CONFIG_DEBUG_FS",
    "CONFIG_USERFAULTFD",
    "CONFIG_LEGACY_TIOCSTI",
    "CONFIG_KGDB",
    "CONFIG_KEXEC",
    "CONFIG_ZRAM_WRITEBACK",
    "CONFIG_PSTORE_BLK"
  ],
  "documented_exceptions": {
    "CONFIG_CFI": {
      "actual": "n",
      "upstream_hardening": "y",
      "reason": "GCC cross build without Clang kCFI."
    }
  }
}`
	writeFile(t, root, "usr/share/techo5/security/baseline-donut.json", baselineJSON, 0o644)
	writeFile(t, root, "usr/share/techo5/security/kernel-config-donut.sha256", cfgSHA+"  kernel.config\n", 0o644)

	writeFile(t, root, "proc/cmdline", "bootopt=64S3,32N2,64N2 console=ttyS0,921600n1 panic=10 ab.slot=a\n", 0o444)

	// Kernel & filesystem sysctls
	writeFile(t, root, "proc/sys/kernel/dmesg_restrict", "1\n", 0o644)
	writeFile(t, root, "proc/sys/kernel/kptr_restrict", "2\n", 0o644)
	writeFile(t, root, "proc/sys/kernel/unprivileged_bpf_disabled", "2\n", 0o644)
	writeFile(t, root, "proc/sys/kernel/sysrq", "0\n", 0o644)
	writeFile(t, root, "proc/sys/kernel/ctrl-alt-del", "0\n", 0o644)
	writeFile(t, root, "proc/sys/kernel/yama/ptrace_scope", "1\n", 0o644)
	writeFile(t, root, "proc/sys/fs/protected_symlinks", "1\n", 0o644)
	writeFile(t, root, "proc/sys/fs/protected_hardlinks", "1\n", 0o644)
	writeFile(t, root, "proc/sys/fs/protected_fifos", "2\n", 0o644)
	writeFile(t, root, "proc/sys/fs/protected_regular", "2\n", 0o644)

	// /dev/mem + /proc/iomem
	writeFile(t, root, "dev/mem", "dummy", 0o600)
	writeFile(t, root, "proc/iomem", "11002000-11002fff : serial\n40000000-7fffffff : System RAM\n", 0o444)

	// Mounts: includes initial rw rootfs entry below active ro slot root, as real Linux switch_root has.
	mounts := strings.Join([]string{
		"rootfs / rootfs rw 0 0",
		"/dev/mmcblk0p12 / ext4 ro,noatime 0 0",
		"/dev/mmcblk0p12 /store ext4 ro,noatime 0 0",
		"proc /proc proc rw,nosuid,nodev,noexec,relatime,hidepid=2 0 0",
		"sysfs /sys sysfs rw,nosuid,nodev,noexec,relatime 0 0",
		"tmpfs /run tmpfs rw,relatime,mode=755 0 0",
		"tmpfs /tmp tmpfs rw,relatime,size=32768k 0 0",
		"tmpfs /var/log tmpfs rw,relatime,mode=755 0 0",
		"tmpfs /var/tmp tmpfs rw,relatime,size=16384k 0 0",
		"tmpfs /dev/shm tmpfs rw,relatime,size=1024k 0 0",
		"/dev/mmcblk0p16 /data ext4 rw,noatime,commit=60 0 0",
		"tmpfs /var/lib/bluetooth/AA:BB:CC:DD:EE:FF/cache tmpfs rw,relatime,size=4096k,mode=700 0 0",
	}, "\n") + "\n"
	writeFile(t, root, "proc/mounts", mounts, 0o444)
	if err := os.MkdirAll(filepath.Join(root, "run"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "var/log"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "var/lib/bluetooth/AA:BB:CC:DD:EE:FF/cache"), 0o700); err != nil {
		t.Fatal(err)
	}

	// Swap & eMMC stats (17 fields as on Linux 6.18)
	swaps := "Filename\t\t\t\tType\t\tSize\t\tUsed\t\tPriority\n/dev/zram0                              partition\t262140\t\t0\t\t100\n"
	writeFile(t, root, "proc/swaps", swaps, 0o444)
	writeFile(t, root, "sys/block/zram0/backing_dev", "none\n", 0o444)
	writeFile(t, root, "sys/block/mmcblk0/device/type", "MMC\n", 0o444)
	writeFile(t, root, "sys/block/mmcblk0/stat",
		"  1200 10 48000 320  450 25 9600 180  0 210 500  4 0 8192 12  30 15\n", 0o444)
	// Boot partition pseudo-device should be ignored by Flash locator.
	writeFile(t, root, "sys/block/mmcblk0boot0/device/type", "MMC\n", 0o444)

	// Sysfs / procfs module & driver nodes (safe permissions + a symlink which reports 0777 on Lstat)
	writeFile(t, root, "sys/module/mt76x8_wlan/parameters/sta", "1\n", 0o400)
	writeFile(t, root, "proc/driver/rtc", "rtc_time : 12:00:00\n", 0o444)
	if err := os.Symlink("../devices/virtual", filepath.Join(root, "sys/module/mt76x8_wlan/holders_link")); err != nil {
		t.Fatal(err)
	}

	// Sockets: 6053/tcp (0x17A5), 8181/tcp (0x1FF5), loopback-only 9999/tcp (0x270F on 127.0.0.1 = 0100007F),
	// 5353/udp (0x14E9), and ephemeral client UDP 45000 (0xAFC8).
	writeFile(t, root, "proc/sys/net/ipv4/ip_local_port_range", "32768\t60999\n", 0o444)
	tcp := strings.Join([]string{
		"  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode",
		"   0: 00000000:17A5 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 1001",
		"   1: 00000000:1FF5 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 1002",
		"   2: 0100007F:270F 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 1003",
	}, "\n") + "\n"
	tcp6 := strings.Join([]string{
		"  sl  local_address                         remote_address                        st tx_queue rx_queue",
		"   0: 00000000000000000000000001000000:270F 00000000000000000000000000000000:0000 0A 00000000:00000000",
	}, "\n") + "\n"
	udp := strings.Join([]string{
		"  sl  local_address rem_address   st tx_queue rx_queue",
		"   0: 00000000:14E9 00000000:0000 07 00000000:00000000",
		"   1: 00000000:AFC8 00000000:0000 07 00000000:00000000",
	}, "\n") + "\n"
	writeFile(t, root, "proc/net/tcp", tcp, 0o444)
	writeFile(t, root, "proc/net/tcp6", tcp6, 0o444)
	writeFile(t, root, "proc/net/udp", udp, 0o444)
	writeFile(t, root, "proc/net/udp6", "  sl  local_address rem_address st\n", 0o444)

	env := Env{
		Root:  root,
		Board: "donut",
		ProbeDevMem: func(_ string, physAddr int64) error {
			if physAddr < 0x40000000 {
				t.Fatalf("unexpected non-RAM physical probe address 0x%x", physAddr)
			}
			return errors.New("operation not permitted")
		},
		QueryWPACLI: func(context.Context) (string, error) {
			return "bssid=aa:bb:cc:dd:ee:ff\nssid=PrivateHomeSSID\nip_address=198.51.100.42\nwpa_state=COMPLETED\nkey_mgmt=SAE\npairwise_cipher=CCMP\npmf=1\n", nil
		},
	}
	return root, env, cfgSHA
}

func itemByID(t *testing.T, rep Report, id string) Item {
	t.Helper()
	for _, it := range rep.Items {
		if it.ID == id {
			return it
		}
	}
	t.Fatalf("item %q not found in report: %+v", id, rep.Items)
	return Item{}
}

func TestHealthyMainlineFixturePassesEveryCheckAndRedactsWifiIdentifiers(t *testing.T) {
	_, env, cfgSHA := buildHealthyFixture(t)
	env.RequireMainline = true
	env.RequireWPA3 = true
	env.SettleGate = true

	rep := Run(context.Background(), env)
	if !rep.Passed() || rep.Overall != Pass {
		t.Fatalf("expected PASS, got:\n%s", rep.FormatText())
	}
	if rep.ConfigSHA256 != cfgSHA {
		t.Fatalf("ConfigSHA256 = %s, want %s", rep.ConfigSHA256, cfgSHA)
	}
	if got := rep.SensorState(); got != "pass" {
		t.Fatalf("SensorState() = %q, want %q", got, "pass")
	}

	rendered := rep.FormatText()
	for _, secret := range []string{"PrivateHomeSSID", "aa:bb:cc:dd:ee:ff", "198.51.100.42"} {
		if strings.Contains(rendered, secret) {
			t.Errorf("report leaked %q:\n%s", secret, rendered)
		}
	}
}

func TestKernelConfigHashAndBaselineRegressionsFail(t *testing.T) {
	root, env, _ := buildHealthyFixture(t)
	writeFile(t, root, "usr/share/techo5/security/kernel-config-donut.sha256",
		strings.Repeat("0", 64)+"  kernel.config\n", 0o644)

	rep := Run(context.Background(), env)
	if itemByID(t, rep, "kernel_config_hash").Status != Fail {
		t.Fatalf("expected kernel_config_hash FAIL, got:\n%s", rep.FormatText())
	}

	// Restore matching hash, then introduce a CONFIG_DEBUG_FS=y regression in /proc/config.gz.
	tampered := []byte(strings.ReplaceAll(healthyKernelConfigText(), "# CONFIG_DEBUG_FS is not set", "CONFIG_DEBUG_FS=y"))
	sum := sha256.Sum256(tampered)
	writeGzipFile(t, root, "proc/config.gz", tampered)
	writeFile(t, root, "usr/share/techo5/security/kernel-config-donut.sha256", hex.EncodeToString(sum[:])+"\n", 0o644)

	rep2 := Run(context.Background(), env)
	it := itemByID(t, rep2, "kernel_config")
	if it.Status != Fail || !strings.Contains(it.Detail, "CONFIG_DEBUG_FS") {
		t.Fatalf("expected CONFIG_DEBUG_FS baseline failure, got %+v", it)
	}

	// Alternate expected_results + waivers baseline schema also parses and enforces cleanly.
	altBaseline := `{
  "board": "rook",
  "soc": "mt8163",
  "kernel_series": "6.18",
  "expected_results": {
    "CONFIG_IKCONFIG": "PASS",
    "CONFIG_DEBUG_FS": "PASS",
    "CONFIG_CFI": "WAIVED"
  },
  "waivers": {
    "CONFIG_CFI": "GCC cross build."
  }
}`
	altPath := filepath.Join(root, "rook-baseline.json")
	if err := os.WriteFile(altPath, []byte(altBaseline), 0o644); err != nil {
		t.Fatal(err)
	}
	env.BaselinePath = altPath
	rep3 := Run(context.Background(), env)
	if itemByID(t, rep3, "kernel_config").Status != Fail {
		t.Fatalf("expected expected_results baseline to catch CONFIG_DEBUG_FS=y")
	}
}

func TestCmdlineBenchFlagsAndSysctlRegressionsFail(t *testing.T) {
	root, env, _ := buildHealthyFixture(t)
	writeFile(t, root, "proc/cmdline", "console=ttyS0 nokaslr init_on_alloc=0\n", 0o444)
	writeFile(t, root, "proc/sys/kernel/dmesg_restrict", "0\n", 0o644)
	writeFile(t, root, "proc/sys/kernel/kptr_restrict", "0\n", 0o644)
	writeFile(t, root, "proc/sys/kernel/unprivileged_bpf_disabled", "0\n", 0o644)
	writeFile(t, root, "proc/sys/fs/protected_symlinks", "0\n", 0o644)

	rep := Run(context.Background(), env)
	if itemByID(t, rep, "kernel_cmdline").Status != Fail {
		t.Errorf("expected kernel_cmdline FAIL")
	}
	if itemByID(t, rep, "sysctl_kernel").Status != Fail {
		t.Errorf("expected sysctl_kernel FAIL")
	}
	if itemByID(t, rep, "sysctl_fs").Status != Fail {
		t.Errorf("expected sysctl_fs FAIL")
	}

	// Bench marker file on disk also fails kernel_cmdline even when cmdline is clean.
	writeFile(t, root, "proc/cmdline", "console=ttyS0 panic=10\n", 0o444)
	writeFile(t, root, "etc/techo5-bench", "1\n", 0o644)
	rep2 := Run(context.Background(), env)
	if it := itemByID(t, rep2, "kernel_cmdline"); it.Status != Fail || !strings.Contains(it.Detail, "techo5-bench") {
		t.Errorf("expected bench marker FAIL, got %+v", it)
	}
}

func TestDevMemPermittedOrWorldAccessibleFails(t *testing.T) {
	root, env, _ := buildHealthyFixture(t)
	env.ProbeDevMem = func(string, int64) error { return nil } // System RAM read succeeded!

	rep := Run(context.Background(), env)
	if it := itemByID(t, rep, "devmem"); it.Status != Fail || !strings.Contains(it.Detail, "STRICT_DEVMEM") {
		t.Fatalf("expected devmem FAIL when System RAM read succeeds, got %+v", it)
	}

	writeFile(t, root, "dev/mem", "dummy", 0o604)
	rep2 := Run(context.Background(), env)
	if it := itemByID(t, rep2, "devmem"); it.Status != Fail || !strings.Contains(it.Detail, "world permissions") {
		t.Fatalf("expected devmem world-permission FAIL, got %+v", it)
	}
}

func TestMountsSwapPstoreAndEmmcStatProtections(t *testing.T) {
	root, env, _ := buildHealthyFixture(t)

	// 1. Writable root, debugfs mounted, /data with discard and missing commit=60, BT cache not tmpfs.
	badMounts := strings.Join([]string{
		"/dev/mmcblk0p12 / ext4 rw,noatime 0 0",
		"debugfs /sys/kernel/debug debugfs rw 0 0",
		"tmpfs /run tmpfs rw,mode=755 0 0",
		"tmpfs /tmp tmpfs rw 0 0",
		"tmpfs /var/log tmpfs rw,mode=755 0 0",
		"tmpfs /var/tmp tmpfs rw 0 0",
		"tmpfs /dev/shm tmpfs rw 0 0",
		"/dev/mmcblk0p16 /data ext4 rw,relatime,discard 0 0",
	}, "\n") + "\n"
	writeFile(t, root, "proc/mounts", badMounts, 0o444)

	// 2. Flash swap + zram backing_dev + pstore_blk + 11-field legacy mmcblk0/stat on a 6.18 kernel.
	writeFile(t, root, "proc/swaps",
		"Filename Type Size Used Priority\n/dev/mmcblk0p9 partition 131072 0 -2\n/dev/zram0 partition 131072 0 100\n", 0o444)
	writeFile(t, root, "sys/block/zram0/backing_dev", "/dev/mmcblk0p10\n", 0o444)
	writeFile(t, root, "sys/module/pstore_blk/parameters/blkdev", "/dev/mmcblk0p8\n", 0o444)
	writeFile(t, root, "sys/block/mmcblk0/stat", "1 2 3 4 5 6 7 8 9 10 11\n", 0o444)

	rep := Run(context.Background(), env)
	for _, id := range []string{"mounts_root_and_tmpfs", "mounts_userdata_emmc", "swap_and_pstore", "emmc_stat"} {
		if it := itemByID(t, rep, id); it.Status != Fail {
			t.Errorf("expected %s FAIL, got %+v", id, it)
		}
	}
}

func TestWorldWritableNodesOpenPortsAndWifiSecurity(t *testing.T) {
	root, env, _ := buildHealthyFixture(t)

	// World-writable sysfs node + /proc/net/wlan debug knob
	writeFile(t, root, "sys/module/mt76x8_wlan/parameters/debug_mask", "0\n", 0o666)
	writeFile(t, root, "proc/net/wlan", "dbg\n", 0o600)

	// Port 22 listening while SSH switch is OFF, plus port 5555 (adb) and port 69/udp (TFTP)
	tcp := strings.Join([]string{
		"  sl  local_address rem_address   st",
		"   0: 00000000:0016 00000000:0000 0A", // 22/tcp
		"   1: 00000000:15B3 00000000:0000 0A", // 5555/tcp
	}, "\n") + "\n"
	udp := strings.Join([]string{
		"  sl  local_address rem_address   st",
		"   0: 00000000:0045 00000000:0000 07", // 69/udp
	}, "\n") + "\n"
	writeFile(t, root, "proc/net/tcp", tcp, 0o444)
	writeFile(t, root, "proc/net/udp", udp, 0o444)

	// WPA2-PSK while RequireWPA3 is set
	env.SSHEnabled = false
	env.RequireWPA3 = true
	env.QueryWPACLI = func(context.Context) (string, error) {
		return "wpa_state=COMPLETED\nkey_mgmt=WPA-PSK\npairwise_cipher=CCMP\n", nil
	}

	rep := Run(context.Background(), env)
	if it := itemByID(t, rep, "world_writable_nodes"); it.Status != Fail || !strings.Contains(it.Detail, "debug_mask") {
		t.Errorf("expected world_writable_nodes FAIL, got %+v", it)
	}
	if it := itemByID(t, rep, "open_ports"); it.Status != Fail ||
		!strings.Contains(it.Detail, "22/tcp") ||
		!strings.Contains(it.Detail, "5555/tcp") ||
		!strings.Contains(it.Detail, "69/udp") {
		t.Errorf("expected open_ports FAIL on 22/tcp, 5555/tcp, 69/udp, got %+v", it)
	}
	if it := itemByID(t, rep, "wifi_security"); it.Status != Fail || !strings.Contains(it.Detail, "WPA-PSK") {
		t.Errorf("expected wifi_security FAIL when RequireWPA3 meets WPA-PSK, got %+v", it)
	}

	// Turning SSH switch on permits 22/tcp (once 5555/tcp and 69/udp are removed), and TKIP fails even without RequireWPA3.
	writeFile(t, root, "proc/net/tcp", "  sl local rem st\n   0: 00000000:0016 00000000:0000 0A\n", 0o444)
	writeFile(t, root, "proc/net/udp", "  sl local rem st\n", 0o444)
	env.SSHEnabled = true
	env.RequireWPA3 = false
	env.QueryWPACLI = func(context.Context) (string, error) {
		return "wpa_state=COMPLETED\nkey_mgmt=WPA-PSK\npairwise_cipher=TKIP\n", nil
	}
	rep2 := Run(context.Background(), env)
	if it := itemByID(t, rep2, "open_ports"); it.Status != Pass {
		t.Errorf("expected open_ports PASS with 22/tcp when SSHEnabled=true, got %+v", it)
	}
	if it := itemByID(t, rep2, "wifi_security"); it.Status != Fail || !strings.Contains(it.Detail, "TKIP") {
		t.Errorf("expected wifi_security FAIL on TKIP, got %+v", it)
	}
	if !strings.HasPrefix(rep2.SensorState(), "fail: ") {
		t.Errorf("SensorState() = %q, want fail prefix", rep2.SensorState())
	}
}

func TestSettleGateRequiresShippedBaselineAndMainline(t *testing.T) {
	root, env, _ := buildHealthyFixture(t)
	if err := os.Remove(filepath.Join(root, "usr/share/techo5/security/baseline-donut.json")); err != nil {
		t.Fatal(err)
	}
	env.SettleGate = true
	env.RequireMainline = false

	rep := Run(context.Background(), env)
	if it := itemByID(t, rep, "kernel_config"); it.Status != Fail {
		t.Fatalf("expected --settle-gate without shipped baseline JSON to FAIL kernel_config, got %+v", it)
	}
}

func TestAirPlay2NeverAllowsAdbOrLowPortsAndAllowsTailscaleAddonsBenchSSH(t *testing.T) {
	root, env, _ := buildHealthyFixture(t)
	env.AirPlay2Active = true

	// 1. AirPlay 2 active must STILL reject 5555/tcp (adb) and 2222/tcp (low port < ephemeralFloor).
	writeFile(t, root, "proc/net/tcp", strings.Join([]string{
		"  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode",
		"   0: 00000000:15B3 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 1001", // 5555/tcp
		"   1: 00000000:08AE 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 1002", // 2222/tcp
	}, "\n")+"\n", 0o444)
	rep := Run(context.Background(), env)
	it := itemByID(t, rep, "open_ports")
	if it.Status != Fail || !strings.Contains(it.Detail, "5555/tcp") || !strings.Contains(it.Detail, "2222/tcp") {
		t.Fatalf("AirPlay2Active allowed 5555/tcp or 2222/tcp: %+v", it)
	}

	// 2. Legitimate listeners: AirPlay 2 ephemeral port 49152/tcp (0xC000) owned by streaming UID 109,
	// PeerAPI 41234/tcp (0xA112) bound to RFC 6598 CGNAT address (01004064) with tailscale0 up,
	// installed add-on port 32400/tcp (0x7E90), and bench dropbear 22/tcp with /run/dropbear-bench.pid.
	writeFile(t, root, "etc/passwd", "root:x:0:0:root:/root:/bin/sh\nstreaming:x:109:109:streaming:/:/sbin/nologin\n", 0o644)
	if err := os.MkdirAll(filepath.Join(root, "sys/class/net/tailscale0"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, root, "data/techo5-addons/plex/addon.json",
		`{"ports":[{"proto":"tcp","port":32400,"why":"Plex UI"}]}`, 0o644)
	writeFile(t, root, "run/dropbear-bench.pid", "123\n", 0o600)
	writeFile(t, root, "proc/net/tcp", strings.Join([]string{
		"  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode",
		"   0: 00000000:1B58 00000000:0000 0A 00000000:00000000 00:00000000 00000000   109        0 2001", // 7000/tcp
		"   1: 00000000:C000 00000000:0000 0A 00000000:00000000 00:00000000 00000000   109        0 2002", // 49152/tcp (streaming)
		"   2: 01004064:A112 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 2003", // CGNAT:41234 (tailscaled)
		"   3: 00000000:7E90 00000000:0000 0A 00000000:00000000 00:00000000 00000000  2000        0 2004", // 32400/tcp (add-on)
		"   4: 00000000:0016 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 2005", // 22/tcp (dropbear-bench)
	}, "\n")+"\n", 0o444)
	rep2 := Run(context.Background(), env)
	if it2 := itemByID(t, rep2, "open_ports"); it2.Status != Pass {
		t.Fatalf("expected legitimate AirPlay2/Tailscale/add-on/bench-SSH listeners to PASS, got %+v", it2)
	}

	// 3. Unreadable /proc/net/tcp (EISDIR read failure) must FAIL open_ports rather than passing via /proc/net/udp.
	if err := os.Remove(filepath.Join(root, "proc/net/tcp")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "proc/net/tcp"), 0o755); err != nil {
		t.Fatal(err)
	}
	rep3 := Run(context.Background(), env)
	if it3 := itemByID(t, rep3, "open_ports"); it3.Status != Fail {
		t.Fatalf("expected unreadable /proc/net/tcp to FAIL open_ports, got %+v", it3)
	}
}

func TestDevMemDistinguishesOpenEACCESFromReadEPERM(t *testing.T) {
	root, env, _ := buildHealthyFixture(t)
	// Replace STRICT_DEVMEM=y with STRICT_DEVMEM is not set in /proc/config.gz.
	noStrict := []byte(strings.ReplaceAll(healthyKernelConfigText(), "CONFIG_STRICT_DEVMEM=y", "# CONFIG_STRICT_DEVMEM is not set"))
	sum := sha256.Sum256(noStrict)
	writeGzipFile(t, root, "proc/config.gz", noStrict)
	writeFile(t, root, "usr/share/techo5/security/kernel-config-donut.sha256", hex.EncodeToString(sum[:])+"\n", 0o644)

	// Non-root os.Open("/dev/mem") failing with EACCES must NOT pass devmem when STRICT_DEVMEM is off!
	env.ProbeDevMem = func(p string, _ int64) error {
		return &os.PathError{Op: "open", Path: p, Err: syscall.EACCES}
	}
	rep := Run(context.Background(), env)
	if it := itemByID(t, rep, "devmem"); it.Status != Fail {
		t.Fatalf("open EACCES falsely passed devmem when STRICT_DEVMEM=n: %+v", it)
	}

	// Genuine kernel ReadAt refusal (EPERM) passes devmem.
	env.ProbeDevMem = func(p string, _ int64) error {
		return &os.PathError{Op: "read", Path: p, Err: syscall.EPERM}
	}
	rep2 := Run(context.Background(), env)
	if it := itemByID(t, rep2, "devmem"); it.Status != Pass {
		t.Fatalf("expected read EPERM to PASS devmem, got %+v", it)
	}
}

func TestWorldWritablePerRootCapContextCancelAndExpectedResultsParity(t *testing.T) {
	root, env, _ := buildHealthyFixture(t)

	// 1. Canceled context must FAIL world_writable_nodes instead of passing partial walk.
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	repCanceled := Run(cctx, env)
	if it := itemByID(t, repCanceled, "world_writable_nodes"); it.Status != Fail {
		t.Fatalf("expected canceled ctx to FAIL world_writable_nodes, got %+v", it)
	}

	// 2. Populate > 16,384 entries in sys/module and a 0666 file in proc/driver: must NOT pass!
	bigMod := filepath.Join(root, "sys/module/huge_mod/holders")
	if err := os.MkdirAll(bigMod, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := range 16400 {
		if err := os.WriteFile(filepath.Join(bigMod, "f"+strconv.Itoa(i)), nil, 0o444); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, root, "proc/driver/bad_drv", "1\n", 0o666)
	repCap := Run(context.Background(), env)
	if it := itemByID(t, repCap, "world_writable_nodes"); it.Status != Fail {
		t.Fatalf("expected >16384 sys/module entries + proc/driver 0666 node to FAIL, got %+v", it)
	}

	// 3. ParseBaseline expected_results schema: CONFIG_BT_DEBUGFS, CONFIG_FTRACE, CONFIG_BLK_DEV_LOOP
	// must desire "n", and CONFIG_ZRAM must accept "m" as well as "y".
	bl, err := ParseBaseline([]byte(`{
		"board": "rook",
		"soc": "mt8163",
		"kernel_series": "6.18",
		"expected_results": {
			"CONFIG_BT_DEBUGFS": "PASS",
			"CONFIG_FTRACE": "PASS",
			"CONFIG_BLK_DEV_LOOP": "PASS",
			"CONFIG_ZRAM": "PASS"
		}
	}`))
	if err != nil {
		t.Fatalf("ParseBaseline failed: %v", err)
	}
	fails := CheckConfigAgainstBaseline(map[string]string{
		"CONFIG_BT_DEBUGFS":   "n",
		"CONFIG_FTRACE":       "n",
		"CONFIG_BLK_DEV_LOOP": "n",
		"CONFIG_ZRAM":         "m",
	}, bl)
	if len(fails) != 0 {
		t.Fatalf("expected 0 baseline failures for disabled debug symbols + CONFIG_ZRAM=m, got %v", fails)
	}
}

func TestLegacyVendorKernelAndBtMacRedactionAndTransientSlotctl(t *testing.T) {
	root, env, _ := buildHealthyFixture(t)

	// 1. Active BT cache missing tmpfs must redact raw MAC in Item.Detail, while inactive stale BT cache is ignored.
	writeFile(t, root, "sys/class/bluetooth/hci0/address", "11:22:33:44:55:66\n", 0o444)
	if err := os.MkdirAll(filepath.Join(root, "var/lib/bluetooth/99:88:77:66:55:44/cache"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "var/lib/bluetooth/11:22:33:44:55:66/cache"), 0o700); err != nil {
		t.Fatal(err)
	}
	repBT := Run(context.Background(), env)
	itBT := itemByID(t, repBT, "mounts_userdata_emmc")
	if itBT.Status != Fail || strings.Contains(itBT.Detail, "11:22:33:44:55:66") || strings.Contains(itBT.Detail, "99:88:77:66:55:44") {
		t.Fatalf("expected active BT cache failure with redacted MAC, got %+v", itBT)
	}

	// Mount active hci0 cache on tmpfs (leaving stale 99:88:... unmounted) and simulate transient /store rw while slotctl runs.
	writeFile(t, root, "proc/4242/cmdline", "/bin/sh\x00/usr/local/sbin/slotctl\x00install\x00/tmp/rootfs.tar.gz\x00", 0o444)
	mounts := strings.Join([]string{
		"/dev/mmcblk0p12 / ext4 ro,noatime 0 0",
		"/dev/mmcblk0p12 /store ext4 rw,noatime 0 0",
		"tmpfs /run tmpfs rw,mode=755 0 0",
		"tmpfs /tmp tmpfs rw 0 0",
		"tmpfs /var/log tmpfs rw,mode=755 0 0",
		"tmpfs /var/tmp tmpfs rw 0 0",
		"tmpfs /dev/shm tmpfs rw 0 0",
		"/dev/mmcblk0p16 /data ext4 rw,noatime,commit=60 0 0",
		"tmpfs /var/lib/bluetooth/11:22:33:44:55:66/cache tmpfs rw,size=4096k,mode=700 0 0",
	}, "\n") + "\n"
	writeFile(t, root, "proc/mounts", mounts, 0o444)
	repOTA := Run(context.Background(), env)
	if it := itemByID(t, repOTA, "mounts_userdata_emmc"); it.Status != Pass {
		t.Fatalf("expected stale inactive BT cache dir to be ignored when active hci0 is mounted, got %+v", it)
	}
	if it := itemByID(t, repOTA, "mounts_root_and_tmpfs"); it.Status != Pass {
		t.Fatalf("expected transient /store rw during slotctl install to PASS, got %+v", it)
	}

	// 2. Legacy 4.9 vendor kernel without shipped baseline skips vendor world-writable module nodes & STRICT_DEVMEM.
	_ = os.Remove(filepath.Join(root, "usr/share/techo5/security/baseline-donut.json"))
	_ = os.Remove(filepath.Join(root, "usr/share/techo5/security/kernel-config-donut.sha256"))
	_ = os.Remove(filepath.Join(root, "proc/config.gz"))
	writeFile(t, root, "proc/sys/kernel/osrelease", "4.9.337-techo5\n", 0o444)
	writeFile(t, root, "sys/block/mmcblk0/stat", "1 2 3 4 5 6 7 8 9 10 11\n", 0o444)
	writeFile(t, root, "sys/module/vendor_wlan/parameters/dbg", "0\n", 0o666)
	env.ProbeDevMem = func(string, int64) error { return nil }
	repLegacy := Run(context.Background(), env)
	if !repLegacy.Passed() {
		t.Fatalf("expected legacy 4.9 kernel without baseline to report without failing vendor traits:\n%s", repLegacy.FormatText())
	}
}

// Fixes after the 12-15 integration reviews: /proc/net is a link and is still walked, the Bluetooth
// cache is found on kernels with no hci address attribute, the setup page's HTTPS port is echod's
// own, and the gate's baseline is this board's only.
func TestProcNetLinkBluetoothCacheHTTPSPortAndBoardBaseline(t *testing.T) {
	root, env, _ := buildHealthyFixture(t)

	// /proc/net as on Linux: a link to self/net, with a world-writable knob inside.
	if err := os.MkdirAll(filepath.Join(root, "proc/self"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(root, "proc/net"), filepath.Join(root, "proc/self/net")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("self/net", filepath.Join(root, "proc/net")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, root, "proc/self/net/wlan_dbg", "0\n", 0o666)
	// The setup page over HTTPS (8443) listening.
	writeFile(t, root, "proc/self/net/tcp", "  sl  local_address rem_address   st\n   0: 00000000:20FB 00000000:0000 0A\n", 0o444)
	rep := Run(context.Background(), env)
	if it := itemByID(t, rep, "world_writable_nodes"); it.Status != Fail || !strings.Contains(it.Detail, "wlan_dbg") {
		t.Errorf("a world-writable node under a linked /proc/net: got %+v", it)
	}
	if it := itemByID(t, rep, "open_ports"); it.Status != Pass {
		t.Errorf("8443 (setup page HTTPS) listening: got %+v", it)
	}

	// hci0 with no address attribute, as on current kernels: every cache dir is checked; with no
	// controller at all, none is.
	if err := os.MkdirAll(filepath.Join(root, "var/lib/bluetooth/AA:BB:CC:DD:EE:FF/cache"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "sys/class/bluetooth"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := activeBluetoothCachePaths(env); len(got) != 0 {
		t.Errorf("no Bluetooth controller but caches checked: %v", got)
	}
	writeFile(t, root, "sys/class/bluetooth/hci0/reset", "", 0o200)
	if got := activeBluetoothCachePaths(env); len(got) != 1 || !strings.HasSuffix(got[0], "/cache") {
		t.Errorf("Bluetooth cache with no hci address attribute: %v", got)
	}

	// Only this board's baseline (or the shared baseline.json) turns the gate on.
	env.Board = "donut"
	if !HasBaseline(env) {
		t.Error("baseline-donut.json ships but HasBaseline is false for donut")
	}
	env.Board = "crown"
	if HasBaseline(env) {
		t.Error("only donut's baseline ships but HasBaseline is true for crown")
	}
	env.BaselinePath = filepath.Join(root, "no-such-baseline.json")
	if HasBaseline(env) {
		t.Error("an explicit baseline path to a missing file counts as a baseline")
	}
}

// The sensor is published only where the rules apply: a vendor kernel with no baseline is not held
// to them, a mainline kernel is.
func TestStrictOnlyOnMainlineOrBaseline(t *testing.T) {
	for _, tc := range []struct {
		rel  string
		want bool
	}{{"4.9.337-g8d928c5176cc", false}, {"5.4.86-ab0013323246848", false}, {"6.18.56", true}} {
		root := t.TempDir()
		if err := os.MkdirAll(filepath.Join(root, "proc/sys/kernel"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "proc/sys/kernel/osrelease"), []byte(tc.rel+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := Strict(Env{Root: root, Board: "crown"}); got != tc.want {
			t.Errorf("Strict(%s) = %v, want %v", tc.rel, got, tc.want)
		}
	}
}

// An open network is reported, neither passed nor failed.
func TestWifiSecurityOpenNetworkIsSkipped(t *testing.T) {
	var got []Status
	env := Env{QueryWPACLI: func(context.Context) (string, error) {
		return "wpa_state=COMPLETED\nkey_mgmt=NONE\npairwise_cipher=NONE\n", nil
	}}
	checkWifiSecurity(context.Background(), env, func(_, _ string, st Status, _ string) { got = append(got, st) })
	if len(got) != 1 || got[0] != Skip {
		t.Fatalf("got %v, want one SKIP", got)
	}
}

// Raw-NAND UBI Dot boards (Echo Dot 4th gen brownie and Echo Pop 1st gen churro): UBIFS slot root
// (/, /store) and /data mounted rw with noatime pass, and emmc_stat skips cleanly with no /sys/block/mmcblk*
// even when a board baseline and --settle-gate are active.
func TestRawNANDUBIBoardsPassUBIFSMountsAndSkipEmmcStat(t *testing.T) {
	tmpfs := []string{
		"tmpfs /run tmpfs rw,mode=755 0 0",
		"tmpfs /tmp tmpfs rw 0 0",
		"tmpfs /var/log tmpfs rw,mode=755 0 0",
		"tmpfs /var/tmp tmpfs rw 0 0",
		"tmpfs /dev/shm tmpfs rw 0 0",
		"tmpfs /var/lib/bluetooth/AA:BB:CC:DD:EE:FF/cache tmpfs rw,size=4096k,mode=700 0 0",
	}

	for _, board := range []string{"brownie", "churro"} {
		t.Run(board, func(t *testing.T) {
			root, env, cfgSHA := buildHealthyFixture(t)
			env.Board = board
			env.RequireMainline = true
			env.SettleGate = true

			// Remove eMMC block devices: raw-NAND UBI boards have no mmcblk0.
			if err := os.RemoveAll(filepath.Join(root, "sys/block/mmcblk0")); err != nil {
				t.Fatal(err)
			}
			if err := os.RemoveAll(filepath.Join(root, "sys/block/mmcblk0boot0")); err != nil {
				t.Fatal(err)
			}

			// Copy board baseline and config hash under baseline-<board>.json.
			blBytes, err := os.ReadFile(filepath.Join(root, "usr/share/techo5/security/baseline-donut.json"))
			if err != nil {
				t.Fatal(err)
			}
			blBoard := strings.ReplaceAll(string(blBytes), `"board": "donut"`, `"board": "`+board+`"`)
			writeFile(t, root, "usr/share/techo5/security/baseline-"+board+".json", blBoard, 0o644)
			writeFile(t, root, "usr/share/techo5/security/kernel-config-"+board+".sha256", cfgSHA+"  kernel.config\n", 0o644)

			good := append([]string{
				"ubi0:userdata / ubifs rw,noatime 0 0",
				"ubi0:userdata /data ubifs rw,noatime 0 0",
				"ubi0:userdata /store ubifs rw,noatime 0 0",
			}, tmpfs...)
			writeFile(t, root, "proc/mounts", strings.Join(good, "\n")+"\n", 0o444)

			rep := Run(context.Background(), env)
			if !rep.Passed() || rep.Overall != Pass {
				t.Fatalf("%s healthy UBIFS + raw NAND failed:\n%s", board, rep.FormatText())
			}
			for _, id := range []string{"mounts_root_and_tmpfs", "mounts_userdata_emmc"} {
				if it := itemByID(t, rep, id); it.Status != Pass {
					t.Errorf("%s: expected %s PASS, got %+v", board, id, it)
				}
			}
			if it := itemByID(t, rep, "emmc_stat"); it.Status != Skip {
				t.Errorf("%s: expected emmc_stat SKIP without mmcblk, got %+v", board, it)
			}

			// Non-UBIFS root or /data missing noatime fails on UBI boards.
			bad := append([]string{
				"/dev/mmcblk0p12 / ext4 rw,noatime 0 0",
				"ubi0:userdata /data ubifs rw,relatime 0 0",
			}, tmpfs...)
			writeFile(t, root, "proc/mounts", strings.Join(bad, "\n")+"\n", 0o444)
			repBad := Run(context.Background(), env)
			if it := itemByID(t, repBad, "mounts_root_and_tmpfs"); it.Status != Fail || !strings.Contains(it.Detail, "want the slot on ubifs") {
				t.Errorf("%s root on ext4: expected FAIL, got %+v", board, it)
			}
			if it := itemByID(t, repBad, "mounts_userdata_emmc"); it.Status != Fail || !strings.Contains(it.Detail, "noatime") {
				t.Errorf("%s /data without noatime: expected FAIL, got %+v", board, it)
			}

			// UBIFS root or /store without noatime also fails.
			badNoAtime := append([]string{
				"ubi0:userdata / ubifs rw,relatime 0 0",
				"ubi0:userdata /store ubifs rw,relatime 0 0",
				"ubi0:userdata /data ubifs rw,noatime 0 0",
			}, tmpfs...)
			writeFile(t, root, "proc/mounts", strings.Join(badNoAtime, "\n")+"\n", 0o444)
			repNoAtime := Run(context.Background(), env)
			if it := itemByID(t, repNoAtime, "mounts_root_and_tmpfs"); it.Status != Fail ||
				!strings.Contains(it.Detail, "/ missing noatime") ||
				!strings.Contains(it.Detail, "/store missing noatime") {
				t.Errorf("%s UBIFS root/store without noatime: expected FAIL, got %+v", board, it)
			}

			// Missing /store or unrelated UBIFS root source fails on raw-NAND UBI boards.
			badSource := append([]string{
				"ubi0:cache / ubifs rw,noatime 0 0",
				"ubi0:userdata /data ubifs rw,noatime 0 0",
			}, tmpfs...)
			writeFile(t, root, "proc/mounts", strings.Join(badSource, "\n")+"\n", 0o444)
			repBadSource := Run(context.Background(), env)
			if it := itemByID(t, repBadSource, "mounts_root_and_tmpfs"); it.Status != Fail ||
				!strings.Contains(it.Detail, "/ source is ubi0:cache") ||
				!strings.Contains(it.Detail, "/store missing from /proc/mounts") {
				t.Errorf("%s unexpected UBIFS root source / missing /store: expected FAIL, got %+v", board, it)
			}
		})
	}
}

// The Echo Dot 3rd gen's 2019 refresh (crumpet) keeps its slots, its store and /data in one UBI volume,
// Fire OS's spare system_b, whose UBI device is not the first one. The mounts are the unit's own.
func TestCrumpetSlotsOnSystemB(t *testing.T) {
	const ubifs = " ubifs rw,noatime,compr=zlib 0 0"
	const tmpfs = `
tmpfs /dev/shm tmpfs rw,relatime,size=1024k 0 0
tmpfs /run tmpfs rw,relatime,mode=755 0 0
tmpfs /tmp tmpfs rw,relatime,size=32768k 0 0
tmpfs /var/log tmpfs rw,relatime,mode=755 0 0
tmpfs /var/tmp tmpfs rw,relatime,size=16384k 0 0
`
	mounts := func(root, store string) string {
		return "ubi1:system_b /data" + ubifs + "\n" + root + " /" + ubifs + "\n" + store + " /store" + ubifs + tmpfs
	}
	for name, tc := range map[string]struct {
		board, root, store string
		want               Status
		detail             string
	}{
		"as on the unit":      {"crumpet", "ubi1:system_b", "ubi1:system_b", Pass, "a slot on ubifs"},
		"with a clock":        {"doebrite", "ubi1:system_b", "ubi1:system_b", Pass, "a slot on ubifs"},
		"clock, wrong slot":   {"doebrite", "ubi1:system_a", "ubi1:system_b", Fail, "/ source is ubi1:system_a"},
		"another ubi device":  {"crumpet", "ubi0:system_b", "ubi0:system_b", Pass, "a slot on ubifs"},
		"Fire OS's own slot":  {"crumpet", "ubi1:system_a", "ubi1:system_b", Fail, "/ source is ubi1:system_a"},
		"store elsewhere":     {"crumpet", "ubi1:system_b", "ubi1:userdata", Fail, "/store source is ubi1:userdata"},
		"not a ubi device":    {"crumpet", "mtd:system_b", "ubi1:system_b", Fail, "/ source is mtd:system_b"},
		"the Echo Pop's root": {"churro", "ubi1:system_b", "ubi0:userdata", Fail, "want ubi0:userdata or ubi0:system_b"},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			env := Env{Root: root, Board: tc.board}
			writeFile(t, root, "proc/mounts", mounts(tc.root, tc.store), 0o444)
			got := map[string]Item{}
			add := func(id, _ string, st Status, detail string) { got[id] = Item{ID: id, Status: st, Detail: detail} }
			checkRootAndTmpfsMounts(env, add)
			checkUserdataEmmcMounts(env, false, add)
			checkEmmcStat(env, false, false, add)
			if it := got["mounts_root_and_tmpfs"]; it.Status != tc.want || !strings.Contains(it.Detail, tc.detail) {
				t.Errorf("mounts_root_and_tmpfs: got %+v, want %v with %q", it, tc.want, tc.detail)
			}
			if it := got["mounts_userdata_emmc"]; it.Status != Pass {
				t.Errorf("mounts_userdata_emmc: got %+v, want PASS", it)
			}
			if it := got["emmc_stat"]; it.Status != Skip {
				t.Errorf("emmc_stat: got %+v, want SKIP", it)
			}
		})
	}
}

// The Echo Plus 2nd gen (lidar) runs from its initramfs, so its root is read-write and in RAM, and its
// store is a folder of /data. A root on the flash, or another board's in RAM, is still held to the usual.
func TestLidarRootInRAM(t *testing.T) {
	const tmpfs = `
tmpfs /dev/shm tmpfs rw,relatime,size=1024k 0 0
tmpfs /run tmpfs rw,relatime,mode=755 0 0
tmpfs /tmp tmpfs rw,relatime,size=32768k 0 0
tmpfs /var/log tmpfs rw,relatime,mode=755 0 0
tmpfs /var/tmp tmpfs rw,relatime,size=16384k 0 0
`
	const ext4 = " ext4 rw,noatime,commit=60 0 0\n"
	for name, tc := range map[string]struct {
		board, root, store string
		want               Status
		detail             string
	}{
		"rootfs":               {"lidar", "rootfs / rootfs rw,size=498688k,nr_inodes=124672 0 0\n", ext4, Pass, "/ in RAM"},
		"tmpfs":                {"lidar", "none / tmpfs rw 0 0\n", ext4, Pass, "/ in RAM"},
		"a store with atime":   {"lidar", "rootfs / rootfs rw 0 0\n", " ext4 rw,relatime 0 0\n", Fail, "/store missing noatime"},
		"a root on the flash":  {"lidar", "/dev/mmcblk0p13 /" + ext4, ext4, Fail, "want ro"},
		"another board in RAM": {"donut", "rootfs / rootfs rw 0 0\n", ext4, Fail, "want ro"},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			env := Env{Root: root, Board: tc.board}
			writeFile(t, root, "proc/mounts", tc.root+"/dev/mmcblk0p13 /data"+ext4+"/dev/mmcblk0p13 /store"+tc.store+tmpfs, 0o444)
			got := map[string]Item{}
			add := func(id, _ string, st Status, detail string) { got[id] = Item{ID: id, Status: st, Detail: detail} }
			checkRootAndTmpfsMounts(env, add)
			checkUserdataEmmcMounts(env, true, add)
			if it := got["mounts_root_and_tmpfs"]; it.Status != tc.want || !strings.Contains(it.Detail, tc.detail) {
				t.Errorf("mounts_root_and_tmpfs: got %+v, want %v with %q", it, tc.want, tc.detail)
			}
			if it := got["mounts_userdata_emmc"]; it.Status != Pass {
				t.Errorf("mounts_userdata_emmc: got %+v, want PASS", it)
			}
		})
	}
}

// Non-UBI eMMC boards still enforce ro root, ext4 /data with commit=60, and a present mmcblk eMMC stat.
func TestNonUBIBoardsRejectUBIFSSlotMountsAndMissingEmmcStat(t *testing.T) {
	root, env, _ := buildHealthyFixture(t)
	env.Board = "donut"
	env.RequireMainline = true
	env.SettleGate = true

	if err := os.RemoveAll(filepath.Join(root, "sys/block/mmcblk0")); err != nil {
		t.Fatal(err)
	}
	mounts := []string{
		"ubi0:userdata / ubifs rw,noatime 0 0",
		"ubi0:userdata /data ubifs rw,noatime 0 0",
		"tmpfs /run tmpfs rw,mode=755 0 0",
		"tmpfs /tmp tmpfs rw 0 0",
		"tmpfs /var/log tmpfs rw,mode=755 0 0",
		"tmpfs /var/tmp tmpfs rw 0 0",
		"tmpfs /dev/shm tmpfs rw 0 0",
		"tmpfs /var/lib/bluetooth/AA:BB:CC:DD:EE:FF/cache tmpfs rw,size=4096k,mode=700 0 0",
	}
	writeFile(t, root, "proc/mounts", strings.Join(mounts, "\n")+"\n", 0o444)
	rep := Run(context.Background(), env)
	for _, id := range []string{"mounts_root_and_tmpfs", "mounts_userdata_emmc", "emmc_stat"} {
		if it := itemByID(t, rep, id); it.Status != Fail {
			t.Errorf("donut with UBIFS mounts and no eMMC: expected %s FAIL, got %+v", id, it)
		}
	}
}

// Raw-NAND UBI boards running --require-mainline without a shipped baseline JSON use the
// raw-NAND fallback baseline (MTD/UBI/UBIFS instead of EXT4/MMC_BLOCK) and accept monolithic
// kernels without CONFIG_MODULES or CONFIG_BPF_SYSCALL.
func TestRequireMainlineWithoutBaselineRawNANDMonolithic(t *testing.T) {
	root, env, _ := buildHealthyFixture(t)
	env.Board = "brownie"
	env.RequireMainline = true
	env.SettleGate = false

	// Remove shipped baselines so seccheck falls back to defaultMainlineBaselineForBoard.
	if err := os.Remove(filepath.Join(root, "usr/share/techo5/security/baseline-donut.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "usr/share/techo5/security/kernel-config-donut.sha256")); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(root, "sys/block/mmcblk0")); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(root, "sys/block/mmcblk0boot0")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, root, "proc/mounts", strings.Join([]string{
		"ubi0:userdata / ubifs rw,noatime 0 0",
		"ubi0:userdata /data ubifs rw,noatime 0 0",
		"ubi0:userdata /store ubifs rw,noatime 0 0",
		"tmpfs /run tmpfs rw,mode=755 0 0",
		"tmpfs /tmp tmpfs rw 0 0",
		"tmpfs /var/log tmpfs rw,mode=755 0 0",
		"tmpfs /var/tmp tmpfs rw 0 0",
		"tmpfs /dev/shm tmpfs rw 0 0",
		"tmpfs /var/lib/bluetooth/AA:BB:CC:DD:EE:FF/cache tmpfs rw,size=4096k,mode=700 0 0",
	}, "\n")+"\n", 0o444)

	// Build a monolithic raw-NAND mainline kernel config: no EXT4_FS, no MMC_BLOCK, no MODULES /
	// STRICT_MODULE_RWX, no BPF_SYSCALL / BPF_UNPRIV_DEFAULT_OFF; UBI + UBIFS enabled instead.
	cfgText := healthyKernelConfigText()
	for _, drop := range []string{
		"CONFIG_EXT4_FS=y",
		"CONFIG_MMC_BLOCK=y",
		"CONFIG_STRICT_MODULE_RWX=y",
		"CONFIG_BPF_UNPRIV_DEFAULT_OFF=y",
	} {
		sym := strings.SplitN(drop, "=", 2)[0]
		cfgText = strings.ReplaceAll(cfgText, drop, "# "+sym+" is not set")
	}
	cfgText += "# CONFIG_MODULES is not set\n# CONFIG_BPF_SYSCALL is not set\nCONFIG_MTD_UBI=y\nCONFIG_UBIFS_FS=y\n"
	writeGzipFile(t, root, "proc/config.gz", []byte(cfgText))

	rep := Run(context.Background(), env)
	if it := itemByID(t, rep, "kernel_config"); it.Status != Pass {
		t.Fatalf("expected raw-NAND monolithic fallback baseline to PASS kernel_config, got %+v", it)
	}

	// Missing CONFIG_UBIFS_FS must fail on a raw-NAND UBI board.
	noUBIFS := strings.ReplaceAll(cfgText, "CONFIG_UBIFS_FS=y", "# CONFIG_UBIFS_FS is not set")
	writeGzipFile(t, root, "proc/config.gz", []byte(noUBIFS))
	repNoUBIFS := Run(context.Background(), env)
	if it := itemByID(t, repNoUBIFS, "kernel_config"); it.Status != Fail || !strings.Contains(it.Detail, "CONFIG_UBIFS_FS") {
		t.Fatalf("expected missing CONFIG_UBIFS_FS to FAIL kernel_config, got %+v", it)
	}

	// Modular kernel (CONFIG_MODULES=y) without CONFIG_STRICT_MODULE_RWX must still fail.
	modNoRWX := strings.ReplaceAll(cfgText, "# CONFIG_MODULES is not set", "CONFIG_MODULES=y")
	writeGzipFile(t, root, "proc/config.gz", []byte(modNoRWX))
	repMod := Run(context.Background(), env)
	if it := itemByID(t, repMod, "kernel_config"); it.Status != Fail || !strings.Contains(it.Detail, "CONFIG_STRICT_MODULE_RWX") {
		t.Fatalf("expected CONFIG_MODULES=y without STRICT_MODULE_RWX to FAIL kernel_config, got %+v", it)
	}
}

// The Echo Dot 4th gen's image slots: the root is an overlay of the read-only image and a tmpfs. Any part of it
// that would let writes to / reach the flash, or the same root on another board, fails.
func TestBrownieImageSlotRoot(t *testing.T) {
	const (
		rootLine  = "overlay / overlay rw,relatime,lowerdir=/.t5/lower,upperdir=/.t5/upper/u,workdir=/.t5/upper/w 0 0"
		lowerLine = "/dev/ubiblock0_5 /.t5/lower squashfs ro,relatime 0 0"
		upperLine = "tmpfs /.t5/upper tmpfs rw,relatime,size=65536k,mode=700 0 0"
	)
	rest := []string{
		"ubi0:userdata /data ubifs rw,noatime 0 0",
		"ubi0:userdata /store ubifs rw,noatime 0 0",
		"tmpfs /run tmpfs rw,mode=755 0 0",
		"tmpfs /tmp tmpfs rw 0 0",
		"tmpfs /var/log tmpfs rw,mode=755 0 0",
		"tmpfs /var/tmp tmpfs rw 0 0",
		"tmpfs /dev/shm tmpfs rw 0 0",
	}
	for name, c := range map[string]struct {
		board, root, lower, upper string
		want                      Status
		detail                    string
	}{
		"image slot":     {"brownie", rootLine, lowerLine, upperLine, Pass, "read-only image"},
		"writable lower": {"brownie", rootLine, strings.Replace(lowerLine, " ro,", " rw,", 1), upperLine, Fail, "/.t5/lower"},
		"no lower":       {"brownie", rootLine, "", upperLine, Fail, "/.t5/lower"},
		"upper on flash": {"brownie", rootLine, lowerLine, "ubi0:userdata /.t5/upper ubifs rw,noatime 0 0", Fail, "/.t5/upper"},
		"other upperdir": {"brownie", strings.Replace(rootLine, "upperdir=/.t5/upper/u", "upperdir=/data/u", 1), lowerLine, upperLine, Fail, "upperdir="},
		"the Echo Pop":   {"churro", rootLine, lowerLine, upperLine, Fail, "want the slot on ubifs"},
	} {
		t.Run(name, func(t *testing.T) {
			root, env, _ := buildHealthyFixture(t)
			env.Board = c.board
			lines := append([]string{c.root, c.lower, c.upper}, rest...)
			writeFile(t, root, "proc/mounts", strings.Join(lines, "\n")+"\n", 0o444)
			it := itemByID(t, Run(context.Background(), env), "mounts_root_and_tmpfs")
			if it.Status != c.want || !strings.Contains(it.Detail, c.detail) {
				t.Errorf("got %+v, want %v with %q", it, c.want, c.detail)
			}
		})
	}
}
