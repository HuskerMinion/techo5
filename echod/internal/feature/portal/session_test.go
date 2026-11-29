package portal

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// left is what a hotspot left behind on the fake device: files in /run, forwarding on, the flag held,
// a process not stopped, a jump not taken out.
func left(t *testing.T, f *fakeHost) {
	t.Helper()
	for p := range f.files {
		if strings.HasPrefix(p, runDir) {
			t.Errorf("left in /run: %s", p)
		}
	}
	if string(f.files[ipForward]) != "0\n" {
		t.Errorf("ip_forward left at %q", f.files[ipForward])
	}
	if f.held {
		t.Error("the Wi-Fi keeper's flag left held")
	}
	for name, p := range f.procs {
		if !p.stopped {
			t.Errorf("%s left running", name)
		}
	}
	cmds := f.commands()
	for _, u := range lines(unfirewall()) {
		if !slices.Contains(cmds, u) {
			t.Errorf("not run on the way down: %s", u)
		}
	}
	for _, c := range []string{"ip addr flush dev ap0", "ip link set ap0 down"} {
		if !slices.Contains(cmds, c) {
			t.Errorf("not run on the way down: %s", c)
		}
	}
}

// A hotspot comes up in the fenced order, with its files in /run only, then goes away whole.
func TestSessionUpAndDown(t *testing.T) {
	f := newFakeHost()
	s, err := openSession(context.Background(), f, testPlan())
	if err != nil {
		t.Fatal(err)
	}
	if !f.held {
		t.Error("the Wi-Fi keeper's flag not held")
	}
	if got := string(f.files[hostapdConf]); got != testPlan().hostapdConfig() {
		t.Errorf("hostapd config written: %q", got)
	}
	if f.modes[hostapdConf] != 0o600 {
		t.Errorf("hostapd config mode %o", f.modes[hostapdConf])
	}
	if string(f.files[ipForward]) != "1\n" {
		t.Error("ip_forward not on")
	}
	for p := range f.files {
		if p != ipForward && p != "/etc/resolv.conf" && !strings.HasPrefix(p, runDir) {
			t.Errorf("written outside /run: %s", p)
		}
	}
	// The order: the fence before hostapd, hostapd before the address, forwarding before dnsmasq.
	cmds := f.commands()
	at := func(prefix string) int {
		for i, c := range cmds {
			if strings.HasPrefix(c, prefix) {
				return i
			}
		}
		t.Fatalf("never run: %s", prefix)
		return -1
	}
	if !(at("ip6tables-legacy -w -I FORWARD 1 -o ap0") < at("start hostapd") && at("start hostapd") < at("ip addr add") &&
		at("ip addr add") < at("start dnsmasq")) {
		t.Errorf("out of order:\n%s", strings.Join(cmds, "\n"))
	}
	if slices.Contains(cmds, "start hostapd -P /run/techo5/portal/hostapd.pid /run/techo5/portal/hostapd.conf") == false {
		t.Errorf("hostapd started as: %v", cmds)
	}
	if s.gone() {
		t.Error("gone while running")
	}
	f.proc("dnsmasq").exit()
	if !s.gone() {
		t.Error("dnsmasq stopping by itself was not seen")
	}
	s.teardown()
	left(t, f)
	for _, c := range f.commands() {
		if strings.Contains(c, testPlan().password) {
			t.Errorf("the password is on a command line: %s", c)
		}
	}
}

// A start that fails at any step takes back everything it had done.
func TestFailedStartTearsDown(t *testing.T) {
	for _, c := range []struct {
		name    string
		failCmd string
		silent  bool
	}{
		{name: "a firewall rule", failCmd: "-t mangle -N"},
		{name: "hostapd", failCmd: "start hostapd"},
		{name: "hostapd never up", silent: true},
		{name: "the address", failCmd: "ip addr add"},
		{name: "dnsmasq", failCmd: "start dnsmasq"},
	} {
		t.Run(c.name, func(t *testing.T) {
			saved := readyWithin
			readyWithin = 50 * time.Millisecond
			t.Cleanup(func() { readyWithin = saved })
			f := newFakeHost()
			f.failCmd, f.silent = c.failCmd, c.silent
			if _, err := openSession(context.Background(), f, testPlan()); err == nil {
				t.Fatal("the start did not fail")
			}
			left(t, f)
		})
	}
}

// A phone joining is counted, once, from hostapd's word and from the leases alike.
func TestPhonesCounted(t *testing.T) {
	f := newFakeHost()
	s, err := openSession(context.Background(), f, testPlan())
	if err != nil {
		t.Fatal(err)
	}
	defer s.teardown()
	s.hostapdLine("ap0: AP-STA-CONNECTED 02:00:00:00:00:0a")
	s.hostapdLine("ap0: AP-STA-CONNECTED 02:00:00:00:00:0A")
	_ = f.write(leaseFile, []byte("1700000000 02:00:00:00:00:0a 10.213.47.10 phone *\n1700000000 02:00:00:00:00:0b 10.213.47.11 * *\n"), 0o644)
	if n := s.phones(); n != 2 {
		t.Errorf("phones = %d, want 2", n)
	}
}

