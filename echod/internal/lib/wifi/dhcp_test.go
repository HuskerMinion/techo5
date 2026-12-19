package wifi

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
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
	want := "-i wlan0 -B -b -R -t 10 -p " + dhcpPid + " -x hostname:anna-s-room -F anna-s-room -s " + dhcpOwn
	if strings.Join(ran, " ") != want {
		t.Fatalf("started with %q, want %q", strings.Join(ran, " "), want)
	}
	if b, err := os.ReadFile(dhcpOwn); err != nil || !strings.Contains(string(b), "route add default gw") {
		t.Fatalf("its script: %q %v", b, err)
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
