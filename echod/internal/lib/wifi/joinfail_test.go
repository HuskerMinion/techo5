package wifi

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

// How far a failed join came is read from the furthest state seen for the network asked for, not
// from the state the wait ended in: a wrong passphrase ends in scanning or disconnected, having been
// through the key exchange on the way (#894).
func TestJoinStage(t *testing.T) {
	for _, c := range []struct {
		name  string
		seen  []Status
		final string
		want  JoinStage
	}{
		{"never found", []Status{{State: "disconnected"}, {State: "scanning"}}, "scanning", JoinNoAnswer},
		{"asked and not taken on", []Status{{State: "scanning"}, {SSID: "Home", State: "associating"}, {State: "scanning"}}, "scanning", JoinNoAnswer},
		{"key exchange, still in it", []Status{{SSID: "Home", State: "4way_handshake"}}, "4way_handshake", JoinKeys},
		{"key exchange, then thrown off", []Status{{SSID: "Home", State: "associated"}, {SSID: "Home", State: "4way_handshake"}, {State: "disconnected"}}, "disconnected", JoinKeys},
		{"group keys", []Status{{SSID: "Home", State: "group_handshake"}, {State: "scanning"}}, "scanning", JoinKeys},
		{"taken on, then gone", []Status{{SSID: "Home", State: "associated"}, {State: "disconnected"}}, "disconnected", JoinDropped},
		{"taken on and waiting, open", []Status{{SSID: "Home", State: "associated"}}, "associated", JoinDropped},
		{"no supplicant", []Status{{State: "no supplicant"}}, "no supplicant", JoinUnknown},
		{"joined, then gone", []Status{{SSID: "Home", State: "4way_handshake"}, {SSID: "Home", State: "completed", Connected: true}, {State: "disconnected"}}, "disconnected", JoinDropped},
		// Still on, or back on, the network it was on: that says nothing about the one asked for.
		{"another network's link", []Status{{SSID: "Old", State: "completed", Connected: true, Freq: 2437}}, "completed", JoinUnknown},
	} {
		p := joinProgress{ssid: "Home"}
		for _, st := range c.seen {
			p.see(st)
		}
		e := &JoinError{SSID: "Home", State: c.final, Reached: p.reached, Freq: p.freq}
		if got := e.Stage(); got != c.want {
			t.Errorf("%s: stage %d, want %d (reached %q)", c.name, got, c.want, p.reached)
		}
		if c.name == "another network's link" && p.freq != 0 {
			t.Errorf("the other network's frequency %d was taken for this one's", p.freq)
		}
	}
	// Taken on and waiting on a network with a passphrase or a sign-in: the keys or the sign-in never
	// finished, as a wrong one does.
	p := joinProgress{ssid: "Home", secured: true}
	p.see(Status{SSID: "Home", State: "associated"})
	if got := (&JoinError{SSID: "Home", State: "associated", Reached: p.reached, Secured: p.secured}).Stage(); got != JoinKeys {
		t.Errorf("a secured join stuck taken on: stage %d, want %d", got, JoinKeys)
	}
	// The text other callers show is what it always was.
	if got := (&JoinError{SSID: "Home", State: "scanning"}).Error(); got != `wifi: could not join "Home" (scanning)` {
		t.Error(got)
	}
}

func TestHeardOnAndBand(t *testing.T) {
	scan := "bssid / frequency / signal level / flags / ssid\n" +
		"02:00:00:00:00:01\t2437\t-48\t[WPA2-PSK-CCMP][ESS]\tHome\n" +
		"02:00:00:00:00:02\t5180\t-40\t[WPA2-PSK-CCMP][ESS]\tHome\n" +
		"02:00:00:00:00:03\t5180\t-70\t[WPA2-PSK-CCMP][ESS]\tHome\n" +
		"02:00:00:00:00:04\t2412\t-30\t[WPA2-PSK-CCMP][ESS]\tNext door\n" +
		"short line\n"
	if got := heardOn(scan, "Home"); !reflect.DeepEqual(got, []int{5180, 2437}) {
		t.Errorf("heard on %v, want the 5 GHz radio first and each frequency once", got)
	}
	if got := heardOn(scan, "Nowhere"); len(got) != 0 {
		t.Errorf("heard a network that is not there on %v", got)
	}
	for freq, want := range map[int]string{2412: "2.4 GHz", 2484: "2.4 GHz", 5180: "5 GHz", 5825: "5 GHz", 5955: "6 GHz", 0: "", 900: ""} {
		if got := Band(freq); got != want {
			t.Errorf("Band(%d) = %q, want %q", freq, got, want)
		}
	}
}

