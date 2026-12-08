package portal

import (
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"net"
	"slices"
	"strconv"
	"strings"
)

// What one hotspot is set up with, and everything written or run for it, as plain values: the tests
// read these back to the letter.

const (
	// defaultAP is the access point the Wi-Fi driver keeps beside wlan0, where the hotspot runs unless
	// the device says otherwise (apWay). A Show's MT7668 makes it from the start, on a phy that takes two
	// interfaces on two channels at once (iw list: "#{ managed, AP, P2P-client, P2P-GO } <= 2, total <=
	// 2, #channels <= 2").
	defaultAP = "ap0"

	// p2pAP is the Echo Dot 2nd gen's (and the Echo 2nd gen's) access point: the MT8163's p2p0, which its
	// driver registers beside wlan0 once wmtWifi is told S (station and P2P), as Fire OS does, and which
	// wpa_supplicant runs as an access point (mode=2).
	p2pAP = "p2p0"

	// wmtWifi is the MT8163's Wi-Fi control node: S on it registers p2p0 and leaves wlan0 associated.
	// Written once a boot at most: the driver is not to be told one mode and then another.
	wmtWifi = "/dev/wmtWifi"

	// runDir holds all the hotspot writes: its config, the pid files and the leases. /run, so it is
	// never on the flash and a restart starts without it.
	runDir = "/run/techo5/portal"

	hostapdConf = runDir + "/hostapd.conf"
	// dnsmasqConf is the file dnsmasq is told to read in place of its own /etc/dnsmasq.conf: empty, so
	// everything it does is on its command line. Not /dev/null, which on a Dot not yet updated past its
	// boot image's fault is a plain file anybody's program may have written into.
	dnsmasqConf = runDir + "/dnsmasq.conf"
	hostapdPid  = runDir + "/hostapd.pid"
	dnsmasqPid  = runDir + "/dnsmasq.pid"
	leaseFile   = runDir + "/leases"
	// The access point's wpa_supplicant, where it is one (apWay.supplicant): its configuration, which
	// holds the password and so is root's alone, its pid file and its control socket's folder, root's
	// alone too.
	apSupConf = runDir + "/ap-supplicant.conf"
	apSupPid  = runDir + "/ap-supplicant.pid"
	apSupCtrl = runDir + "/ap-supplicant"
	// forwardWas is what ip_forward was before the hotspot turned it on, kept so that a daemon that
	// died during a session can still put it back (cleanup).
	forwardWas = runDir + "/ip_forward"

	ipForward = "/proc/sys/net/ipv4/ip_forward"

	// tailnet is the range Tailscale and NetBird number their peers in. The hotspot never uses it, so a
	// phone's address cannot be mistaken for a peer's, or a peer's for something on the hotspot.
	tailnet = "100.64.0.0/10"

	// defaultChannel is where the hotspot goes when the Wi-Fi link is on 5 GHz: the world regulatory
	// domain the radio runs on lets an access point send on 2.4 GHz only (5 GHz is NO-IR for one).
	defaultChannel = 6

	// madeAP marks an ap0 the session made itself (a radio that has none from the start, as the Show 8
	// 2nd gen's MT7663), so the teardown, or the cleanup after a daemon that died, takes it away again.
	madeAP = runDir + "/made-ap0"

	// wifiCfgFile is the RegP2pIfAtProbe 0 copy of wifi.cfg that boot.sh bind-mounts over
	// /vendor/firmware/wifi.cfg on MT7668 boards so nearby Apple devices' AirDrop/AWDL frames do not
	// flood p2p0 (#917). While it is in place the driver creates no ap0 until wifiAPScript reloads it.
	wifiCfgFile = "/run/techo5/wifi.cfg"

	// wifiAPScript reloads mt76x8_wlan with RegP2pIfAtProbe 1 so ap0 appears for the sign-in hotspot.
	wifiAPScript = "/etc/techo5/wifi-ap.sh"
)

// apWay is how a device opens its access point: on which interface, and whether by hostapd or by
// wpa_supplicant in access point mode.
type apWay struct {
	iface string
	// supplicant is wpa_supplicant (mode=2) in place of hostapd, on p2p0 after wmtWifi is told S: the
	// Echo Dot 2nd gen's way (here_dot.go), proven by hand, which needs no hostapd.
	supplicant bool
}

