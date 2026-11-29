package portal

import (
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"net"
	"strconv"
	"strings"
)

// What one hotspot is set up with, and everything written or run for it, as plain values: the tests
// read these back to the letter.

const (
	// apIface is the access point the Wi-Fi driver keeps beside wlan0. A Show's MT7668 makes it from the
	// start, on a phy that takes two interfaces on two channels at once (iw list:
	// "#{ managed, AP, P2P-client, P2P-GO } <= 2, total <= 2, #channels <= 2").
	apIface = "ap0"

	// runDir holds all the hotspot writes: its config, the pid files and the leases. /run, so it is
	// never on the flash and a restart starts without it.
	runDir = "/run/techo5/portal"

	hostapdConf = runDir + "/hostapd.conf"
	hostapdPid  = runDir + "/hostapd.pid"
	dnsmasqPid  = runDir + "/dnsmasq.pid"
	leaseFile   = runDir + "/leases"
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
)

// plan is one hotspot's settings.
type plan struct {
	ssid     string
	password string
	channel  int        // 1 to 11
	subnet   *net.IPNet // a /24 of its own
	wan      string     // the Wi-Fi link, wlan0
	upstream []string   // the name servers dnsmasq asks, the device's own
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

// hostapdConfig is hostapd's configuration: WPA2 with the session's password, on a 2.4 GHz channel,
// phones kept from each other (ap_isolate), and no control socket, since nothing here talks to it.
func (p plan) hostapdConfig() string {
	return strings.Join([]string{
		"# The sign-in hotspot (echod feature/portal). Removed when it stops.",
		"interface=" + apIface,
		"driver=nl80211",
		"ssid=" + p.ssid,
		"hw_mode=g",
		"channel=" + strconv.Itoa(p.channel),
		"wmm_enabled=1",
		"auth_algs=1",
		"ignore_broadcast_ssid=0",
		"wpa=2",
		"wpa_key_mgmt=WPA-PSK",
		"rsn_pairwise=CCMP",
		"wpa_passphrase=" + p.password,
		"max_num_sta=8",
		"ap_isolate=1",
		"",
	}, "\n")
}

// dnsmasqArgs is dnsmasq's command line: DHCP and DNS on the hotspot only, from the hotspot's address
// only, names asked of the device's own name servers, leases in /run, no file of its own read, and
// nothing logged (not even DHCP, which would name the phones). As root: its default user is not on the
// image, and it binds nothing but the hotspot's address.
func (p plan) dnsmasqArgs() []string {
	gw := p.gateway()
	args := []string{
		"--keep-in-foreground",
		"--conf-file=/dev/null",
		"--user=root", "--group=root",
		"--interface=" + apIface, "--except-interface=lo", "--bind-interfaces",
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
		"--log-facility=/dev/null",
	)
}

// The firewall's chains for the hotspot, made when it starts and taken away whole when it stops.
const (
	chainIn    = "TECHO5-AP-IN"    // INPUT from ap0: DHCP and DNS to the hotspot's address, nothing else
	chainFwd   = "TECHO5-AP-FWD"   // FORWARD: ap0 to the Wi-Fi link and the replies back, nothing else
	chainGuard = "TECHO5-AP-GUARD" // the same in mangle, before anything in filter can let more through
	chainNat   = "TECHO5-AP-NAT"   // the hotspot's subnet masqueraded out the Wi-Fi link

	ipt  = "iptables-legacy"
	ip6t = "ip6tables-legacy"
)

// firewall is the rules that fence the hotspot in, in the order they go in.
//
// INPUT from ap0 takes DHCP (to the hotspot's address, or broadcast while a phone has none) and DNS to
// the hotspot's address, and drops the rest: nothing the device serves (the setup page, SSH, 6053, the
// music receivers, the camera, add-ons) is reachable from the hotspot, nor is any of its other addresses.
//
// FORWARD is ap0 out to the Wi-Fi link (to anything on that side, private addresses included: a
// network's sign-in page is often served from its own LAN) and the conntrack replies back, never the
// tailnet's range whichever way it would go, and nothing else at all while
// the hotspot runs: never into tailscale0 or netbird0, never from the Wi-Fi link into ap0. The jump is
// first in FORWARD for every packet (the device forwards nothing of its own, and ip_forward is on only
// for this), so the FORWARD policy, ACCEPT, never decides. Tailscale's own chain, which accepts anything
// out tailscale0, can be put above it when tailscaled starts, so the same fence is in mangle as well,
// which is walked first and which tailscaled leaves alone; the filter jump is also put back on top if it
// is found under another (guardCheck).
//
// IPv6 from or to ap0 is dropped: the hotspot is IPv4 only, and a phone's link-local address must not
// reach the device's services over the back door.
func (p plan) firewall() [][]string {
	sub, gw, wan := p.subnet.String(), p.gateway(), p.wan
	w := func(t string, args ...string) []string { return append([]string{t, "-w"}, args...) }
	rules := [][]string{
		w(ipt, "-N", chainIn),
		w(ipt, "-A", chainIn, "-p", "udp", "--sport", "68", "--dport", "67", "-d", "255.255.255.255", "-j", "ACCEPT"),
		w(ipt, "-A", chainIn, "-p", "udp", "--sport", "68", "--dport", "67", "-d", gw, "-j", "ACCEPT"),
		w(ipt, "-A", chainIn, "-p", "udp", "--dport", "53", "-d", gw, "-j", "ACCEPT"),
		w(ipt, "-A", chainIn, "-p", "tcp", "--dport", "53", "-d", gw, "-j", "ACCEPT"),
		w(ipt, "-A", chainIn, "-j", "DROP"),
		w(ipt, "-I", "INPUT", "1", "-i", apIface, "-j", chainIn),
		w(ipt, "-N", chainFwd),
	}
	if p.route {
		rules = append(rules,
			w(ipt, "-A", chainFwd, "-d", tailnet, "-j", "DROP"),
			w(ipt, "-A", chainFwd, "-i", apIface, "-o", wan, "-s", sub, "-j", "ACCEPT"),
			w(ipt, "-A", chainFwd, "-i", wan, "-o", apIface, "-d", sub, "-m", "state", "--state", "ESTABLISHED,RELATED", "-j", "ACCEPT"))
	}
	rules = append(rules,
		w(ipt, "-A", chainFwd, "-j", "DROP"),
		w(ipt, "-I", "FORWARD", "1", "-j", chainFwd),
		w(ipt, "-t", "mangle", "-N", chainGuard))
	if p.route {
		rules = append(rules,
			w(ipt, "-t", "mangle", "-A", chainGuard, "-d", tailnet, "-j", "DROP"),
			w(ipt, "-t", "mangle", "-A", chainGuard, "-i", apIface, "-o", wan, "-s", sub, "-j", "RETURN"),
			w(ipt, "-t", "mangle", "-A", chainGuard, "-i", wan, "-o", apIface, "-d", sub, "-m", "state", "--state", "ESTABLISHED,RELATED", "-j", "RETURN"))
	}
	rules = append(rules,
		w(ipt, "-t", "mangle", "-A", chainGuard, "-j", "DROP"),
		w(ipt, "-t", "mangle", "-I", "FORWARD", "1", "-j", chainGuard))
	if p.route {
		rules = append(rules,
			w(ipt, "-t", "nat", "-N", chainNat),
			w(ipt, "-t", "nat", "-A", chainNat, "-s", sub, "-o", wan, "-j", "MASQUERADE"),
			w(ipt, "-t", "nat", "-I", "POSTROUTING", "1", "-j", chainNat))
	}
	return append(rules,
		w(ip6t, "-N", chainIn),
		w(ip6t, "-A", chainIn, "-j", "DROP"),
		w(ip6t, "-I", "INPUT", "1", "-i", apIface, "-j", chainIn),
		w(ip6t, "-N", chainFwd),
		w(ip6t, "-A", chainFwd, "-j", "DROP"),
		w(ip6t, "-I", "FORWARD", "1", "-i", apIface, "-j", chainFwd),
		w(ip6t, "-I", "FORWARD", "1", "-o", apIface, "-j", chainFwd),
	)
}

// jumps are the rules that send packets to the hotspot's chains: deleted (each as often as it is there)
// before the chains themselves can go.
var jumps = [][]string{
	{ipt, "-w", "-D", "INPUT", "-i", apIface, "-j", chainIn},
	{ipt, "-w", "-D", "FORWARD", "-j", chainFwd},
	{ipt, "-w", "-t", "mangle", "-D", "FORWARD", "-j", chainGuard},
	{ipt, "-w", "-t", "nat", "-D", "POSTROUTING", "-j", chainNat},
	{ip6t, "-w", "-D", "INPUT", "-i", apIface, "-j", chainIn},
	{ip6t, "-w", "-D", "FORWARD", "-i", apIface, "-j", chainFwd},
	{ip6t, "-w", "-D", "FORWARD", "-o", apIface, "-j", chainFwd},
}

// chains are the hotspot's chains, by command and table, emptied and removed after the jumps.
var chains = []struct {
	cmd, table, name string
}{
	{ipt, "filter", chainIn},
	{ipt, "filter", chainFwd},
	{ipt, "mangle", chainGuard},
	{ipt, "nat", chainNat},
	{ip6t, "filter", chainIn},
	{ip6t, "filter", chainFwd},
}

// unfirewall is the rules that take the hotspot's chains away again. Every one is run whatever came
// before it, and each jump as often as it might be there (up to a few), so what a failed start or a
// daemon that died partway left behind goes too.
func unfirewall() [][]string {
	var out [][]string
	for _, j := range jumps {
		for i := 0; i < 4; i++ {
			out = append(out, j)
		}
	}
	for _, c := range chains {
		for _, op := range []string{"-F", "-X"} {
			out = append(out, []string{c.cmd, "-w", "-t", c.table, op, c.name})
		}
	}
	return out
}

// guardChecks are the jumps that must still be there while the hotspot runs: one gone (a firewall
// script run again, say) ends the session rather than leave it unfenced.
var guardChecks = [][]string{
	{ipt, "-w", "-C", "INPUT", "-i", apIface, "-j", chainIn},
	{ipt, "-w", "-C", "FORWARD", "-j", chainFwd},
	{ipt, "-w", "-t", "mangle", "-C", "FORWARD", "-j", chainGuard},
	{ip6t, "-w", "-C", "INPUT", "-i", apIface, "-j", chainIn},
	{ip6t, "-w", "-C", "FORWARD", "-i", apIface, "-j", chainFwd},
	{ip6t, "-w", "-C", "FORWARD", "-o", apIface, "-j", chainFwd},
}

// firstForward is whether `iptables -S FORWARD` lists the hotspot's jump before any other rule.
func firstForward(listing string) bool {
	for _, line := range strings.Split(listing, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "-A FORWARD ") {
			return line == "-A FORWARD -j "+chainFwd
		}
	}
	return false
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
// resolv.conf. Only IPv4 ones off the device and outside the tailnet: a tailnet resolver would answer
// with the tailnet's names. With none of those, the gateway (`ip -4 route show default`), which on
// almost every network is a name server too.
func nameServers(resolv, defaultRoute string) []string {
	_, tn, _ := net.ParseCIDR(tailnet)
	var out []string
	for _, line := range strings.Split(resolv, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || f[0] != "nameserver" {
			continue
		}
		ip := net.ParseIP(f[1]).To4()
		if ip == nil || ip.IsLoopback() || ip.IsUnspecified() || ip.IsLinkLocalUnicast() || tn.Contains(ip) {
			continue
		}
		out = append(out, ip.String())
	}
	if len(out) > 0 {
		return out
	}
	for _, line := range strings.Split(defaultRoute, "\n") {
		f := strings.Fields(line)
		for i := 0; i+1 < len(f); i++ {
			if f[i] == "via" {
				if ip := net.ParseIP(f[i+1]).To4(); ip != nil && !tn.Contains(ip) {
					return []string{ip.String()}
				}
			}
		}
	}
	return nil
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
func newPassword() (string, error) {
	b := make([]byte, passwordLen)
	max := big.NewInt(int64(len(passwordChars)))
	for i := range b {
		n, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", fmt.Errorf("portal: no randomness for a password: %w", err)
		}
		b[i] = passwordChars[n.Int64()]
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