// A join that never completes leaves a line in the log with how far it came, the band and the
// link's evidence, and its error says the same to the caller; the passphrase and the key made from
// it are in neither (#894).
func TestAFailedJoinIsLogged(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs /bin/sh")
	}
	withConf(t, conf([]string{block("Old", "hunter2hunter")}))
	oldTimeout, oldPoll := joinTimeout, joinPoll
	joinTimeout, joinPoll = 50*time.Millisecond, 10*time.Millisecond
	t.Cleanup(func() { joinTimeout, joinPoll = oldTimeout, oldPoll })

	dir := t.TempDir()
	script := `#!/bin/sh
shift 4
case "$1" in
list_networks)
	printf 'network id / ssid / bssid / flags\n0\tUpstairs\tany\t\n1\tOld\tany\t\n'
	;;
status)
	printf 'bssid=02:00:00:00:00:02\nssid=Upstairs\nkey_mgmt=WPA2-PSK\nwpa_state=4WAY_HANDSHAKE\n'
	;;
scan_results)
	printf 'bssid / frequency / signal level / flags / ssid\n02:00:00:00:00:02\t5180\t-61\t[WPA2-PSK-CCMP][ESS]\tUpstairs\n'
	;;
*)
	echo OK
	;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "wpa_cli"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	var buf bytes.Buffer
	was := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(was) })

	const passphrase = "correct-horse-battery"
	err := Join(context.Background(), "Upstairs", passphrase)
	var je *JoinError
	if !errors.As(err, &je) {
		t.Fatalf("Join err = %v, want a JoinError", err)
	}
	if je.Stage() != JoinKeys || je.State != "4way_handshake" || je.Freq != 5180 {
		t.Errorf("JoinError = %+v, want the key exchange on 5180", je)
	}
	log := buf.String()
	for _, want := range []string{"level=WARN", "ssid=Upstairs", "state=4way_handshake", "reached=4way_handshake",
		"freq=5180", `band="5 GHz"`, "heard_on=5180", "wpa_state=4WAY_HANDSHAKE", "key_mgmt=WPA2-PSK"} {
		if !strings.Contains(log, want) {
			t.Errorf("the log has no %s:\n%s", want, log)
		}
	}
	for _, leak := range []string{passphrase, psk("Upstairs", passphrase), "02:00:00"} {
		if strings.Contains(log, leak) || strings.Contains(err.Error(), leak) {
			t.Errorf("%q is in the log or the error:\n%s\n%v", leak, log, err)
		}
	}
}

// A join whose reading after the deadline finds it completed is joined, not failed with the old
// configuration put back.
func TestAJoinCompletedAtTheDeadlineIsJoined(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs /bin/sh")
	}
	withConf(t, conf([]string{block("Old", "hunter2hunter")}))
	dir := t.TempDir()
	oldTimeout, oldIface := joinTimeout, iface
	wp, ws, wo, wst, wn := dhcpPid, dhcpScripts, dhcpOwn, startDHC, netTool
	t.Cleanup(func() {
		joinTimeout, iface = oldTimeout, oldIface
		dhcpPid, dhcpScripts, dhcpOwn, startDHC, netTool = wp, ws, wo, wst, wn
	})
	joinTimeout = 0 // the wait is over before the first reading: only the last one is taken
	iface = func() string { return "lo" }
	dhcpPid, dhcpScripts, dhcpOwn = filepath.Join(dir, "udhcpc.pid"), nil, filepath.Join(dir, "own", "udhcpc.sh")
	startDHC = func(...string) error { return nil }
	netTool = filepath.Join(dir, "techo5-net")

	script := `#!/bin/sh
shift 4
case "$1" in
list_networks)
	printf 'network id / ssid / bssid / flags\n0\tUpstairs\tany\t\n1\tOld\tany\t\n'
	;;
status)
	printf 'ssid=Upstairs\nwpa_state=COMPLETED\nfreq=5180\n'
	;;
*)
	echo OK
	;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "wpa_cli"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := Join(context.Background(), "Upstairs", "correct-horse-battery"); err != nil {
		t.Fatalf("a join completed at the deadline failed: %v", err)
	}
	b, err := os.ReadFile(Conf)
	if err != nil || len(blocks(string(b))) != 2 || ssidOf(blocks(string(b))[0]) != "Upstairs" {
		t.Errorf("the new network was not kept: %q %v", b, err)
	}
}