// plan is one hotspot's settings.
type plan struct {
	// ap is the interface the hotspot runs on (apWay.iface), and supplicant whether wpa_supplicant runs
	// it; wakeP2P is whether wmtWifi has to be told S first, for p2p0 to be there.
	ap         string
	supplicant bool
	wakeP2P    bool
	ssid       string
	password   string
	channel    int // 1 to 11, or the link's own 5 GHz channel on a radio of one channel (band5)
	band5      bool
	// makeAP is whether ap0 has to be made first, from the Wi-Fi link's phy, with apMAC as its address.
	makeAP   bool
	apMAC    string
	subnet   *net.IPNet // a /24 of its own
	wan      string     // the Wi-Fi link, wlan0
	upstream []string   // the name servers dnsmasq asks, the device's own
	// What the phones may reach on the Wi-Fi link's side (destinations): the link's gateway and the
	// sign-in page's addresses (at most maxSignIn), on their ports only; and what they may not: the
	// link's own subnets (lan), where the network's other devices are, and the other private ranges.
	// Beyond those, the internet.
	wanGateway string
	lan        []string
	signIn     []signInDest
	signInHost string // the name or address signIn is of
	signInPort int    // the port its address named, or its scheme's
	// dnsUser and dnsGroup are who dnsmasq runs as once it has its sockets: a user of its own that owns
	// nothing but the leases, in the inet group these kernels give a network socket only to.
	dnsUser, dnsGroup string
	// route is whether the hotspot's phones are routed out the Wi-Fi link, which signing in to a
	// network's page needs. Off, nothing is forwarded at all and ip_forward is left alone: a hotspot
	// that only leads to the device itself.
	route bool
}

// gateway is the hotspot's own address in its subnet: .1.
func (p plan) gateway() string {
	ip := p.subnet.IP.To4()
	return net.IPv4(ip[0], ip[1], ip[2], 1).String()
}

// host is the address n in the hotspot's subnet.
func (p plan) host(n byte) string {
	ip := p.subnet.IP.To4()
	return net.IPv4(ip[0], ip[1], ip[2], n).String()
}

// hostapdConfig is hostapd's configuration: WPA2 with the session's password, on a 2.4 GHz channel, two
// stations at most (and only the first phone given an address is let past the firewall: session.lockTo),
// phones kept from each other where the driver does it (ap_isolate), nothing to syslog, and no control
// socket, since nothing here talks to it. Management frame protection (ieee80211w) is left off: whether
// Amazon's driver takes it is not known, and a hotspot that does not start helps nobody.
func (p plan) hostapdConfig() string {
	return strings.Join([]string{
		"# The sign-in hotspot (echod feature/portal). Removed when it stops.",
		"interface=" + p.ap,
		"driver=nl80211",
		"ssid=" + p.ssid,
		"hw_mode=" + map[bool]string{false: "g", true: "a"}[p.band5],
		"channel=" + strconv.Itoa(p.channel),
		"wmm_enabled=1",
		"auth_algs=1",
		"ignore_broadcast_ssid=0",
		"wpa=2",
		"wpa_key_mgmt=WPA-PSK",
		"rsn_pairwise=CCMP",
		"wpa_passphrase=" + p.password,
		"max_num_sta=2",
		"ap_isolate=1",
		"logger_syslog=0",
		"",
	}, "\n")
}

// supplicantConfig is the access point's wpa_supplicant configuration, where wpa_supplicant runs it
// (apWay.supplicant): WPA2 with the session's password, on a 2.4 GHz channel, as hostapdConfig. Its
// control socket is in a folder of root's alone; ap_scan=2 starts the network as it stands, with no
// scan first; ap_isolate keeps the phones from each other where the driver does it (a Dot reads the
// password aloud, so another phone in the room may join). No station limit (the fence lets one phone
// past, lockRules). The file is root's alone (0600): it holds the password, which is never on a command line.
func (p plan) supplicantConfig() string {
	return strings.Join([]string{
		"# The sign-in hotspot (echod feature/portal). Removed when it stops.",
		"ctrl_interface=" + apSupCtrl,
		"ap_scan=2",
		"ap_isolate=1",
		"network={",
		"\tssid=\"" + p.ssid + "\"",
		"\tmode=2",
		"\tfrequency=" + strconv.Itoa(2407+5*p.channel),
		"\tkey_mgmt=WPA-PSK",
		"\tproto=RSN",
		"\tpairwise=CCMP",
		"\tgroup=CCMP",
		"\tpsk=\"" + p.password + "\"",
		"}",
		"",
	}, "\n")
}

