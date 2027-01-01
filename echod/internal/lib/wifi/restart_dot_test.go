//go:build dot

package wifi

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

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

// netBox is the supplicant and techo5-net as a restart finds them: wpa_cli answers while up is there, and
// techo5-net, stood in for by run, is at it until it is told to end.
type netBox struct {
	dir   string
	mu    sync.Mutex
	order []string
}

func (n *netBox) did(what string) { n.mu.Lock(); n.order = append(n.order, what); n.mu.Unlock() }

func (n *netBox) list() []string { n.mu.Lock(); defer n.mu.Unlock(); return slices.Clone(n.order) }

func (n *netBox) supplicant(t *testing.T, up bool) {
	t.Helper()
	f := filepath.Join(n.dir, "up")
	if !up {
		_ = os.Remove(f)
	} else if err := os.WriteFile(f, nil, 0o600); err != nil {
		t.Error(err)
	}
}

// newNetBox stubs wpa_cli, whose calls go to a file: it fails without a supplicant, as the real one.
func newNetBox(t *testing.T, state string) *netBox {
	t.Helper()
	dir, _ := stubNetEnv(t)
	n := &netBox{dir: dir}
	prevRun, prevPoll, prevQuiet := runNet, newSupplicantPoll, quietFlag
	newSupplicantPoll, quietFlag = 5*time.Millisecond, filepath.Join(dir, "wifi-quiet")
	t.Cleanup(func() { runNet, newSupplicantPoll, quietFlag = prevRun, prevPoll, prevQuiet })
	bin := filepath.Join(dir, "bin")
	_ = os.Mkdir(bin, 0o755)
	stub := "#!/bin/sh\n[ -e '" + dir + "/up' ] || exit 255\nfor a; do :; done\n" +
		"[ \"$a\" = status ] && { echo wpa_state=" + state + "; exit 0; }\necho \"$a\" >> '" + dir + "/cli'\necho OK\n"
	if err := os.WriteFile(filepath.Join(bin, "wpa_cli"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return n
}

func (n *netBox) cli() string {
	b, _ := os.ReadFile(filepath.Join(n.dir, "cli"))
	return strings.TrimSpace(string(b))
}

// It stops the old supplicant, runs the image's own techo5-net with the setup flag held, and leaves a DHCP
// client running when techo5-net, which starts one only once joined, did not get that far.
func TestRestartNetRunsTheImagesOwnScript(t *testing.T) {
	n := newNetBox(t, "SCANNING")
	starts := 0
	startDHC = func(...string) error { starts++; return nil }
	var calls []recordedCmd
	held := false
	runNet = func(_ context.Context, name string, args ...string) (string, error) {
		held = Held()
		calls = append(calls, recordedCmd{name, args})
		if len(calls) == 1 {
			return "", nil
		}
		n.supplicant(t, true)
		return "techo5-net: not associated after 45 s (kept on the unit)", errors.New("exit status 1")
	}
	if err := RestartNet(context.Background()); err == nil || errors.Is(err, ErrNoRestart) || errors.Is(err, ErrHeld) {
		t.Errorf("RestartNet = %v, want techo5-net's failure", err)
	}
	if len(calls) != 2 || !slices.Equal(calls[0].args, []string{"-c", netStopScript, "wifi-stop"}) ||
		!slices.Equal(calls[1].args, []string{"-c", netStartScript, "wifi-restart", netTool}) {
		t.Fatalf("ran %+v", calls)
	}
	if !held || Held() {
		t.Errorf("the setup flag: held during %v, after %v", held, Held())
	}
	if starts != 1 {
		t.Errorf("started %d DHCP clients, want 1", starts)
	}
}

// techo5-net exits 1 on a network with no IPv4, joined or not: joined is what counts.
func TestARestartThatJoinedWithNoIPv4IsNoFailure(t *testing.T) {
	n := newNetBox(t, "COMPLETED")
	n.supplicant(t, true)
	runNet = func(context.Context, string, ...string) (string, error) { return "", errors.New("exit status 1") }
	if err := RestartNet(context.Background()); err != nil {
		t.Errorf("RestartNet = %v on a link that is up", err)
	}
}

// Nothing is brought back, or stopped, while something else has the network or it is off on purpose.
func TestABringBackDoesNotBeginWhileTheNetworkIsHeld(t *testing.T) {
	for name, take := range map[string]func() (release func()){
		"a setup or the hotspot": func() func() { Hold("portal", true); return func() { Hold("portal", false) } },
		"quiet hours": func() func() {
			_ = os.WriteFile(quietFlag, nil, 0o600)
			return func() { _ = os.Remove(quietFlag) }
		},
		"a network being forgotten": useNetwork,
	} {
		t.Run(name, func(t *testing.T) {
			n := newNetBox(t, "DISCONNECTED")
			n.supplicant(t, true)
			runNet = func(context.Context, string, ...string) (string, error) { n.did("ran"); return "", nil }
			release := take()
			if err := RestartNet(context.Background()); !errors.Is(err, ErrHeld) {
				t.Errorf("RestartNet = %v, want ErrHeld", err)
			}
			if err := Rejoin(context.Background()); !errors.Is(err, ErrHeld) {
				t.Errorf("Rejoin = %v, want ErrHeld", err)
			}
			if len(n.list()) != 0 || n.cli() != "" {
				t.Errorf("ran %q, told the supplicant %q", n.list(), n.cli())
			}
			release()
			if err := Rejoin(context.Background()); err != nil || n.cli() != "reassociate" {
				t.Errorf("Rejoin after it = %v, told the supplicant %q", err, n.cli())
			}
		})
	}
}

// What comes along during a restart waits until the new supplicant is there and nothing more is stopped,
// and the restart then ends early. Quiet hours leave the new supplicant told to stay off.
func TestARestartGivesWay(t *testing.T) {
	for name, tc := range map[string]struct {
		come func() error
		told string
	}{
		"quiet hours":    {func() error { return Pause(context.Background()) }, "disconnect"},
		"the hotspot":    {func() error { Hold("portal", true); return nil }, ""},
		"another change": {func() error { useNetwork()(); return nil }, ""},
	} {
		t.Run(name, func(t *testing.T) {
			n := newNetBox(t, "SCANNING")
			t.Cleanup(func() { Hold("portal", false) })
			stopping, came := make(chan struct{}), make(chan error, 1)
			calls := 0
			runNet = func(ctx context.Context, _ string, _ ...string) (string, error) {
				if calls++; calls == 1 { // the old supplicant is being stopped
					close(stopping)
					time.Sleep(30 * time.Millisecond)
					return "", nil
				}
				time.Sleep(30 * time.Millisecond)
				if ctx.Err() != nil {
					t.Error("cut short with no supplicant started")
				}
				n.did("new supplicant")
				n.supplicant(t, true)
				select {
				case <-ctx.Done():
				case <-time.After(10 * time.Second):
					t.Error("did not give way")
				}
				return "", ctx.Err()
			}
			go func() {
				<-stopping
				err := tc.come()
				n.did("came")
				came <- err
			}()
			if err := RestartNet(context.Background()); !errors.Is(err, ErrHeld) {
				t.Errorf("RestartNet = %v, want ErrHeld", err)
			}
			if err := <-came; err != nil {
				t.Errorf("what came along failed: %v", err)
			}
			if got := n.list(); !slices.Equal(got, []string{"new supplicant", "came"}) {
				t.Errorf("order %q", got)
			}
			if n.cli() != tc.told {
				t.Errorf("told the supplicant %q, want %q", n.cli(), tc.told)
			}
		})
	}
}

// A daemon that ends during a restart does not leave the device without a supplicant.
func TestARestartIsNotCutShortBeforeTheNewSupplicant(t *testing.T) {
	n := newNetBox(t, "SCANNING")
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	runNet = func(rctx context.Context, _ string, _ ...string) (string, error) {
		if calls++; calls == 1 {
			cancel()
			return "", rctx.Err()
		}
		time.Sleep(30 * time.Millisecond)
		if rctx.Err() != nil {
			t.Error("cut short with no supplicant started")
		}
		n.supplicant(t, true)
		<-rctx.Done()
		return "", rctx.Err()
	}
	if err := RestartNet(ctx); err == nil || calls != 2 {
		t.Errorf("RestartNet = %v after %d scripts", err, calls)
	}
}

// Ending the wait ends the script's own children and leaves what went to a session of its own, as the
// supplicant and the DHCP client do.
func TestEndingTheScriptLeavesTheDaemons(t *testing.T) {
	setsid, err := exec.LookPath("setsid")
	if err != nil {
		t.Skip("no setsid")
	}
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pid := func(name string) int {
		for range 200 {
			b, _ := os.ReadFile(filepath.Join(dir, name))
			if p, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
				return p
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("%s did not start", name)
		return 0
	}
	alive := func(p int) bool {
		b, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(p), "stat"))
		return err == nil && !strings.Contains(string(b), ") Z ")
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = runNet(ctx, "/bin/sh", "-c", `"$1" sh -c 'echo $$ > "$0/daemon"; exec sleep 30' "$2" >/dev/null 2>&1 &
sh -c 'echo $$ > "$0/child"; exec sleep 30' "$2"; echo`, "t", setsid, dir)
	}()
	daemon, child := pid("daemon"), pid("child")
	defer func() {
		if p, err := os.FindProcess(daemon); err == nil {
			_ = p.Kill()
		}
	}()
	cancel()
	<-done
	for i := 0; i < 100 && alive(child); i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if alive(child) || !alive(daemon) {
		t.Errorf("the script's child is alive: %v, the daemon: %v; want only the daemon", alive(child), alive(daemon))
	}
}

func TestCarrierAndPacketsAreTheKernels(t *testing.T) {
	stubNetEnv(t)
	prev := netClass
	netClass = t.TempDir()
	t.Cleanup(func() { netClass = prev })
	if Carrier() || Received() != 0 {
		t.Error("a carrier or packets with no interface")
	}
	_ = os.MkdirAll(filepath.Join(netClass, "wlan0", "statistics"), 0o755)
	_ = os.WriteFile(filepath.Join(netClass, "wlan0", "carrier"), []byte("1\n"), 0o644)
	_ = os.WriteFile(filepath.Join(netClass, "wlan0", "statistics", "rx_packets"), []byte("42\n"), 0o644)
	if !Carrier() || Received() != 42 {
		t.Errorf("carrier %v, %d packets", Carrier(), Received())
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
			prev := runNet
			t.Cleanup(func() { runNet = prev })
			set()
			runNet = func(context.Context, string, ...string) (string, error) { t.Error("ran a command"); return "", nil }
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
			for _, s := range []string{netStopScript, netStartScript} {
				script := strings.Replace(s, "PATH=/usr/local/sbin", "PATH="+dir+":/usr/local/sbin", 1)
				if script == s {
					t.Fatal("the stubs are not on the script's PATH")
				}
				cmd := exec.Command("/bin/sh", "-c", script, "wifi-restart", filepath.Join(dir, "net"))
				cmd.Env = append(os.Environ(), "STUB="+dir, "GOES="+tc.goesAfter)
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("%v: %s", err, out)
				}
			}
			b, _ := os.ReadFile(filepath.Join(dir, "calls"))
			if got := strings.Split(strings.TrimSpace(string(b)), "\n"); !slices.Equal(got, tc.want) {
				t.Errorf("did %q, want %q", got, tc.want)
			}
		})
	}
	for _, never := range []string{"rmmod", "modprobe", "insmod", "reboot"} {
		if strings.Contains(netStopScript+netStartScript, never) {
			t.Errorf("the script has %s", never)
		}
	}
}
