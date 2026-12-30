//go:build dot

package wifi

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/lib/rootonly"
)

// stubNetEnv is a Dot: techo5-net in place, no keeper's library, and no DHCP client running.
func stubNetEnv(t *testing.T) (dir string, dhcpStarts *int) {
	t.Helper()
	dir = stubRestartEnv(t)
	prevTool, prevPid, prevScripts, prevStart := netTool, dhcpPid, dhcpScripts, startDHC
	t.Cleanup(func() { netTool, dhcpPid, dhcpScripts, startDHC = prevTool, prevPid, prevScripts, prevStart })

	iface = func() string { return "wlan0" }
	keeperLib = filepath.Join(dir, "techo5-lib.sh")
	netTool = filepath.Join(dir, "techo5-net")
	dhcpPid = filepath.Join(dir, "udhcpc.pid")
	dhcpScripts = []string{netTool}
	if err := os.WriteFile(netTool, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(netTool, 0o755); err != nil {
		t.Fatal(err)
	}
	starts := 0
	startDHC = func(...string) error { starts++; return nil }
	return dir, &starts
}

// It runs the image's own techo5-net with the setup flag held, and leaves a DHCP client running when
// techo5-net, which starts one only once joined, did not get that far.
func TestRestartNetRunsTheImagesOwnScript(t *testing.T) {
	_, starts := stubNetEnv(t)
	var calls []recordedCmd
	held := false
	runCmd = func(_ context.Context, name string, args ...string) (string, error) {
		held = Held()
		calls = append(calls, recordedCmd{name, args})
		return "techo5-net: not associated after 45 s (kept on the unit)", errors.New("exit status 1")
	}
	if err := RestartNet(context.Background()); err == nil || errors.Is(err, ErrNoRestart) {
		t.Errorf("RestartNet = %v, want techo5-net's failure", err)
	}
	want := []string{"-c", netRestartScript, "wifi-restart", netTool}
	if len(calls) != 1 || calls[0].name != "/bin/sh" || !slices.Equal(calls[0].args, want) {
		t.Fatalf("ran %+v", calls)
	}
	if !held || Held() {
		t.Errorf("the setup flag: held during %v, after %v", held, Held())
	}
	if *starts != 1 {
		t.Errorf("started %d DHCP clients, want 1", *starts)
	}
}

func TestRestartNetDoesNothingElsewhere(t *testing.T) {
	for name, set := range map[string]func(){
		"a board with the keeper": func() { _ = os.WriteFile(keeperLib, []byte("#\n"), 0o644); _ = os.Chmod(keeperLib, 0o644) },
		"another interface":       func() { iface = func() string { return "mlan0" } },
		"no techo5-net":           func() { _ = os.Remove(netTool) },
		"a techo5-net not root's": func() { rootonly.Owner = os.Getuid() + 1 },
	} {
		t.Run(name, func(t *testing.T) {
			_, starts := stubNetEnv(t)
			set()
			runCmd = func(context.Context, string, ...string) (string, error) { t.Error("ran a command"); return "", nil }
			if err := RestartNet(context.Background()); !errors.Is(err, ErrNoRestart) || *starts != 0 {
				t.Errorf("RestartNet = %v with %d DHCP clients started, want ErrNoRestart and none", err, *starts)
			}
		})
	}
}

// The script waits for the old supplicant to go before techo5-net starts a new one, ends one that does
// not go, and never touches a driver. killall, pidof and sleep are stubs: nothing real is stopped.
func TestTheRestartWaitsForTheOldSupplicant(t *testing.T) {
	for name, tc := range map[string]struct {
		goesAfter string // how many asks of pidof the old supplicant is still there for
		want      []string
	}{
		"gone at once":    {"0", []string{"killall udhcpc wpa_supplicant", "net restart 1"}},
		"gone in a while": {"3", []string{"killall udhcpc wpa_supplicant", "sleep 1", "sleep 1", "sleep 1", "net restart 1"}},
		"never goes": {"99", append(append([]string{"killall udhcpc wpa_supplicant"},
			slices.Repeat([]string{"sleep 1"}, 10)...), "killall -9 wpa_supplicant", "net restart 1")},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			for f, body := range map[string]string{
				"killall": `echo "killall $*" >> "$STUB/calls"`,
				"sleep":   `echo "sleep $*" >> "$STUB/calls"`,
				"pidof":   `n=$(cat "$STUB/asks" 2>/dev/null || echo 0); echo $((n+1)) > "$STUB/asks"; [ "$n" -lt "$GOES" ]`,
				"net":     `echo "net $* $T5_V6_EARLY" >> "$STUB/calls"`,
			} {
				if err := os.WriteFile(filepath.Join(dir, f), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			script := strings.Replace(netRestartScript, "PATH=/usr/local/sbin", "PATH="+dir+":/usr/local/sbin", 1)
			if script == netRestartScript {
				t.Fatal("the stubs are not on the script's PATH")
			}
			cmd := exec.Command("/bin/sh", "-c", script, "wifi-restart", filepath.Join(dir, "net"))
			cmd.Env = append(os.Environ(), "STUB="+dir, "GOES="+tc.goesAfter)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v: %s", err, out)
			}
			b, _ := os.ReadFile(filepath.Join(dir, "calls"))
			if got := strings.Split(strings.TrimSpace(string(b)), "\n"); !slices.Equal(got, tc.want) {
				t.Errorf("did %q, want %q", got, tc.want)
			}
		})
	}
	for _, never := range []string{"rmmod", "modprobe", "insmod", "reboot"} {
		if strings.Contains(netRestartScript, never) {
			t.Errorf("the script has %s", never)
		}
	}
}