// dnsmasqArgs is dnsmasq's command line: DHCP and DNS on the hotspot only, from the hotspot's address
// only, names asked of the device's own name servers, leases in /run, no file of its own read (only the
// session's empty dnsmasqConf), and nothing logged (not even DHCP, which would name the phones): what
// little it says of itself goes to its stderr, which the session reads and drops. It drops root for dnsUser once its
// sockets are open, keeping only the capabilities DHCP needs, which dnsmasq does by itself.
func (p plan) dnsmasqArgs() []string {
	gw := p.gateway()
	args := []string{
		"--keep-in-foreground",
		"--conf-file=" + dnsmasqConf,
		"--user=" + p.dnsUser, "--group=" + p.dnsGroup,
		"--interface=" + p.ap, "--except-interface=lo", "--bind-interfaces",
		"--listen-address=" + gw,
		"--no-resolv", "--no-hosts", "--no-poll",
	}
	for _, s := range p.upstream {
		args = append(args, "--server="+s)
	}
	return append(args,
		"--domain-needed", "--bogus-priv",
		"--dhcp-range="+p.host(10)+","+p.host(60)+",255.255.255.0,15m",
		"--dhcp-lease-max=16",
		"--dhcp-option=option:router,"+gw,
		"--dhcp-option=option:dns-server,"+gw,
		"--dhcp-authoritative",
		"--dhcp-leasefile="+leaseFile,
		"--pid-file="+dnsmasqPid,
		"--quiet-dhcp",
		"--log-facility=-",
	)
}

// The firewall's chains for the hotspot, made when it starts and taken away whole when it stops.
const (
	chainIn    = "TECHO5-AP-IN"    // INPUT from ap0: DHCP and DNS to the hotspot's address, nothing else
	chainFwd   = "TECHO5-AP-FWD"   // FORWARD: ap0 to the Wi-Fi link and the replies back, nothing else
	chainGuard = "TECHO5-AP-GUARD" // the same in mangle, before anything in filter can let more through
	chainDst   = "TECHO5-AP-DST"   // mangle: where on the Wi-Fi link's side a phone may go
	chainAddr  = "TECHO5-AP-ADDR"  // INPUT from elsewhere: nothing to the hotspot's own address
	chainNat   = "TECHO5-AP-NAT"   // the hotspot's subnet masqueraded out the Wi-Fi link

	ipt  = "iptables-legacy"
	ip6t = "ip6tables-legacy"
)

// privateNets are the ranges a phone may reach on the Wi-Fi link's side only as the sign-in page, the
// name servers or the gateway: other private networks routed beyond the link, which at a hotel are the
// hotel's own and at home are the house. 100.64.0.0/10 is not among them: some hotels number their
// guests in it, and the tailnet is fenced by interface (only out wlan0 is forwarded at all).
var privateNets = []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "169.254.0.0/16"}

