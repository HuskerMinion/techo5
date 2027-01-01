package portal

import (
	"context"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// left is what a hotspot left behind on the fake device: files in /run, forwarding on, the flag held,
// a process not stopped, a jump not taken out.
func left(t *testing.T, f *fakeHost) {
	t.Helper()
	leftOn(t, f, defaultAP)
}

// leftOn is left for a hotspot on ap: p2p0 has its address taken off and is left up.
func leftOn(t *testing.T, f *fakeHost, ap string) {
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
	if len(f.chains) != 0 {
		t.Errorf("chains left: %v", f.chains)
	}
	for _, u := range lines(unfirewall(ap, false)) {
		if !slices.Contains(cmds, u) {
			t.Errorf("not run on the way down: %s", u)
		}
	}
	down := []string{"ip addr flush dev " + ap}
	if ap != p2pAP {
		down = append(down, "ip link set "+ap+" down")
	}
	for _, c := range down {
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
		if p != ipForward && !strings.HasPrefix(p, "/etc/") && !strings.HasPrefix(p, "/sys/") && !strings.HasPrefix(p, runDir) {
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
	cleanup(f, defaultAP)
	if len(f.commands()) != 0 || len(f.ended) != 0 {
		t.Errorf("cleanup with nothing left ran %v", f.commands())
	}
	f.files[runDir] = nil
	f.files[ipForward] = []byte("1\n") // and nothing kept of what it was: off, as the device has it
	f.held = true
	cleanup(f, defaultAP)
	if !slices.Equal(f.ended, []string{"dnsmasq", "hostapd", "wpa_supplicant"}) {
		t.Errorf("leftovers stopped: %v", f.ended)
	}
	left(t, f)
}

// testPortal is a Portal on the fake device, its looks answered by the test.
type testPortal struct {
	*Portal
	f      *fakeHost
	mu     sync.Mutex
	at     time.Time
	v      verdict
	host   string
	port   int // 80 when 0 and there is a host
	page   bool
	net    link
	homeUp bool
}

func newTestPortal() *testPortal {
	tp := &testPortal{f: newFakeHost(), at: time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC),
		net: link{network: "Example Inn", address: "192.0.2.40"}}
	p := newPortal(tp.f)
	p.ap = apWay{iface: defaultAP} // a Show's, whatever the build; the Dot 2's has tests of its own
	p.check = func(context.Context) answer {
		tp.mu.Lock()
		defer tp.mu.Unlock()
		tp.f.checks++
		a := answer{v: tp.v, host: tp.host, port: tp.port, page: tp.page}
		if a.host != "" && a.port == 0 {
			a.port = 80
		}
		return a
	}
	p.link = func(context.Context) link { tp.mu.Lock(); defer tp.mu.Unlock(); return tp.net }
	p.now = func() time.Time { tp.mu.Lock(); defer tp.mu.Unlock(); return tp.at }
	p.mac = func() string { return "02:00:00:00:ab:12" }
	p.home = func() bool { tp.mu.Lock(); defer tp.mu.Unlock(); return tp.homeUp }
	p.resolve = func(_ context.Context, name string, _ []string) []string {
		if name == "login.example.invalid" {
			return []string{"192.0.2.31"}
		}
		return nil
	}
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

	// A kernel with no nat table: the notice, and no button.
	tp = newTestPortal()
	tp.f.failCmd = "-t nat -S"
	tp.detected(t)
	if tp.State().Capable || tp.StartFromScreen() {
		t.Error("a kernel with no nat table offered the hotspot")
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

// The plan comes from the device: the link's gateway and subnet, its name servers out the link only (not
// one over the tailnet), the sign-in page's address from the redirect, and dnsmasq's own user.
func TestPlanFromTheDevice(t *testing.T) {
	tp := newTestPortal()
	tp.mu.Lock()
	tp.host = "192.0.2.30"
	tp.mu.Unlock()
	tp.detected(t)
	pl, err := tp.plan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if pl.wanGateway != "192.0.2.1" || !slices.Equal(pl.lan, []string{"192.0.2.0/24"}) ||
		!slices.Equal(pl.upstream, []string{"192.0.2.53"}) || !signInIs(pl.signIn, "192.0.2.30 80 443") ||
		pl.dnsUser != "techo5-dns" || pl.dnsGroup != "inet" || !pl.route {
		t.Errorf("plan %+v", pl)
	}
	// No user of its own for dnsmasq: no hotspot rather than one as root.
	delete(tp.f.files, "/etc/passwd")
	if _, err := tp.plan(context.Background()); err == nil {
		t.Error("planned with no user for dnsmasq")
	}
}

// The leases file is dnsmasq's user's; the folder only passed through.
func TestLeasesOwnedByDnsmasqUser(t *testing.T) {
	f := newFakeHost()
	s, err := openSession(context.Background(), f, testPlan())
	if err != nil {
		t.Fatal(err)
	}
	defer s.teardown()
	if f.owners[leaseFile] != "techo5-dns:inet" || f.modes[leaseFile] != 0o600 || f.modes[runDir] != 0o711 {
		t.Errorf("owners %v, modes %o %o", f.owners, f.modes[leaseFile], f.modes[runDir])
	}
}

// Once the first phone has an address, only it gets past the fence; a second gets nothing.
func TestOnlyTheFirstPhone(t *testing.T) {
	tp := newTestPortal()
	tp.detected(t)
	tp.StartFromScreen()
	tp.after(0)
	_ = tp.f.write(leaseFile, []byte("1700000900 02:00:00:00:00:0b 10.213.47.11 * *\n1700000000 02:00:00:00:00:0a 10.213.47.10 phone *\n"), 0o600)
	tp.after(tick)
	cmds := tp.f.commands()
	for _, r := range lines(lockRules(defaultAP, "02:00:00:00:00:0a", "10.213.47.10")) {
		if !slices.Contains(cmds, r) {
			t.Errorf("not run: %s", r)
		}
	}
	for _, c := range cmds {
		if strings.Contains(c, "--mac-source 02:00:00:00:00:0b") {
			t.Errorf("the second phone let through: %s", c)
		}
	}
	tp.after(tick)
	n := 0
	for _, c := range tp.f.commands() {
		if strings.Contains(c, "--mac-source") {
			n++
		}
	}
	if n != 2 {
		t.Errorf("the lock went in %d times", n/2)
	}
	if !slices.Contains(tp.f.commands(), ipt+" -w -t mangle -I "+chainGuard+" 1 -i ap0 ! -s 10.213.47.10 -j DROP") {
		t.Error("not locked to the first phone's address too")
	}
	tp.Cancel()
	tp.after(0)
	left(t, tp.f)
}

// A redirect to another host during the session lets the phones reach it too, once.
func TestNewSignInHostAllowed(t *testing.T) {
	tp := newTestPortal()
	tp.detected(t)
	tp.StartFromScreen()
	tp.after(0)
	tp.mu.Lock()
	tp.host = "login.example.invalid"
	tp.mu.Unlock()
	tp.after(tick)
	tp.after(tick)
	for _, port := range []int{80, 443} {
		rule := strings.Join(allowRule("192.0.2.31", port), " ")
		n := 0
		for _, c := range tp.f.commands() {
			if c == rule {
				n++
			}
		}
		if n != 1 {
			t.Errorf("the new host's rule for %d ran %d times", port, n)
		}
	}
}

// signInIs is whether ds is want: each address with its ports, as "ip port port", by ", ".
func signInIs(ds []signInDest, want string) bool {
	var got []string
	for _, d := range ds {
		f := []string{d.ip}
		for _, p := range d.ports {
			f = append(f, strconv.Itoa(p))
		}
		got = append(got, strings.Join(f, " "))
	}
	return strings.Join(got, ", ") == want
}

// The device's own address, loopback or link-local is never let through as the sign-in page's, whether
// the look's redirect or page names it or a name resolves to it. A name server of the device's is let
// through only on the port its address named, never on 53 nor on 80 or 443 for another: before the
// session or during it, from a redirect.
func TestSignInNameServerOnItsPortOnly(t *testing.T) {
	for _, c := range []struct {
		host string
		port int
		want string
	}{
		{"192.0.2.53", 80, "192.0.2.53 80"},
		{"192.0.2.53", 8088, "192.0.2.53 8088"},
		{"192.0.2.53", 53, ""},
		{"192.0.2.40", 80, ""},
		{"127.0.0.1", 80, ""},
		{"169.254.1.1", 80, ""},
		{"255.255.255.255", 80, ""},
		{"ns.example.invalid", 443, "192.0.2.53 443"},
	} {
		tp := newTestPortal()
		tp.f.taken = []*net.IPNet{{IP: net.IPv4(192, 0, 2, 40), Mask: net.CIDRMask(24, 32)}}
		tp.resolve = func(context.Context, string, []string) []string { return []string{"192.0.2.53", "192.0.2.40"} }
		tp.mu.Lock()
		tp.host, tp.port = c.host, c.port
		tp.mu.Unlock()
		tp.detected(t)
		pl, err := tp.plan(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if !signInIs(pl.signIn, c.want) {
			t.Errorf("%s:%d: let through %+v, want %q", c.host, c.port, pl.signIn, c.want)
		}
	}
	tp := newTestPortal()
	tp.detected(t)
	tp.StartFromScreen()
	tp.after(0)
	for _, page := range []bool{false, true} {
		tp.mu.Lock()
		tp.host, tp.port, tp.page = "192.0.2.53", 53, page
		tp.mu.Unlock()
		tp.after(tick)
	}
	for _, c := range tp.f.commands() {
		if strings.Contains(c, "-d 192.0.2.53 ") {
			t.Errorf("the name server let through on 53: %s", c)
		}
	}
	tp.Cancel()
	tp.after(0)
	left(t, tp.f)
}

// Omada's controller is a name server of the network's too, and its page names http on 8088: the phones
// reach it on tcp 8088 alone. A redirect during the session to the same host on https 8843 (the
// controller's HTTPS redirect) adds 8843, and nothing else; the way down leaves nothing.
func TestOmadaOnANameServer(t *testing.T) {
	tp := newTestPortal()
	tp.f.files["/etc/resolv.conf"] = []byte("nameserver 192.0.2.2\n")
	tp.mu.Lock()
	tp.host, tp.port, tp.page = "192.0.2.2", 8088, true
	tp.mu.Unlock()
	tp.detected(t)
	pl, err := tp.plan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(pl.upstream, []string{"192.0.2.2"}) || !signInIs(pl.signIn, "192.0.2.2 8088") {
		t.Fatalf("plan: upstream %v, sign-in %+v", pl.upstream, pl.signIn)
	}
	tp.StartFromScreen()
	tp.after(0)
	dst := func() []string {
		var out []string
		for _, c := range tp.f.commands() {
			if strings.Contains(c, " "+chainDst+" ") && strings.Contains(c, "192.0.2.2 ") {
				out = append(out, c)
			}
		}
		return out
	}
	if got, want := dst(), []string{ipt + " -w -t mangle -A " + chainDst + " -d 192.0.2.2 -p tcp --dport 8088 -j ACCEPT"}; !slices.Equal(got, want) {
		t.Errorf("at the start:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	tp.mu.Lock()
	tp.port, tp.page = 8843, false
	tp.mu.Unlock()
	tp.after(tick)
	tp.after(tick)
	want := []string{ipt + " -w -t mangle -A " + chainDst + " -d 192.0.2.2 -p tcp --dport 8088 -j ACCEPT",
		ipt + " -w -t mangle -I " + chainDst + " 1 -d 192.0.2.2 -p tcp --dport 8843 -j ACCEPT"}
	if got := dst(); !slices.Equal(got, want) {
		t.Errorf("after the redirect to 8843:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	tp.Cancel()
	tp.after(0)
	left(t, tp.f)
}

// A sign-in host that is no name server is reached on its address's port and on 80 and 443 too: a name
// that resolves to a private address, from http with no port (80 and 443), and one with :8080 (8080, 80
// and 443), in the firewall's rules as they go in.
func TestSignInHostPorts(t *testing.T) {
	for _, c := range []struct {
		port int
		want []string
	}{
		{80, []string{"80", "443"}},
		{8080, []string{"8080", "80", "443"}},
	} {
		tp := newTestPortal()
		tp.resolve = func(_ context.Context, name string, _ []string) []string {
			if name == "portal.example" {
				return []string{"10.20.30.40"}
			}
			return nil
		}
		tp.mu.Lock()
		tp.host, tp.port = "portal.example", c.port
		tp.mu.Unlock()
		tp.detected(t)
		pl, err := tp.plan(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		var want []string
		for _, p := range c.want {
			want = append(want, ipt+" -w -t mangle -A "+chainDst+" -d 10.20.30.40 -p tcp --dport "+p+" -j ACCEPT")
		}
		var got []string
		for _, r := range lines(pl.firewall()) {
			if strings.Contains(r, "-d 10.20.30.40 ") {
				got = append(got, r)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf(":%d:\n%s\nwant\n%s", c.port, strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
		// Before the private ranges are dropped.
		fw := lines(pl.firewall())
		if slices.Index(fw, want[len(want)-1]) > slices.Index(fw, ipt+" -w -t mangle -A "+chainDst+" -d 10.0.0.0/8 -j DROP") {
			t.Errorf(":%d: let through after the private ranges are dropped", c.port)
		}
		tp.StartFromScreen()
		tp.after(0)
		tp.Cancel()
		tp.after(0)
		left(t, tp.f)
	}
}

// A host only a page names is taken from the look that found the sign-in, not from a look during the
// session; a redirect during it still is.
func TestPageHostNotTakenDuringSession(t *testing.T) {
	tp := newTestPortal()
	tp.mu.Lock()
	tp.host, tp.page = "192.0.2.30", true
	tp.mu.Unlock()
	tp.detected(t)
	pl, err := tp.plan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !signInIs(pl.signIn, "192.0.2.30 80 443") {
		t.Errorf("the finding's page host: %v", pl.signIn)
	}
	tp.StartFromScreen()
	tp.after(0)
	tp.mu.Lock()
	tp.host = "login.example.invalid"
	tp.mu.Unlock()
	tp.after(tick)
	rule := strings.Join(allowRule("192.0.2.31", 80), " ")
	if slices.Contains(tp.f.commands(), rule) {
		t.Error("a page's host was let through during the session")
	}
	tp.mu.Lock()
	tp.page = false
	tp.mu.Unlock()
	tp.after(tick)
	if !slices.Contains(tp.f.commands(), rule) {
		t.Error("a redirect's host was not let through during the session")
	}
}

// A jump found under another is put back on top, the new copy in before the old one goes (by number);
// one on top is left alone.
func TestGuardPutsJumpsBackOnTop(t *testing.T) {
	f := newFakeHost()
	s, err := openSession(context.Background(), f, testPlan())
	if err != nil {
		t.Fatal(err)
	}
	defer s.teardown()
	f.tops[ipt+" mangle FORWARD"] = "-P FORWARD ACCEPT\n-A FORWARD -j other\n-A FORWARD -j " + chainGuard + "\n"
	f.tops[ip6t+" filter FORWARD"] = "-A FORWARD -i ap0 -j " + chainFwd + "\n-A FORWARD -j other\n-A FORWARD -o ap0 -j " + chainFwd + "\n"
	before := len(f.commands())
	if err := s.guard(context.Background()); err != nil {
		t.Fatal(err)
	}
	moved := f.commands()[before:]
	ins := slices.Index(moved, ipt+" -w -t mangle -I FORWARD 1 -j "+chainGuard)
	del := slices.Index(moved, ipt+" -w -t mangle -D FORWARD 3")
	if ins < 0 || del < 0 || ins > del {
		t.Errorf("mangle FORWARD not put in first and the old one taken out by number:\n%s", strings.Join(moved, "\n"))
	}
	for _, c := range []struct{ key, chain string }{{ipt + " mangle FORWARD", "FORWARD"}, {ip6t + " filter FORWARD", "FORWARD"}} {
		var ours []string
		for _, tp := range tops(defaultAP) {
			if tp.cmd+" "+tp.table+" "+tp.chain == c.key {
				ours = tp.ours
			}
		}
		if !onTop(f.tops[c.key], c.chain, ours) {
			t.Errorf("%s not on top after:\n%s", c.key, f.tops[c.key])
		}
		for _, o := range ours {
			if n := len(ruleNumbers(f.tops[c.key], c.chain, o)); n != 1 {
				t.Errorf("%s: %d copies of %s", c.key, n, o)
			}
		}
	}
	for _, c := range moved {
		if strings.Contains(c, "-t filter -D INPUT") || strings.Contains(c, "-I INPUT") {
			t.Errorf("a jump on top was moved: %s", c)
		}
	}
}

// Forwarding off before the hotspot that will not go off again keeps the mangle fence (and the folder
// that says what forwarding was); the rest goes, and the next start takes the kept chains over. Forwarding
// on before is somebody else's: the fence goes with the rest. Chains that would not go keep the folder,
// but not the password.
func TestTeardownKeepsTheFenceWhileForwarding(t *testing.T) {
	f := newFakeHost()
	f.stuck = true
	s, err := openSession(context.Background(), f, testPlan())
	if err != nil {
		t.Fatal(err)
	}
	s.teardown()
	for k := range f.chains {
		if !strings.Contains(k, "mangle") {
			t.Errorf("left: %s", k)
		}
	}
	if !f.chains[ipt+" mangle "+chainGuard] || !f.chains[ipt+" mangle "+chainDst] {
		t.Error("the fence went while forwarding stays on")
	}
	if _, ok := f.files[hostapdConf]; ok {
		t.Error("the password's file stayed")
	}
	if !f.exists(runDir) {
		t.Error("the folder went with the fence still up")
	}
	if f.held {
		t.Error("the keeper's flag stayed")
	}
	s, err = openSession(context.Background(), f, testPlan())
	if err != nil {
		t.Fatalf("the next start, over the kept fence: %v", err)
	}
	if !slices.Contains(f.commands(), ipt+" -w -t mangle -F "+chainGuard) {
		t.Error("the kept fence was not emptied for the new one")
	}
	f.stuck = false
	s.teardown()
	left(t, f)

	f = newFakeHost()
	f.files[ipForward] = []byte("1\n") // on before the hotspot
	s, err = openSession(context.Background(), f, testPlan())
	if err != nil {
		t.Fatal(err)
	}
	s.teardown()
	if len(f.chains) != 0 {
		t.Errorf("chains kept for forwarding that was on before: %v", f.chains)
	}
	if string(f.files[ipForward]) != "1\n" {
		t.Errorf("ip_forward = %q, want it as it was", f.files[ipForward])
	}

	f = newFakeHost()
	f.keepX = true
	s, err = openSession(context.Background(), f, testPlan())
	if err != nil {
		t.Fatal(err)
	}
	s.teardown()
	if !f.exists(runDir) {
		t.Error("the folder went though chains would not")
	}
	if _, ok := f.files[hostapdConf]; ok {
		t.Error("the password's file stayed")
	}
}

// No more than maxSignIn addresses of sign-in pages are let through in a session.
func TestSignInAddressesCapped(t *testing.T) {
	f := newFakeHost()
	s, err := openSession(context.Background(), f, testPlan())
	if err != nil {
		t.Fatal(err)
	}
	defer s.teardown()
	var ds []signInDest
	for i := 0; i < 20; i++ {
		ds = append(ds, signInDest{"198.51.100." + strconv.Itoa(i+1), []int{80}})
	}
	if err := s.allow(context.Background(), ds); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, c := range f.commands() {
		if strings.Contains(c, "-I "+chainDst+" 1") {
			n++
		}
	}
	if n != maxSignIn-1 { // the plan's own one counts
		t.Errorf("%d more let through, want %d", n, maxSignIn-1)
	}
	// And no more than maxPorts ports of one: the plan's own address has two.
	before := len(f.commands())
	if err := s.allow(context.Background(), []signInDest{{"192.0.2.30", []int{8080, 8443, 8843, 9000}}}); err != nil {
		t.Fatal(err)
	}
	if got := f.commands()[before:]; len(got) != maxPorts-2 {
		t.Errorf("more ports let through: %q", got)
	}
}

// A look with no answer waits longer each time, to an hour; an answer starts it over.
func TestBackoff(t *testing.T) {
	for n, want := range []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 16 * time.Minute, 32 * time.Minute, time.Hour, time.Hour} {
		if got := backoff(n); got != want {
			t.Errorf("backoff(%d) = %v, want %v", n, got, want)
		}
	}
	tp := newTestPortal()
	tp.answer(unknown)
	tp.after(0)
	tp.after(settle)
	tp.mu.Lock()
	first := tp.nextLook.Sub(tp.at)
	tp.mu.Unlock()
	tp.after(first)
	tp.mu.Lock()
	second := tp.nextLook.Sub(tp.at)
	tp.mu.Unlock()
	if first != time.Minute || second != 2*time.Minute {
		t.Errorf("waits %v then %v", first, second)
	}
}

// Online on a network that never wanted a sign-in: a look an hour on, for a sign-in from before a
// restart that runs out. On one that did: every 20 minutes.
func TestOnlineLooks(t *testing.T) {
	tp := newTestPortal()
	tp.answer(online)
	tp.after(0)
	tp.after(settle)
	tp.mu.Lock()
	next, at := tp.nextLook, tp.at
	tp.mu.Unlock()
	if next.Sub(at) != againQuiet {
		t.Errorf("on a network that never wanted a sign-in, the next look in %v", next.Sub(at))
	}
	tp.answer(signIn)
	tp.after(againQuiet)
	if !tp.State().Detected {
		t.Error("a sign-in that ran out on a network found online after a restart was not found")
	}
	tp.answer(online)
	tp.after(againSignIn)
	tp.mu.Lock()
	next, at = tp.nextLook, tp.at
	tp.mu.Unlock()
	if next.Sub(at) != againOnline {
		t.Errorf("on a network that wanted one, the next look in %v", next.Sub(at))
	}
}

// A network Home Assistant reaches the device over lets it on, whatever the look says.
func TestHomeConnectedIsNoSignIn(t *testing.T) {
	tp := newTestPortal()
	tp.mu.Lock()
	tp.homeUp = true
	tp.mu.Unlock()
	tp.answer(signIn)
	tp.after(0)
	tp.after(settle)
	tp.after(againQuiet)
	if tp.State().Detected || tp.StartFromScreen() {
		t.Error("a network with Home Assistant connected was taken for a sign-in")
	}
	if tp.f.checks != 0 {
		t.Errorf("%d looks made with Home Assistant connected", tp.f.checks)
	}
	tp.mu.Lock()
	tp.homeUp = false
	tp.mu.Unlock()
	tp.after(againQuiet)
	if !tp.State().Detected {
		t.Error("not looked at again once Home Assistant was away")
	}
}

// Home Assistant still seeming connected right after a move to a network that wants a sign-in (its
// connection over the last network not yet found dead) puts the look off by seconds, not an hour.
func TestHomeJustAfterAMoveLooksSoon(t *testing.T) {
	tp := newTestPortal()
	tp.mu.Lock()
	tp.homeUp = true
	tp.net = link{network: "Guest", address: "10.0.0.101"}
	tp.mu.Unlock()
	tp.answer(signIn)
	tp.after(0)      // the move
	tp.after(settle) // Home Assistant still seems up: no look
	if tp.f.checks != 0 || tp.State().Detected {
		t.Fatalf("looked with Home Assistant connected (%d looks)", tp.f.checks)
	}
	for i := 0; i < 3; i++ { // 45 s more of it
		tp.after(homeAgain)
	}
	tp.mu.Lock()
	tp.homeUp = false // its connection is found dead
	tp.mu.Unlock()
	tp.after(homeAgain)
	if !tp.State().Detected {
		t.Fatal("the sign-in was not found within a minute of Home Assistant going")
	}
}

// A sign-in page learned on one network is not let through on the next.
func TestSignInHostForgottenOnAnotherNetwork(t *testing.T) {
	tp := newTestPortal()
	tp.mu.Lock()
	tp.host = "192.0.2.30"
	tp.mu.Unlock()
	tp.detected(t)
	tp.mu.Lock()
	tp.host = ""
	tp.net = link{network: "Another Inn", address: "198.51.100.7"}
	tp.mu.Unlock()
	tp.after(tick)
	tp.after(settle)
	pl, err := tp.plan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(pl.signIn) != 0 {
		t.Errorf("the last network's sign-in page let through: %v", pl.signIn)
	}
}

// The Show 8 2nd gen's radio: no ap0 from the start and one channel for both. The hotspot makes ap0 with
// an address of its own, shares the link's 5 GHz channel, and takes ap0 away again on the way down.
func TestOneChannelRadio(t *testing.T) {
	tp := newTestPortal()
	tp.f.noAP = true
	tp.f.iwList = "Wiphy phy0\n\tSupported interface modes:\n\t\t * IBSS\n\t\t * managed\n\t\t * AP\n\t\t * monitor\n" +
		"\tvalid interface combinations:\n\t\t * #{ IBSS } <= 1, #{ managed, AP, P2P-client, P2P-GO } <= 16,\n" +
		"\t\t   total <= 16, #channels <= 1, STA/AP BI must match\n"
	tp.detected(t)
	if !tp.State().Capable {
		t.Fatal("a radio that can make ap0 was not offered the hotspot")
	}
	pl, err := tp.plan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !pl.makeAP || pl.apMAC == "" || pl.apMAC == tp.mac() || pl.channel != 36 || !pl.band5 ||
		!strings.Contains(pl.hostapdConfig(), "hw_mode=a\nchannel=36\n") {
		t.Fatalf("plan %+v", pl)
	}
	s, err := openSession(context.Background(), tp.f, pl)
	if err != nil {
		t.Fatal(err)
	}
	s.teardown()
	cmds := tp.f.commands()
	for _, c := range []string{"iw dev wlan0 interface add ap0 type __ap", "ip link set ap0 address " + pl.apMAC, "iw dev ap0 del"} {
		if !slices.Contains(cmds, c) {
			t.Errorf("not run: %s", c)
		}
	}
	left(t, tp.f)
}

// An ap0 the session made that will not go away keeps its mark, so the next start's cleanup tries again
// rather than taking it for the driver's own.
func TestMadeAPThatStays(t *testing.T) {
	f := newFakeHost()
	f.failCmd = "iw dev ap0 del"
	pl := testPlan()
	pl.makeAP, pl.apMAC = true, "02:00:00:00:00:02"
	s, err := openSession(context.Background(), f, pl)
	if err != nil {
		t.Fatal(err)
	}
	s.teardown()
	if _, err := f.read(madeAP); err != nil {
		t.Error("the mark went with ap0 still there")
	}
	f.failCmd = ""
	cleanup(f, defaultAP)
	if _, err := f.read(madeAP); err == nil {
		t.Error("cleanup left the mark after ap0 went")
	}
}

// On MT7668 boards with RegP2pIfAtProbe 0 in effect (wifi.cfg and wifi-ap.sh present, ap0 absent),
// the portal still reports capable, runs wifi-ap.sh with a generous timeout before planning/hostapd,
// keeps the detected sign-in state across the ~30 s link drop and new address, and never adds ap0
// with iw.
func TestWifiAPHelperBeforeStart(t *testing.T) {
	tp := newTestPortal()
	tp.f.noAP = true
	tp.f.files[wifiAPScript] = nil
	tp.f.files[wifiCfgFile] = []byte("RegP2pIfAtProbe 0\n")
	var heldDuringHelper bool
	tp.f.onWifiAP = func() {
		tp.f.mu.Lock()
		heldDuringHelper = tp.f.held
		tp.f.mu.Unlock()
		tp.mu.Lock()
		tp.at = tp.at.Add(30 * time.Second)
		tp.net = link{network: "Example Inn", address: "192.0.2.99"}
		tp.mu.Unlock()
	}
	tp.detected(t)
	if !tp.State().Capable {
		t.Fatal("MT7668 with P2P-off override and wifi-ap.sh was not offered the hotspot")
	}
	if !tp.StartFromScreen() {
		t.Fatal("the press did not start it")
	}
	tp.after(0)
	if !heldDuringHelper {
		t.Error("the Wi-Fi keeper's flag was not held while wifi-ap.sh ran")
	}
	if tp.f.wifiAPDeadline < 60*time.Second {
		t.Errorf("wifi-ap.sh deadline = %v, want at least 60s", tp.f.wifiAPDeadline)
	}
	st := tp.State()
	if st.Hotspot.Phase != Running || !st.Detected || st.Episode != 1 {
		t.Fatalf("after reload start: %+v", st)
	}
	tp.mu.Lock()
	wantUntil := tp.at.Add(lifetime)
	tp.mu.Unlock()
	if !st.Hotspot.Until.Equal(wantUntil) {
		t.Errorf("Until = %v, want %v (full lifetime after reload)", st.Hotspot.Until, wantUntil)
	}
	cmds := tp.f.commands()
	helperAt := slices.Index(cmds, wifiAPScript)
	hostapdAt := -1
	for i, c := range cmds {
		if strings.HasPrefix(c, "start hostapd") {
			hostapdAt = i
			break
		}
	}
	if helperAt < 0 || hostapdAt < 0 || helperAt > hostapdAt {
		t.Fatalf("wifi-ap.sh did not run before hostapd:\n%s", strings.Join(cmds, "\n"))
	}
	for _, c := range cmds {
		if strings.Contains(c, "interface add") {
			t.Errorf("tried to add ap0 with iw on MT7668: %s", c)
		}
	}
	// A transient unknown verdict right after the reload must neither cancel nor mark online.
	tp.answer(unknown)
	tp.after(tick)
	if st := tp.State(); st.Hotspot.Phase != Running || !st.Detected {
		t.Errorf("transient unknown after reload disrupted session: %+v", st)
	}
	tp.Cancel()
	tp.after(0)
	left(t, tp.f)
	// Detection survives the reload's new IP address once the hotspot stops.
	tp.after(tick)
	if st := tp.State(); !st.Detected || st.Episode != 1 {
		t.Errorf("detected state lost after reload and cancel: %+v", st)
	}
}

// When wifi-ap.sh fails, or exits 0 without ap0 appearing, the hotspot fails cleanly, releases the
// keeper flag, never starts hostapd or iw interface add, and takes the button back for this boot.
// When the P2P-off override is present without wifi-ap.sh, the hotspot is not offered at all.
func TestWifiAPHelperFailures(t *testing.T) {
	for _, c := range []struct {
		name     string
		fail     bool
		noCreate bool
	}{
		{name: "helper fails", fail: true},
		{name: "ap0 still missing", noCreate: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			tp := newTestPortal()
			tp.f.noAP = true
			tp.f.files[wifiAPScript] = nil
			tp.f.files[wifiCfgFile] = []byte("RegP2pIfAtProbe 0\n")
			if c.fail {
				tp.f.failCmd = wifiAPScript
			}
			tp.f.wifiAPNoCreate = c.noCreate
			tp.detected(t)
			if !tp.StartFromScreen() {
				t.Fatal("not started")
			}
			tp.after(0)
			st := tp.State()
			if st.Hotspot.Phase != Failed || st.Capable || !st.Detected {
				t.Errorf("after failure: %+v", st)
			}
			if tp.f.held {
				t.Error("the Wi-Fi keeper's flag was left held after failure")
			}
			for _, cmd := range tp.f.commands() {
				if strings.HasPrefix(cmd, "start hostapd") || strings.Contains(cmd, "interface add") {
					t.Errorf("should not have run after helper failure: %s", cmd)
				}
			}
			if tp.StartFromScreen() {
				t.Error("started again after failing")
			}
		})
	}

	// Override active without wifi-ap.sh: never fall back to iw interface add ap0 even if iw lists AP.
	tp := newTestPortal()
	tp.f.noAP = true
	tp.f.files[wifiCfgFile] = []byte("RegP2pIfAtProbe 0\n")
	tp.f.iwList = "Wiphy phy0\n\tSupported interface modes:\n\t\t * managed\n\t\t * AP\n"
	tp.detected(t)
	if tp.State().Capable || tp.StartFromScreen() {
		t.Error("offered hotspot with wifi.cfg override but no wifi-ap.sh")
	}
}

// When ap0 already exists, wifi-ap.sh is not run even if the helper and wifi.cfg are present.
func TestWifiAPNotRunWhenAPExists(t *testing.T) {
	tp := newTestPortal()
	tp.f.files[wifiAPScript] = nil
	tp.f.files[wifiCfgFile] = []byte("RegP2pIfAtProbe 0\n")
	tp.detected(t)
	if !tp.StartFromScreen() {
		t.Fatal("not started")
	}
	tp.after(0)
	if tp.State().Hotspot.Phase != Running {
		t.Fatalf("hotspot not running: %+v", tp.State().Hotspot)
	}
	if slices.Contains(tp.f.commands(), wifiAPScript) {
		t.Errorf("wifi-ap.sh ran even though ap0 already existed:\n%s", strings.Join(tp.f.commands(), "\n"))
	}
	tp.Cancel()
	tp.after(0)
	left(t, tp.f)
}