// The fence checked during a session: a jump gone is an error; ours under another is put back on top.
func TestGuard(t *testing.T) {
	f := newFakeHost()
	s, err := openSession(context.Background(), f, testPlan())
	if err != nil {
		t.Fatal(err)
	}
	defer s.teardown()
	if err := s.guard(context.Background()); err != nil {
		t.Fatalf("a whole fence: %v", err)
	}
	f.failCmd = "-t mangle -C FORWARD"
	if err := s.guard(context.Background()); err == nil {
		t.Error("a jump gone was not seen")
	}
}

// A daemon that died with a hotspot up: the next start stops what it left by pid file, puts ip_forward
// back and takes the rest away. With nothing left, it runs nothing.
func TestCleanup(t *testing.T) {
	f := newFakeHost()
	cleanup(context.Background(), f)
	if len(f.commands()) != 0 || len(f.ended) != 0 {
		t.Errorf("cleanup with nothing left ran %v", f.commands())
	}
	f.files[runDir] = nil
	f.files[forwardWas] = []byte("0\n")
	f.files[ipForward] = []byte("1\n")
	f.held = true
	cleanup(context.Background(), f)
	if !slices.Equal(f.ended, []string{"dnsmasq", "hostapd"}) {
		t.Errorf("leftovers stopped: %v", f.ended)
	}
	left(t, f)
}

// testPortal is a Portal on the fake device, its looks answered by the test.
type testPortal struct {
	*Portal
	f   *fakeHost
	mu  sync.Mutex
	at  time.Time
	v   verdict
	net link
}

func newTestPortal() *testPortal {
	tp := &testPortal{f: newFakeHost(), at: time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC),
		net: link{network: "Example Inn", address: "192.0.2.40"}}
	p := newPortal(tp.f)
	p.check = func(context.Context) verdict { tp.mu.Lock(); defer tp.mu.Unlock(); return tp.v }
	p.link = func(context.Context) link { tp.mu.Lock(); defer tp.mu.Unlock(); return tp.net }
	p.now = func() time.Time { tp.mu.Lock(); defer tp.mu.Unlock(); return tp.at }
	p.mac = func() string { return "02:00:00:00:ab:12" }
	p.wan = func() string { return "wlan0" }
	tp.Portal = p
	return tp
}

// after moves the clock and takes one look.
func (tp *testPortal) after(d time.Duration) {
	tp.mu.Lock()
	tp.at = tp.at.Add(d)
	tp.mu.Unlock()
	tp.step(context.Background())
}

func (tp *testPortal) answer(v verdict) { tp.mu.Lock(); tp.v = v; tp.mu.Unlock() }

// detected brings the test portal to a network that wants a sign-in.
func (tp *testPortal) detected(t *testing.T) {
	t.Helper()
	tp.answer(signIn)
	tp.after(0)      // the join
	tp.after(settle) // the first look
	if !tp.State().Detected {
		t.Fatal("a sign-in page was not found")
	}
}

// The whole of it: found, started from the screen, online, stopped; and found again when the sign-in
// runs out later, as a new finding.
func TestSignInFlow(t *testing.T) {
	tp := newTestPortal()
	if tp.StartFromScreen() {
		t.Fatal("started with no sign-in wanted")
	}
	tp.detected(t)
	st := tp.State()
	if !st.Capable || st.Episode != 1 || st.MAC == "" {
		t.Fatalf("state %+v", st)
	}
	if !tp.StartFromScreen() {
		t.Fatal("the press did not start it")
	}
	if tp.StartFromScreen() {
		t.Error("a second press started another")
	}
	tp.after(0)
	h := tp.State().Hotspot
	if h.Phase != Running || h.Name != "TECHO5-AB12" || len(h.Password) < 12 || h.Code != joinCode(h.Name, h.Password) {
		t.Fatalf("hotspot %+v", h)
	}
	if !strings.Contains(string(tp.f.files[hostapdConf]), "channel=6") {
		t.Error("a link on 5 GHz did not put the hotspot on channel 6")
	}
	tp.answer(online)
	tp.after(tick)
	if h := tp.State().Hotspot; h.Phase != Online {
		t.Fatalf("after the sign-in: %+v", h)
	}
	if tp.State().Detected {
		t.Error("still wanting a sign-in once online")
	}
	left(t, tp.f)
	tp.after(shownFor + tick)
	if h := tp.State().Hotspot; h.Phase != Off {
		t.Errorf("the online word stayed: %+v", h)
	}
	// The sign-in runs out a day later.
	tp.answer(signIn)
	tp.after(againOnline)
	if st := tp.State(); !st.Detected || st.Episode != 2 {
		t.Errorf("an expired sign-in: %+v", st)
	}
}