// firewall is the rules that fence the hotspot in, in the order they go in.
//
// The hotspot's address takes nothing from any other interface (chainAddr).
//
// INPUT from ap0 takes DHCP (to the hotspot's address, or broadcast while a phone has none) and DNS to
// the hotspot's address, and drops the rest: nothing the device serves (the setup page, SSH, 6053, the
// music receivers, the camera, add-ons) is reachable from the hotspot, nor is any of its other addresses.
//
// FORWARD is ap0 out to the Wi-Fi link and the conntrack replies back, and nothing else at all while the
// hotspot runs: never into tailscale0 or netbird0 or out any interface but wlan0, never from the Wi-Fi
// link into ap0. On the link's side a phone reaches the gateway and the sign-in page (chainDst), and the
// internet beyond the gateway; not the link's own subnets or other private networks,
// so it cannot reach the network's other devices (a hotel's other guests, or a house's own devices and
// its Home Assistant, on a network wrongly taken for one that wants a sign-in).
//
// The jump is first in FORWARD for every packet (the device forwards nothing of its own, and ip_forward
// is on only for this), so the FORWARD policy, ACCEPT, never decides. Tailscale's own chain, which
// accepts anything out tailscale0, can be put above it when tailscaled starts, so the fence, with the
// destinations, is in mangle, which is walked first and which tailscaled leaves alone; and each jump is
// put back on top when it is found under another (guard).
//
// IPv6 from or to ap0 is dropped: the hotspot is IPv4 only, and a phone's link-local address must not
// reach the device's services over the back door.
func (p plan) firewall() [][]string {
	sub, gw, wan, ap := p.subnet.String(), p.gateway(), p.wan, p.ap
	w := func(t string, args ...string) []string { return append([]string{t, "-w"}, args...) }
	m := func(args ...string) []string { return append([]string{ipt, "-w", "-t", "mangle"}, args...) }
	rules := [][]string{
		w(ipt, "-N", chainIn),
		w(ipt, "-A", chainIn, "-p", "udp", "--sport", "68", "--dport", "67", "-d", "255.255.255.255", "-j", "ACCEPT"),
		w(ipt, "-A", chainIn, "-p", "udp", "--sport", "68", "--dport", "67", "-d", gw, "-j", "ACCEPT"),
		w(ipt, "-A", chainIn, "-p", "udp", "--dport", "53", "-d", gw, "-j", "ACCEPT"),
		w(ipt, "-A", chainIn, "-p", "tcp", "--dport", "53", "-d", gw, "-j", "ACCEPT"),
		w(ipt, "-A", chainIn, "-j", "DROP"),
		w(ipt, "-I", "INPUT", "1", "-i", ap, "-j", chainIn),
		// The hotspot's address is not one to reach from any other side: a neighbor routing to it over
		// another interface would otherwise reach dnsmasq there (wlan0's own chain drops it anyway).
		w(ipt, "-N", chainAddr),
		w(ipt, "-A", chainAddr, "-d", gw, "-j", "DROP"),
		w(ipt, "-I", "INPUT", "1", "!", "-i", ap, "-j", chainAddr),
		w(ipt, "-N", chainFwd),
	}
	if p.route {
		rules = append(rules,
			w(ipt, "-A", chainFwd, "-i", ap, "-o", wan, "-s", sub, "-j", "ACCEPT"),
			w(ipt, "-A", chainFwd, "-i", wan, "-o", ap, "-d", sub, "-m", "state", "--state", "ESTABLISHED,RELATED", "-j", "ACCEPT"))
	}
	rules = append(rules,
		w(ipt, "-A", chainFwd, "-j", "DROP"),
		w(ipt, "-I", "FORWARD", "1", "-j", chainFwd))
	if p.route {
		rules = append(rules, m("-N", chainDst))
		for _, d := range p.allowed() {
			rules = append(rules, m(append([]string{"-A", chainDst}, d...)...))
		}
		for _, d := range append(append([]string(nil), p.lan...), privateNets...) {
			rules = append(rules, m("-A", chainDst, "-d", d, "-j", "DROP"))
		}
		rules = append(rules, m("-A", chainDst, "-j", "ACCEPT"))
	}
	rules = append(rules, m("-N", chainGuard))
	if p.route {
		rules = append(rules,
			m("-A", chainGuard, "-i", ap, "-o", wan, "-s", sub, "-j", chainDst),
			m("-A", chainGuard, "-i", wan, "-o", ap, "-d", sub, "-m", "state", "--state", "ESTABLISHED,RELATED", "-j", "RETURN"))
	}
	rules = append(rules,
		m("-A", chainGuard, "-j", "DROP"),
		m("-I", "FORWARD", "1", "-j", chainGuard))
	if p.route {
		rules = append(rules,
			w(ipt, "-t", "nat", "-N", chainNat),
			w(ipt, "-t", "nat", "-A", chainNat, "-s", sub, "-o", wan, "-j", "MASQUERADE"),
			w(ipt, "-t", "nat", "-I", "POSTROUTING", "1", "-j", chainNat))
	}
	return append(rules,
		w(ip6t, "-N", chainIn),
		w(ip6t, "-A", chainIn, "-j", "DROP"),
		w(ip6t, "-I", "INPUT", "1", "-i", ap, "-j", chainIn),
		w(ip6t, "-N", chainFwd),
		w(ip6t, "-A", chainFwd, "-j", "DROP"),
		w(ip6t, "-I", "FORWARD", "1", "-i", ap, "-j", chainFwd),
		w(ip6t, "-I", "FORWARD", "1", "-o", ap, "-j", chainFwd),
	)
}

// signInDest is one address of a sign-in page and the tcp ports the phones may reach it on.
type signInDest struct {
	ip    string
	ports []int
}

