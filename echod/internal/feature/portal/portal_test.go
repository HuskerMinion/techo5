package portal

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

// testPlan is a made-up hotspot.
func testPlan() plan {
	_, sub, _ := net.ParseCIDR("10.213.47.0/24")
	return plan{ap: defaultAP, ssid: "TECHO5-AB12", password: "abcdefghjkmn", channel: 6, subnet: sub, wan: "wlan0",
		upstream: []string{"192.0.2.53"}, wanGateway: "192.0.2.1", lan: []string{"192.0.2.0/24"},
		signIn: []signInDest{{"192.0.2.30", []int{80, 443}}}, signInHost: "192.0.2.30", signInPort: 80, dnsUser: "techo5-dns", dnsGroup: "inet", route: true}
}

// The look's four answers: a 204 is online; a redirect and a page are a sign-in, the redirect not
// followed; no answer in time is nothing concluded. An empty 200 counts as the 204, as phones count it.
func TestLookAtTheCheckURL(t *testing.T) {
	var followed bool
	var agent string
	mux := http.NewServeMux()
	mux.HandleFunc("/204", func(w http.ResponseWriter, r *http.Request) {
		agent = r.UserAgent()
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/redirect", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://portal.example.invalid/login", http.StatusFound)
	})
	mux.HandleFunc("/page", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Connection", "close")
		_, _ = w.Write([]byte("<html><body>Welcome to Example Inn. Accept the terms to get online.</body></html>"))
	})
	mux.HandleFunc("/empty", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("/login", func(w http.ResponseWriter, r *http.Request) { followed = true })
	mux.HandleFunc("/slow", func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
		w.WriteHeader(http.StatusNoContent)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	for path, want := range map[string]verdict{"/204": online, "/redirect": signIn, "/page": signIn, "/empty": online} {
		if got := newChecker(srv.URL + path)(context.Background()); got.v != want {
			t.Errorf("%s: %v, want %v", path, got.v, want)
		}
	}
	if followed {
		t.Error("the redirect was followed")
	}
	if got := newChecker(srv.URL + "/redirect")(context.Background()); got.host != "portal.example.invalid" {
		t.Errorf("the redirect's host: %q", got.host)
	}
	if !strings.HasPrefix(agent, "TECHO5/") {
		t.Errorf("the look named itself %q", agent)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if got := newChecker(srv.URL + "/slow")(ctx); got.v != unknown {
		t.Errorf("a look with no answer in time: %v, want unknown", got)
	}
	closed := httptest.NewServer(mux)
	url := closed.URL
	closed.Close()
	if got := newChecker(url + "/204")(context.Background()); got.v != unknown {
		t.Errorf("a look nobody answered: %v, want unknown", got)
	}
}

func TestJudge(t *testing.T) {
	for _, c := range []struct {
		status int
		body   int64
		want   verdict
	}{
		{204, 0, online}, {200, 0, online}, {200, 120, signIn}, {302, 0, signIn}, {301, 0, signIn},
		{307, 0, signIn}, {511, 40, signIn}, {403, 0, signIn},
	} {
		if got := judge(c.status, c.body); got != c.want {
			t.Errorf("judge(%d, %d) = %v, want %v", c.status, c.body, got, c.want)
		}
	}
}

// hostapd's config: WPA2 with the password, 2.4 GHz, phones kept apart.
func TestHostapdConfig(t *testing.T) {
	want := `# The sign-in hotspot (echod feature/portal). Removed when it stops.
interface=ap0
driver=nl80211
ssid=TECHO5-AB12
hw_mode=g
channel=6
wmm_enabled=1
auth_algs=1
ignore_broadcast_ssid=0
wpa=2
wpa_key_mgmt=WPA-PSK
rsn_pairwise=CCMP
wpa_passphrase=abcdefghjkmn
max_num_sta=2
ap_isolate=1
logger_syslog=0
`
	if got := testPlan().hostapdConfig(); got != want {
		t.Errorf("hostapd config:\n%s\nwant:\n%s", got, want)
	}
}

// dnsmasq's line: the hotspot only, leases in /run, upstream named, nothing logged, no file read.
func TestDnsmasqArgs(t *testing.T) {
	want := []string{
		"--keep-in-foreground", "--conf-file=/run/techo5/portal/dnsmasq.conf", "--user=techo5-dns", "--group=inet",
		"--interface=ap0", "--except-interface=lo", "--bind-interfaces", "--listen-address=10.213.47.1",
		"--no-resolv", "--no-hosts", "--no-poll", "--server=192.0.2.53",
		"--domain-needed", "--bogus-priv",
		"--dhcp-range=10.213.47.10,10.213.47.60,255.255.255.0,15m", "--dhcp-lease-max=16",
		"--dhcp-option=option:router,10.213.47.1", "--dhcp-option=option:dns-server,10.213.47.1",
		"--dhcp-authoritative", "--dhcp-leasefile=/run/techo5/portal/leases",
		"--pid-file=/run/techo5/portal/dnsmasq.pid", "--quiet-dhcp", "--log-facility=-",
	}
	got := testPlan().dnsmasqArgs()
	if !slices.Equal(got, want) {
		t.Errorf("dnsmasq args:\n%q\nwant:\n%q", got, want)
	}
	for _, a := range got {
		if strings.Contains(a, "log-queries") || strings.Contains(a, "log-dhcp") {
			t.Errorf("dnsmasq logs: %s", a)
		}
	}
}

func lines(rules [][]string) []string {
	var out []string
	for _, r := range rules {
		out = append(out, strings.Join(r, " "))
	}
	return out
}

// The fence, to the letter.
func TestFirewallRules(t *testing.T) {
	want := []string{
		"iptables-legacy -w -N TECHO5-AP-IN",
		"iptables-legacy -w -A TECHO5-AP-IN -p udp --sport 68 --dport 67 -d 255.255.255.255 -j ACCEPT",
		"iptables-legacy -w -A TECHO5-AP-IN -p udp --sport 68 --dport 67 -d 10.213.47.1 -j ACCEPT",
		"iptables-legacy -w -A TECHO5-AP-IN -p udp --dport 53 -d 10.213.47.1 -j ACCEPT",
		"iptables-legacy -w -A TECHO5-AP-IN -p tcp --dport 53 -d 10.213.47.1 -j ACCEPT",
		"iptables-legacy -w -A TECHO5-AP-IN -j DROP",
		"iptables-legacy -w -I INPUT 1 -i ap0 -j TECHO5-AP-IN",
		"iptables-legacy -w -N TECHO5-AP-ADDR",
		"iptables-legacy -w -A TECHO5-AP-ADDR -d 10.213.47.1 -j DROP",
		"iptables-legacy -w -I INPUT 1 ! -i ap0 -j TECHO5-AP-ADDR",
		"iptables-legacy -w -N TECHO5-AP-FWD",
		"iptables-legacy -w -A TECHO5-AP-FWD -i ap0 -o wlan0 -s 10.213.47.0/24 -j ACCEPT",
		"iptables-legacy -w -A TECHO5-AP-FWD -i wlan0 -o ap0 -d 10.213.47.0/24 -m state --state ESTABLISHED,RELATED -j ACCEPT",
		"iptables-legacy -w -A TECHO5-AP-FWD -j DROP",
		"iptables-legacy -w -I FORWARD 1 -j TECHO5-AP-FWD",
		"iptables-legacy -w -t mangle -N TECHO5-AP-DST",
		"iptables-legacy -w -t mangle -A TECHO5-AP-DST -d 192.0.2.1 -j ACCEPT",
		"iptables-legacy -w -t mangle -A TECHO5-AP-DST -d 192.0.2.30 -p tcp --dport 80 -j ACCEPT",
		"iptables-legacy -w -t mangle -A TECHO5-AP-DST -d 192.0.2.30 -p tcp --dport 443 -j ACCEPT",
		"iptables-legacy -w -t mangle -A TECHO5-AP-DST -d 192.0.2.0/24 -j DROP",
		"iptables-legacy -w -t mangle -A TECHO5-AP-DST -d 10.0.0.0/8 -j DROP",
		"iptables-legacy -w -t mangle -A TECHO5-AP-DST -d 172.16.0.0/12 -j DROP",
		"iptables-legacy -w -t mangle -A TECHO5-AP-DST -d 192.168.0.0/16 -j DROP",
		"iptables-legacy -w -t mangle -A TECHO5-AP-DST -d 169.254.0.0/16 -j DROP",
		"iptables-legacy -w -t mangle -A TECHO5-AP-DST -j ACCEPT",
		"iptables-legacy -w -t mangle -N TECHO5-AP-GUARD",
		"iptables-legacy -w -t mangle -A TECHO5-AP-GUARD -i ap0 -o wlan0 -s 10.213.47.0/24 -j TECHO5-AP-DST",
		"iptables-legacy -w -t mangle -A TECHO5-AP-GUARD -i wlan0 -o ap0 -d 10.213.47.0/24 -m state --state ESTABLISHED,RELATED -j RETURN",
		"iptables-legacy -w -t mangle -A TECHO5-AP-GUARD -j DROP",
		"iptables-legacy -w -t mangle -I FORWARD 1 -j TECHO5-AP-GUARD",
		"iptables-legacy -w -t nat -N TECHO5-AP-NAT",
		"iptables-legacy -w -t nat -A TECHO5-AP-NAT -s 10.213.47.0/24 -o wlan0 -j MASQUERADE",
		"iptables-legacy -w -t nat -I POSTROUTING 1 -j TECHO5-AP-NAT",
		"ip6tables-legacy -w -N TECHO5-AP-IN",
		"ip6tables-legacy -w -A TECHO5-AP-IN -j DROP",
		"ip6tables-legacy -w -I INPUT 1 -i ap0 -j TECHO5-AP-IN",
		"ip6tables-legacy -w -N TECHO5-AP-FWD",
		"ip6tables-legacy -w -A TECHO5-AP-FWD -j DROP",
		"ip6tables-legacy -w -I FORWARD 1 -i ap0 -j TECHO5-AP-FWD",
		"ip6tables-legacy -w -I FORWARD 1 -o ap0 -j TECHO5-AP-FWD",
	}
	got := lines(testPlan().firewall())
	if !slices.Equal(got, want) {
		t.Errorf("rules:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// What the rules let through, read off them as a whole: in from ap0 only DHCP and DNS; forwarded only
// out the Wi-Fi link, and there only to the gateway, the sign-in page and what is
// neither the link's own subnet nor another private network; into ap0 only replies; nothing naming the
// tailnet's interfaces, and the tailnet's range not dropped by address (hotels number guests in it).
func TestFirewallLetsThroughOnlyThis(t *testing.T) {
	rules := lines(testPlan().firewall())
	for _, r := range rules {
		if strings.Contains(r, "tailscale0") || strings.Contains(r, "netbird0") || strings.Contains(r, tailnet) {
			t.Errorf("a rule names the tailnet: %s", r)
		}
		passes := strings.HasSuffix(r, "-j ACCEPT") || strings.HasSuffix(r, "-j RETURN") || strings.HasSuffix(r, "-j "+chainDst)
		switch {
		case !passes:
		case strings.Contains(r, " "+chainIn+" "):
			if !strings.Contains(r, "--dport 67") && !strings.Contains(r, "--dport 53") {
				t.Errorf("INPUT from the hotspot lets in more than DHCP and DNS: %s", r)
			}
			if !strings.Contains(r, "-d 10.213.47.1") && !strings.Contains(r, "-d 255.255.255.255") {
				t.Errorf("INPUT from the hotspot lets in to another address: %s", r)
			}
		case strings.Contains(r, " "+chainDst+" -d "):
			d := strings.Fields(r)[7]
			if !slices.Contains([]string{"192.0.2.1", "192.0.2.30"}, d) {
				t.Errorf("a destination on the link's side let through: %s", r)
			}
			if d != "192.0.2.1" && !strings.Contains(r, " -p tcp --dport ") {
				t.Errorf("the sign-in page let through on every port: %s", r)
			}
		case strings.HasSuffix(r, " "+chainDst+" -j ACCEPT"):
			// The internet: last, after every drop.
			last := slices.Index(rules, r)
			for _, d := range append([]string{"192.0.2.0/24"}, privateNets...) {
				drop := "iptables-legacy -w -t mangle -A " + chainDst + " -d " + d + " -j DROP"
				if i := slices.Index(rules, drop); i < 0 || i > last {
					t.Errorf("not dropped before the internet: %s", d)
				}
			}
		case strings.Contains(r, "-i ap0"):
			if !strings.Contains(r, "-o wlan0") {
				t.Errorf("forwarding from the hotspot goes elsewhere than the Wi-Fi link: %s", r)
			}
		case strings.Contains(r, "-o ap0"):
			if !strings.Contains(r, "--state ESTABLISHED,RELATED") {
				t.Errorf("forwarding into the hotspot takes more than replies: %s", r)
			}
		default:
			t.Errorf("a rule lets through what is not the hotspot's: %s", r)
		}
	}
}

// Without routing (a hotspot that only leads to the device), nothing is forwarded and nothing masqueraded.
func TestFirewallWithoutRouting(t *testing.T) {
	pl := testPlan()
	pl.route = false
	for _, r := range lines(pl.firewall()) {
		if strings.Contains(r, "FWD -i") || strings.Contains(r, "GUARD -i") || strings.Contains(r, "MASQUERADE") || strings.Contains(r, chainDst) {
			t.Errorf("forwarded without routing: %s", r)
		}
	}
}

// Every jump the rules put in, and every chain they make, is taken out again by unfirewall.
func TestUnfirewallUndoesEveryRule(t *testing.T) {
	undo := strings.Join(lines(unfirewall(defaultAP, false)), "\n")
	for _, r := range testPlan().firewall() {
		s := strings.Join(r, " ")
		switch {
		case slices.Contains(r, "-I"):
			d := strings.Replace(s, " -I ", " -D ", 1)
			d = strings.Replace(d, " 1 ", " ", 1)
			if !strings.Contains(undo, d) {
				t.Errorf("not taken out: %s (looked for %s)", s, d)
			}
		case slices.Contains(r, "-N"):
			table := "filter"
			if i := slices.Index(r, "-t"); i >= 0 {
				table = r[i+1]
			}
			name := r[len(r)-1]
			for _, op := range []string{"-F", "-X"} {
				want := r[0] + " -w -t " + table + " " + op + " " + name
				if !strings.Contains(undo, want) {
					t.Errorf("not removed: %s", want)
				}
			}
		}
	}
}

// The jumps on top of their chains, ip6's two in either order; under another, not.
func TestOnTop(t *testing.T) {
	if !onTop("-P FORWARD ACCEPT\n-A FORWARD -j TECHO5-AP-FWD\n-A FORWARD -j ts-forward\n", "FORWARD", []string{"-j TECHO5-AP-FWD"}) {
		t.Error("ours on top read as not")
	}
	if onTop("-P FORWARD ACCEPT\n-A FORWARD -j ts-forward\n-A FORWARD -j TECHO5-AP-FWD\n", "FORWARD", []string{"-j TECHO5-AP-FWD"}) {
		t.Error("another on top read as ours")
	}
	two := []string{"-o ap0 -j TECHO5-AP-FWD", "-i ap0 -j TECHO5-AP-FWD"}
	if !onTop("-A FORWARD -i ap0 -j TECHO5-AP-FWD\n-A FORWARD -o ap0 -j TECHO5-AP-FWD\n-A FORWARD -j x\n", "FORWARD", two) {
		t.Error("the two, the other way round, read as not on top")
	}
	if onTop("-A FORWARD -i ap0 -j TECHO5-AP-FWD\n-A FORWARD -j x\n-A FORWARD -o ap0 -j TECHO5-AP-FWD\n", "FORWARD", two) {
		t.Error("one of two under another read as on top")
	}
	if onTop("-P INPUT ACCEPT\n", "INPUT", []string{"-i ap0 -j TECHO5-AP-IN"}) {
		t.Error("none read as on top")
	}
}

// The subnet overlaps neither the network the device is on, its routes, nor the tailnet.
func TestPickSubnet(t *testing.T) {
	cidr := func(s string) *net.IPNet { _, n, _ := net.ParseCIDR(s); return n }
	got, err := pickSubnet([]*net.IPNet{cidr("192.168.1.0/24")})
	if err != nil || got.String() != candidates[0] {
		t.Fatalf("pickSubnet = %v, %v", got, err)
	}
	got, _ = pickSubnet([]*net.IPNet{cidr("10.0.0.0/8")})
	if got.String() != "172.30.213.0/24" {
		t.Errorf("a network in 10/8: %v", got)
	}
	got, _ = pickSubnet([]*net.IPNet{cidr("10.0.0.0/8"), cidr("172.16.0.0/12")})
	if got.String() != "192.168.213.0/24" {
		t.Errorf("10/8 and 172.16/12: %v", got)
	}
	if _, err := pickSubnet([]*net.IPNet{cidr("0.0.0.0/0")}); err == nil {
		t.Error("everything taken gave a subnet")
	}
	_, tn, _ := net.ParseCIDR(tailnet)
	for _, c := range candidates {
		_, n, _ := net.ParseCIDR(c)
		if tn.Contains(n.IP) {
			t.Errorf("a candidate in the tailnet: %s", c)
		}
	}
}

func TestRoutes(t *testing.T) {
	got := routes("default via 192.0.2.1 dev wlan0\n192.0.2.0/24 dev wlan0 proto kernel scope link src 192.0.2.40\n" +
		"100.64.0.10 dev tailscale0 table 52\nlocal 192.0.2.40 dev wlan0 table local proto kernel scope host\n" +
		"broadcast 192.0.2.255 dev wlan0 table local\nunreachable 198.51.100.0/24\n")
	var s []string
	for _, n := range got {
		s = append(s, n.String())
	}
	want := []string{"192.0.2.0/24", "100.64.0.10/32", "192.0.2.40/32", "192.0.2.255/32", "198.51.100.0/24"}
	if !slices.Equal(s, want) {
		t.Errorf("routes = %v, want %v", s, want)
	}
}

// Only 2.4 GHz channels 1 to 11: the link's own when it is on one, 6 otherwise.
func TestChannel(t *testing.T) {
	for freq, want := range map[int]int{2412: 1, 2437: 6, 2462: 11, 2467: 6, 2472: 6, 2484: 6, 5180: 6, 5745: 6, 0: 6} {
		if got := channelFor(freq); got != want {
			t.Errorf("channelFor(%d) = %d, want %d", freq, got, want)
		}
	}
	if got := linkFreq("Connected to 02:00:00:00:00:01 (on wlan0)\n\tSSID: Example Inn\n\tfreq: 2437.0\n"); got != 2437 {
		t.Errorf("linkFreq = %d", got)
	}
	if got := linkFreq("Not connected.\n"); got != 0 {
		t.Errorf("linkFreq with no link = %d", got)
	}
}

func TestNameServers(t *testing.T) {
	got := nameServers("nameserver 127.0.0.1\nnameserver 100.64.0.53\nnameserver 192.0.2.53\nnameserver 2001:db8::1\n", "192.0.2.1")
	if !slices.Equal(got, []string{"100.64.0.53", "192.0.2.53"}) {
		t.Errorf("nameServers = %v", got)
	}
	got = nameServers("nameserver 127.0.0.1\n", "192.0.2.1")
	if !slices.Equal(got, []string{"192.0.2.1"}) {
		t.Errorf("the gateway as the fallback: %v", got)
	}
	if got := nameServers("", ""); got != nil {
		t.Errorf("none: %v", got)
	}
	if !throughLink("192.0.2.53 via 192.0.2.1 dev wlan0 src 192.0.2.40 uid 0\n    cache\n", "wlan0") {
		t.Error("a server out the link read as not")
	}
	if throughLink("100.100.100.100 dev tailscale0 table 52 src 100.64.0.10\n", "wlan0") {
		t.Error("a server over the tailnet read as out the link")
	}
	if got := defaultGateway("default via 100.64.0.1 dev tailscale0\ndefault via 192.0.2.1 dev wlan0 metric 302\n", "wlan0"); got != "192.0.2.1" {
		t.Errorf("defaultGateway = %q", got)
	}
	if id, err := lookupID("root:x:0:0::/root:/bin/sh\ninet:x:3003:avahi\n", "inet"); err != nil || id != 3003 {
		t.Errorf("lookupID = %d, %v", id, err)
	}
	if _, err := lookupID("root:x:0:0::/root:/bin/sh\n", "techo5-dns"); err == nil {
		t.Error("a user not there was found")
	}
}

func TestSSID(t *testing.T) {
	if got := ssidFor("02:00:00:aa:bc:12"); got != "TECHO5-BC12" {
		t.Errorf("ssidFor = %q", got)
	}
	if got := ssidFor(""); got != "TECHO5" {
		t.Errorf("no address: %q", got)
	}
}

// The password: long enough, only the characters meant, and new every time.
func TestPassword(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 200; i++ {
		pw, err := newPassword()
		if err != nil {
			t.Fatal(err)
		}
		if len(pw) < 12 {
			t.Fatalf("%q is shorter than 12", pw)
		}
		for _, c := range pw {
			if !strings.ContainsRune(passwordChars, c) || strings.ContainsRune("il1oO0I", c) {
				t.Fatalf("%q has %q", pw, c)
			}
		}
		if seen[pw] {
			t.Fatalf("%q came twice", pw)
		}
		seen[pw] = true
	}
}

func TestJoinCode(t *testing.T) {
	if got := joinCode("TECHO5-AB12", "abcdefghjkmn"); got != "WIFI:T:WPA;S:TECHO5-AB12;P:abcdefghjkmn;;" {
		t.Errorf("joinCode = %q", got)
	}
	if got := joinCode(`a;b`, `c:d`); got != `WIFI:T:WPA;S:a\;b;P:c\:d;;` {
		t.Errorf("escaped: %q", got)
	}
}

// A name server is not let through by being one: the phones ask the hotspot's own. One that is also the
// gateway is let through as that, on every port; the sign-in page on its ports only, and once.
func TestNameServersNotAllowedAsSuch(t *testing.T) {
	pl := testPlan()
	pl.upstream = []string{"192.0.2.53", "192.0.2.1"}
	pl.signIn = append(pl.signIn, signInDest{"192.0.2.1", []int{80}}, signInDest{"192.0.2.30", []int{443}})
	want := []string{"-d 192.0.2.1 -j ACCEPT", "-d 192.0.2.30 -p tcp --dport 80 -j ACCEPT",
		"-d 192.0.2.30 -p tcp --dport 443 -j ACCEPT"}
	if got := lines(pl.allowed()); !slices.Equal(got, want) {
		t.Errorf("allowed = %q", got)
	}
}

func TestRuleNumbers(t *testing.T) {
	l := "-P INPUT ACCEPT\n-A INPUT -i ap0 -j TECHO5-AP-IN\n-A INPUT -j ts-input\n-A INPUT -i ap0 -j TECHO5-AP-IN\n"
	if got := ruleNumbers(l, "INPUT", "-i ap0 -j TECHO5-AP-IN"); !slices.Equal(got, []int{1, 3}) {
		t.Errorf("ruleNumbers = %v", got)
	}
}

// A radio of one channel shares the link's: 2.4 GHz 1 to 11, or 5 GHz outside the radar channels; any
// other is no hotspot. A radio of two keeps to channelFor.
func TestChannelOn(t *testing.T) {
	type want struct {
		ch    int
		band5 bool
		ok    bool
	}
	for freq, w := range map[int]want{2437: {6, false, true}, 2472: {0, false, false}, 5180: {36, true, true},
		5240: {48, true, true}, 5260: {0, false, false}, 5500: {0, false, false}, 5745: {149, true, true},
		5825: {165, true, true}, 0: {0, false, false}} {
		ch, b, ok := channelOn(freq, true)
		if ch != w.ch || b != w.band5 || ok != w.ok {
			t.Errorf("channelOn(%d, one) = %d %v %v, want %+v", freq, ch, b, ok, w)
		}
	}
	if ch, b, ok := channelOn(5180, false); ch != defaultChannel || b || !ok {
		t.Errorf("channelOn(5180, two) = %d %v %v", ch, b, ok)
	}
	if ap, one := radioOf("\tSupported interface modes:\n\t\t * managed\n\t\t * monitor\n\tBand 1:\n\t\t * AP\n"); ap || one {
		t.Errorf("radioOf took an AP outside the modes: %v %v", ap, one)
	}
	if got := apMACFor("ac:cc:fc:00:00:01"); got != "ae:cc:fc:00:00:01" {
		t.Errorf("apMACFor = %s", got)
	}
	if got := apMACFor("02:00:00:00:00:01"); got != "02:00:00:00:00:00" {
		t.Errorf("apMACFor of a local address = %s", got)
	}
}