// It stops by itself after ten minutes, on Cancel, and when the link moves to another network.
func TestSessionStops(t *testing.T) {
	for _, c := range []struct {
		name string
		do   func(tp *testPortal)
	}{
		{"ten minutes", func(tp *testPortal) { tp.after(lifetime) }},
		{"cancel", func(tp *testPortal) { tp.Cancel(); tp.after(0) }},
		{"another network", func(tp *testPortal) {
			tp.mu.Lock()
			tp.net = link{network: "Another Network", address: "198.51.100.7"}
			tp.mu.Unlock()
			tp.after(tick)
			tp.after(tick)
		}},
		{"hostapd stopped", func(tp *testPortal) { tp.f.proc("hostapd").exit(); tp.after(tick) }},
		{"the fence changed", func(tp *testPortal) { tp.f.failCmd = "-C INPUT"; tp.after(guardEvery) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			tp := newTestPortal()
			tp.detected(t)
			tp.StartFromScreen()
			tp.after(0)
			if tp.State().Hotspot.Phase != Running {
				t.Fatal("not running")
			}
			tp.after(tick)
			if tp.State().Hotspot.Phase != Running {
				t.Fatal("stopped by itself")
			}
			c.do(tp)
			if h := tp.State().Hotspot; h.Phase != Off {
				t.Fatalf("still %+v", h)
			}
			tp.mu.Lock()
			sess := tp.sess
			tp.mu.Unlock()
			if sess != nil {
				t.Fatal("the session is still held")
			}
			tp.f.failCmd = ""
			left(t, tp.f)
		})
	}
}

// A device whose ap0 will not come up as an access point says it once, and then has no button until a
// restart; one with no ap0 never has one.
func TestNoHotspot(t *testing.T) {
	saved := readyWithin
	readyWithin = 50 * time.Millisecond
	t.Cleanup(func() { readyWithin = saved })
	tp := newTestPortal()
	tp.f.silent = true
	tp.detected(t)
	if !tp.StartFromScreen() {
		t.Fatal("not started")
	}
	tp.after(0)
	if st := tp.State(); st.Hotspot.Phase != Failed || st.Capable {
		t.Errorf("after a failed start: %+v", st)
	}
	left(t, tp.f)
	if tp.StartFromScreen() {
		t.Error("started again after failing")
	}
	tp.Dismiss()
	if tp.State().Hotspot.Phase != Off {
		t.Error("the failure stayed after it was put away")
	}

	tp = newTestPortal()
	tp.f.noAP = true
	tp.detected(t)
	if tp.State().Capable || tp.StartFromScreen() {
		t.Error("a device with no ap0 offered the hotspot")
	}
}

// No look while the device has no address, a new network forgets the old one's finding, and no answer
// changes nothing.
func TestDetection(t *testing.T) {
	tp := newTestPortal()
	tp.mu.Lock()
	tp.net = link{}
	tp.mu.Unlock()
	tp.answer(signIn)
	tp.after(0)
	tp.after(time.Hour)
	if tp.State().Detected {
		t.Error("found with no network")
	}
	tp = newTestPortal()
	tp.detected(t)
	tp.answer(unknown)
	tp.after(againSignIn)
	if !tp.State().Detected {
		t.Error("no answer cleared the finding")
	}
	tp.mu.Lock()
	tp.net = link{network: "Home", address: "192.168.1.50"}
	tp.mu.Unlock()
	tp.after(tick)
	if tp.State().Detected {
		t.Error("another network kept the old one's finding")
	}
}

// A look at the link that comes back empty (a supplicant slow to answer) and the same network found
// again is the same finding: its notice is not brought back. Another network's is a new one.
func TestSameNetworkSameFinding(t *testing.T) {
	tp := newTestPortal()
	tp.detected(t)
	set := func(l link) { tp.mu.Lock(); tp.net = l; tp.mu.Unlock() }
	inn := tp.net
	set(link{})
	tp.after(tick)
	set(inn)
	tp.after(tick)
	tp.after(settle)
	if st := tp.State(); !st.Detected || st.Episode != 1 {
		t.Errorf("after a blip: %+v", st)
	}
	set(link{network: "Another Inn", address: "198.51.100.7"})
	tp.after(tick)
	tp.after(settle)
	if st := tp.State(); !st.Detected || st.Episode != 2 {
		t.Errorf("another network: %+v", st)
	}
}