// allowed is the destinations on the link's side a phone reaches whatever subnet they are in, as the
// rules' matches: the gateway, on any port, and the sign-in page's addresses on their ports, each once.
// Not the name servers as such: the phones ask the hotspot's own (dnsmasq), and the device's may be a
// box on a house's network with more than DNS on it; one that is the sign-in page's too is reached on
// the page's ports only (signInPorts).
func (p plan) allowed() [][]string {
	var out [][]string
	if p.wanGateway != "" {
		out = append(out, []string{"-d", p.wanGateway, "-j", "ACCEPT"})
	}
	seen := map[string]bool{}
	for _, d := range p.signIn {
		if d.ip == p.wanGateway {
			continue // reached on every port already
		}
		for _, port := range d.ports {
			if k := d.ip + ":" + strconv.Itoa(port); !seen[k] {
				seen[k] = true
				out = append(out, dstPort(d.ip, port))
			}
		}
	}
	return out
}

// dstPort is the match and verdict that let the phones reach ip on one tcp port. One rule a port: these
// kernels do not all have the multiport match (the Show 8 2nd gen's has none).
func dstPort(ip string, port int) []string {
	return []string{"-d", ip, "-p", "tcp", "--dport", strconv.Itoa(port), "-j", "ACCEPT"}
}

// allowRule lets the phones reach one more address of the sign-in page, or one more port of it, found
// during the session.
func allowRule(ip string, port int) []string {
	return append([]string{ipt, "-w", "-t", "mangle", "-I", chainDst, "1"}, dstPort(ip, port)...)
}

// lockRules let only the phone with hardware address mac, at the address its lease gave it (ip), past
// the fence: put in when the first phone is given an address, so another that joins with the password
// (read off the screen over a shoulder) is cut off from then on, whatever the driver does with
// max_num_sta and ap_isolate. A station that set an address of its own before the first lease went out
// is not told apart from a phone until then, and is fenced as one.
func lockRules(ap, mac, ip string) [][]string {
	return [][]string{
		{ipt, "-w", "-I", chainIn, "1", "-m", "mac", "!", "--mac-source", mac, "-j", "DROP"},
		{ipt, "-w", "-t", "mangle", "-I", chainGuard, "1", "-i", ap, "-m", "mac", "!", "--mac-source", mac, "-j", "DROP"},
		{ipt, "-w", "-t", "mangle", "-I", chainGuard, "1", "-i", ap, "!", "-s", ip, "-j", "DROP"},
	}
}

// maxSignIn is the most addresses of sign-in pages a session lets the phones reach, and maxPorts the
// most ports of each.
const (
	maxSignIn = 8
	maxPorts  = 4
)

// jump is one rule that sends packets to the hotspot's chains. guard is whether it is the mangle fence's.
type jump struct {
	rule  []string
	guard bool
}

// jumps are the rules that send packets to the hotspot's chains on ap: deleted (each as often as it is
// there) before the chains themselves can go.
func jumps(ap string) []jump {
	return []jump{
		{[]string{ipt, "-w", "-D", "INPUT", "-i", ap, "-j", chainIn}, false},
		{[]string{ipt, "-w", "-D", "INPUT", "!", "-i", ap, "-j", chainAddr}, false},
		{[]string{ipt, "-w", "-D", "FORWARD", "-j", chainFwd}, false},
		{[]string{ipt, "-w", "-t", "mangle", "-D", "FORWARD", "-j", chainGuard}, true},
		{[]string{ipt, "-w", "-t", "nat", "-D", "POSTROUTING", "-j", chainNat}, false},
		{[]string{ip6t, "-w", "-D", "INPUT", "-i", ap, "-j", chainIn}, false},
		{[]string{ip6t, "-w", "-D", "FORWARD", "-i", ap, "-j", chainFwd}, false},
		{[]string{ip6t, "-w", "-D", "FORWARD", "-o", ap, "-j", chainFwd}, false},
	}
}

// chains are the hotspot's chains, by command and table, emptied and removed after the jumps; the
// fence's own chain before the destinations it jumps to.
var chains = []struct {
	cmd, table, name string
	guard            bool
}{
	{ipt, "filter", chainIn, false},
	{ipt, "filter", chainAddr, false},
	{ipt, "filter", chainFwd, false},
	{ipt, "mangle", chainGuard, true},
	{ipt, "mangle", chainDst, true},
	{ipt, "nat", chainNat, false},
	{ip6t, "filter", chainIn, false},
	{ip6t, "filter", chainFwd, false},
}

