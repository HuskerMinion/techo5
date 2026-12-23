package wifi

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// A device that booted with no network has no DHCP client: one is started, with the boot's arguments
// and a script of its own when the boot left none; one that is running is left alone.
func TestADHCPClientIsStartedWhenNoneRuns(t *testing.T) {
	dir := t.TempDir()
	_ = os.Chmod(dir, 0o755) // as root's /run/techo5 is: not writable by others
	wp, ws, wo, wst, wi := dhcpPid, dhcpScripts, dhcpOwn, startDHC, iface
	t.Cleanup(func() { dhcpPid, dhcpScripts, dhcpOwn, startDHC, iface = wp, ws, wo, wst, wi })
	dhcpPid = filepath.Join(dir, "udhcpc.pid")
	dhcpScripts = []string{filepath.Join(dir, "none.sh")}
	dhcpOwn = filepath.Join(dir, "udhcpc.sh")
	iface = func() string { return "wlan0" }
	wn := dhcpNameFile
	t.Cleanup(func() { dhcpNameFile = wn })
	dhcpNameFile = filepath.Join(dir, "name")
	if err := os.WriteFile(dhcpNameFile, []byte("Anna's room\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var ran []string
	startDHC = func(args ...string) error { ran = args; return nil }

	if !startDHCP() {
		t.Fatal("no client was started with none running")
	}
	// The device's name goes with it, as the boot's client sends it (t5_dhcp_args).
	want := "-i wlan0 -B -b -R -t 10 -p " + dhcpPid + " -x hostname:anna-s-room -F anna-s-room -O ntpsrv -s " + dhcpOwn
	if strings.Join(ran, " ") != want {
		t.Fatalf("started with %q, want %q", strings.Join(ran, " "), want)
	}
	if b, err := os.ReadFile(dhcpOwn); err != nil || !strings.Contains(string(b), "route add default gw") {
		t.Fatalf("its script: %q %v", b, err)
	}
	// A router found to answer only a client that does not ask for a broadcast (#1193).
	wu := dhcpUnicast
	t.Cleanup(func() { dhcpUnicast = wu })
	dhcpUnicast = filepath.Join(dir, "dhcp-unicast")
	if err := os.WriteFile(dhcpUnicast, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if !startDHCP() || strings.Join(ran, " ") != strings.Replace(want, " -B", "", 1) {
		t.Fatalf("with the plain request kept, started with %q", strings.Join(ran, " "))
	}
	// One running (this test's own process stands in for it): left alone.
	if err := os.WriteFile(dhcpPid, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ran = nil
	if startDHCP() || ran != nil {
		t.Fatal("a second client was started beside a running one")
	}
}

// A pid file whose number now belongs to something that is not udhcpc (this test's own process stands
// in for it) is never signaled: stopping the client must not end whatever took its number.
func TestStoppingTheDHCPClientLeavesAnotherProcessAlone(t *testing.T) {
	dir := t.TempDir()
	wp := dhcpPid
	t.Cleanup(func() { dhcpPid = wp })
	dhcpPid = filepath.Join(dir, "udhcpc.pid")
	if err := os.WriteFile(dhcpPid, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if isDHCPClient(os.Getpid()) {
		t.Fatal("the test binary was taken for udhcpc")
	}
	stopDHCP() // would end this test with SIGTERM if it signaled
}

// The Dot's DHCP script keeps the time servers the network offered (option 42) in RAM: addresses only,
// four at most, and a renew with the same servers leaves the file as it was.
func TestDHCPScriptKeepsOfferedTimeServers(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"ifconfig", "route"} {
		if err := os.WriteFile(filepath.Join(bin, n), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	run := filepath.Join(dir, "run")
	script := filepath.Join(dir, "udhcpc.sh")
	if err := os.WriteFile(script, []byte(strings.ReplaceAll(dhcpScript, "/run/techo5", run)), 0o755); err != nil {
		t.Fatal(err)
	}
	offer := func(ntpsrv string) {
		t.Helper()
		cmd := exec.Command("sh", script, "bound")
		cmd.Env = []string{"PATH=" + bin + ":/usr/bin:/bin", "interface=wlan0", "ip=198.51.100.5", "subnet=255.255.255.0", "ntpsrv=" + ntpsrv}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("script: %v %s", err, out)
		}
	}
	file := filepath.Join(run, "ntp-dhcp")
	offer("192.0.2.1 -q ntp.example 192.0.2.2 192.0.2.3 192.0.2.4 192.0.2.5")
	if b, _ := os.ReadFile(file); string(b) != "192.0.2.1\n192.0.2.2\n192.0.2.3\n192.0.2.4\n" {
		t.Fatalf("file: %q", b)
	}
	// Addresses a server cannot have are dropped before the four are counted.
	offer("0.0.0.0 224.0.0.1 255.255.255.255 127.0.0.1 256.1.1.1 01.2.3.4 1.2.3 192.0.2.1 192.0.2.2 192.0.2.3 192.0.2.4 192.0.2.5")
	if b, _ := os.ReadFile(file); string(b) != "192.0.2.1\n192.0.2.2\n192.0.2.3\n192.0.2.4\n" {
		t.Fatalf("file with unusable addresses first: %q", b)
	}
	offer("192.0.2.1 -q ntp.example 192.0.2.2 192.0.2.3 192.0.2.4 192.0.2.5")
	old := time.Now().Add(-time.Hour)
	_ = os.Chtimes(file, old, old)
	offer("192.0.2.1 192.0.2.2 192.0.2.3 192.0.2.4")
	if fi, _ := os.Stat(file); !fi.ModTime().Equal(old.Truncate(time.Second)) && fi.ModTime().After(old.Add(time.Minute)) {
		t.Fatal("a renew with the same servers rewrote the file")
	}
	offer("")
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("a lease with no time servers left the file: %v", err)
	}
}