// unfirewall is the rules that take the hotspot's chains away again. Every one is run whatever came
// before it, and each jump (on ap) as often as it might be there (up to a few), so what a failed start or a
// daemon that died partway left behind goes too. keepGuard leaves the mangle fence where it is: for
// forwarding that could not be turned back off, when the fence is all that keeps anything from being
// forwarded anywhere.
func unfirewall(ap string, keepGuard bool) [][]string {
	var out [][]string
	for _, j := range jumps(ap) {
		if j.guard && keepGuard {
			continue
		}
		for i := 0; i < 4; i++ {
			out = append(out, j.rule)
		}
	}
	for _, c := range chains {
		if c.guard && keepGuard {
			continue
		}
		for _, op := range []string{"-F", "-X"} {
			out = append(out, []string{c.cmd, "-w", "-t", c.table, op, c.name})
		}
	}
	return out
}

// leftChains are the commands that find a chain of the hotspot's still there: each succeeds only for a
// chain that is.
func leftChains(keepGuard bool) [][]string {
	var out [][]string
	for _, c := range chains {
		if c.guard && keepGuard {
			continue
		}
		out = append(out, []string{c.cmd, "-w", "-t", c.table, "-S", c.name})
	}
	return out
}

// guardChecks are the jumps on ap that must still be there while the hotspot runs: one gone (a firewall
// script run again, say) ends the session rather than leave it unfenced.
func guardChecks(ap string) [][]string {
	return [][]string{
		{ipt, "-w", "-C", "INPUT", "-i", ap, "-j", chainIn},
		{ipt, "-w", "-C", "FORWARD", "-j", chainFwd},
		{ipt, "-w", "-t", "mangle", "-C", "FORWARD", "-j", chainGuard},
		{ip6t, "-w", "-C", "INPUT", "-i", ap, "-j", chainIn},
		{ip6t, "-w", "-C", "FORWARD", "-i", ap, "-j", chainFwd},
		{ip6t, "-w", "-C", "FORWARD", "-o", ap, "-j", chainFwd},
	}
}

// top is a built-in chain whose first rules must be the hotspot's jumps, so nothing put in above them
// later decides first: by command, table, chain, and the jumps (as -S lists them, less "-A chain").
type top struct {
	cmd, table, chain string
	ours              []string
}

// tops are those chains, for a hotspot on ap.
func tops(ap string) []top {
	return []top{
		{ipt, "filter", "INPUT", []string{"-i " + ap + " -j " + chainIn}},
		{ipt, "filter", "FORWARD", []string{"-j " + chainFwd}},
		{ipt, "mangle", "FORWARD", []string{"-j " + chainGuard}},
		{ip6t, "filter", "INPUT", []string{"-i " + ap + " -j " + chainIn}},
		{ip6t, "filter", "FORWARD", []string{"-o " + ap + " -j " + chainFwd, "-i " + ap + " -j " + chainFwd}},
	}
}

// ruleNumbers is where rule (as -S lists it, less "-A chain") stands in `-S chain`, by rule number (1
// for the first rule), each place it is.
func ruleNumbers(listing, chain, rule string) []int {
	var out []int
	n := 0
	for _, line := range strings.Split(listing, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "-A "+chain+" ") {
			continue
		}
		n++
		if line == "-A "+chain+" "+rule {
			out = append(out, n)
		}
	}
	return out
}

// onTop is whether `-S chain` lists ours as the chain's first rules, in any order among themselves.
func onTop(listing, chain string, ours []string) bool {
	want := map[string]bool{}
	for _, o := range ours {
		want["-A "+chain+" "+o] = true
	}
	n := 0
	for _, line := range strings.Split(listing, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "-A "+chain+" ") {
			continue
		}
		if n == len(ours) {
			break
		}
		if !want[line] {
			return false
		}
		n++
	}
	return n == len(ours)
}

// candidates are the subnets the hotspot can take, in order: unusual ones, so that the first is almost
// always free. Never in the tailnet's range.
var candidates = []string{"10.213.47.0/24", "172.30.213.0/24", "192.168.213.0/24", "10.157.91.0/24", "172.27.157.0/24"}

// pickSubnet is the first candidate that overlaps none of taken (the device's networks, its routes) and
// not the tailnet.
func pickSubnet(taken []*net.IPNet) (*net.IPNet, error) {
	_, tn, _ := net.ParseCIDR(tailnet)
	taken = append(taken, tn)
	for _, c := range candidates {
		_, n, _ := net.ParseCIDR(c)
		free := true
		for _, t := range taken {
			if t.Contains(n.IP) || n.Contains(t.IP) {
				free = false
				break
			}
		}
		if free {
			return n, nil
		}
	}
	return nil, errors.New("portal: every subnet the hotspot could use is taken")
}

// routes reads the destinations out of `ip -4 route show table all`: every table, so a route Tailscale
// keeps in a table of its own counts too. A route's type (local, broadcast and the like), when it is
// given, comes first; default is no destination of its own.
func routes(listing string) []*net.IPNet {
	var out []*net.IPNet
	for _, line := range strings.Split(listing, "\n") {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		dst := f[0]
		switch dst {
		case "unicast", "local", "broadcast", "multicast", "anycast", "unreachable", "prohibit", "blackhole", "throw", "nat":
			if len(f) < 2 {
				continue
			}
			dst = f[1]
		}
		if dst == "default" {
			continue
		}
		if !strings.Contains(dst, "/") {
			dst += "/32"
		}
		if _, n, err := net.ParseCIDR(dst); err == nil && n.IP.To4() != nil {
			out = append(out, n)
		}
	}
	return out
}

// channelFor is the hotspot's channel for a Wi-Fi link on freq MHz (`iw dev wlan0 link`): the link's
// own when it is on one of 2.4 GHz channels 1 to 11, so the radio need not switch between two;
// defaultChannel otherwise (5 GHz, or no link).
func channelFor(freq int) int {
	if freq >= 2412 && freq <= 2462 && (freq-2407)%5 == 0 {
		return (freq - 2407) / 5
	}
	return defaultChannel
}

// channelOn is the hotspot's channel on a radio that can be on one channel only (oneChannel): the
// link's own, which is a 2.4 GHz channel 1 to 11, or a 5 GHz one outside the radar (DFS) channels, which
// an access point may not start on without listening first. ok is false on any other: no hotspot there.
// A radio of two channels takes channelFor.
func channelOn(freq int, oneChannel bool) (ch int, band5, ok bool) {
	if !oneChannel {
		return channelFor(freq), false, true
	}
	if freq >= 2412 && freq <= 2462 && (freq-2407)%5 == 0 {
		return (freq - 2407) / 5, false, true
	}
	if freq >= 5180 && freq <= 5825 && (freq-5000)%5 == 0 {
		ch = (freq - 5000) / 5
		if (ch >= 36 && ch <= 48 && ch%4 == 0) || (ch >= 149 && ch <= 165 && (ch-149)%4 == 0) {
			return ch, true, true
		}
	}
	return 0, false, false
}

// radioOf reads `iw list`: whether the radio takes an access point at all (AP among its interface
// modes), and whether it can be on only one channel at a time ("#channels <= 1"), when the hotspot has
// to share the link's channel.
func radioOf(iwList string) (ap, oneChannel bool) {
	modes := false
	for _, line := range strings.Split(iwList, "\n") {
		t := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(t, "Supported interface modes:"):
			modes = true
		case modes && strings.HasPrefix(t, "* "):
			if t == "* AP" {
				ap = true
			}
		case modes:
			modes = false
		}
		if strings.Contains(t, "#channels <= 1") {
			oneChannel = true
		}
	}
	return ap, oneChannel
}

// apMACFor is the address of an ap0 the session makes: the link's own with the locally administered bit
// set, and the last byte changed as well when the link's already has it, so the two never match.
func apMACFor(mac string) string {
	hw, err := net.ParseMAC(mac)
	if err != nil || len(hw) != 6 {
		return ""
	}
	out := slices.Clone(hw)
	out[0] = (out[0] | 0x02) &^ 0x01
	if out.String() == hw.String() {
		out[5] ^= 0x01
	}
	return out.String()
}

// linkFreq reads the frequency out of `iw dev wlan0 link` ("freq: 2437", or "freq: 2437.0"); 0 for none.
func linkFreq(out string) int {
	for _, line := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok || k != "freq" {
			continue
		}
		f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		if err == nil {
			return int(f)
		}
	}
	return 0
}

// nameServers is the servers dnsmasq passes the phones' questions to: the device's own, from its
// resolv.conf, IPv4 and off the device; with none of those, the gateway, which on almost every network
// is a name server too. Run.plan keeps only those reached out the Wi-Fi link (throughLink).
func nameServers(resolv, gateway string) []string {
	var out []string
	for _, line := range strings.Split(resolv, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || f[0] != "nameserver" {
			continue
		}
		ip := net.ParseIP(f[1]).To4()
		if ip == nil || ip.IsLoopback() || ip.IsUnspecified() || ip.IsLinkLocalUnicast() {
			continue
		}
		out = append(out, ip.String())
	}
	if len(out) == 0 && gateway != "" {
		out = []string{gateway}
	}
	return out
}

// lookupID is name's number in the text of an /etc/passwd or /etc/group file.
func lookupID(text, name string) (int, error) {
	for _, line := range strings.Split(text, "\n") {
		f := strings.Split(line, ":")
		if len(f) >= 3 && f[0] == name {
			return strconv.Atoi(f[2])
		}
	}
	return 0, fmt.Errorf("portal: no %s on this image", name)
}

// throughLink is whether `ip route get <address>` sends it out the Wi-Fi link (wan): a name server
// reached another way (over the tailnet, say) is no use to the hotspot's phones.
func throughLink(routeGet, wan string) bool {
	f := strings.Fields(routeGet)
	for i := 0; i+1 < len(f); i++ {
		if f[i] == "dev" {
			return f[i+1] == wan
		}
	}
	return false
}

// defaultGateway is the gateway out the Wi-Fi link in `ip -4 route show default`, empty for none.
func defaultGateway(defaultRoute, wan string) string {
	for _, line := range strings.Split(defaultRoute, "\n") {
		f := strings.Fields(line)
		via, dev := "", ""
		for i := 0; i+1 < len(f); i++ {
			switch f[i] {
			case "via":
				via = f[i+1]
			case "dev":
				dev = f[i+1]
			}
		}
		if ip := net.ParseIP(via).To4(); ip != nil && dev == wan {
			return ip.String()
		}
	}
	return ""
}

// ssidFor is the hotspot's name: TECHO5- and the last four hex digits of the Wi-Fi address, so two
// devices side by side can be told apart and nothing about the house (a room's name) goes on the air.
func ssidFor(mac string) string {
	hex := strings.ToUpper(strings.ReplaceAll(mac, ":", ""))
	if len(hex) < 4 {
		return "TECHO5"
	}
	return "TECHO5-" + hex[len(hex)-4:]
}

// passwordChars are the characters a password is made of: lowercase letters and digits, which a phone
// types without a shift, less the ones that look like others on a screen (i, l and 1, o and 0).
const passwordChars = "abcdefghjkmnpqrstuvwxyz23456789"

// passwordLen is how long it is: 12 of 31 characters is about 59 bits, for a network that lasts ten
// minutes.
const passwordLen = 12

// newPassword is a fresh password from the system's random source.
func newPassword() (string, error) { return newPasswordOf(passwordChars, passwordLen) }

// spokenChars and spokenLen are a password a device with no screen says aloud (speaksPassword): digits
// only, which are said the same way in any voice and typed from one keyboard, and none of which sounds
// like another the way b, d, e and v do. 16 of 10 is about 53 bits, near the 59 of the one on a screen,
// said in four groups of four.
const (
	spokenChars = "0123456789"
	spokenLen   = 16
)

// newPasswordOf is n characters picked at random from chars.
func newPasswordOf(chars string, n int) (string, error) {
	b := make([]byte, n)
	max := big.NewInt(int64(len(chars)))
	for i := range b {
		k, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", fmt.Errorf("portal: no randomness for a password: %w", err)
		}
		b[i] = chars[k.Int64()]
	}
	return string(b), nil
}

// joinCode is the text of the QR code that joins the hotspot (the Wi-Fi network format phones' cameras
// read).
func joinCode(ssid, password string) string {
	esc := func(s string) string {
		r := strings.NewReplacer(`\`, `\\`, `;`, `\;`, `,`, `\,`, `:`, `\:`, `"`, `\"`)
		return r.Replace(s)
	}
	return "WIFI:T:WPA;S:" + esc(ssid) + ";P:" + esc(password) + ";;"
}
