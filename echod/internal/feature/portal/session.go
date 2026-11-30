package portal

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// readyWithin is how long hostapd has to say the access point is up (AP-ENABLED) before the start is
// given up. A variable, for the tests.
var readyWithin = 15 * time.Second

// stepWithin is how long each command of a teardown has: its own, so one that hangs (an iptables lock
// held elsewhere) cannot use up the time of those after it.
const stepWithin = 5 * time.Second

// session is one hotspot, from the first rule going in to the last thing it set up being taken away.
type session struct {
	h  host
	pl plan

	hostapd, dnsmasq proc

	mu      sync.Mutex
	ready   chan struct{} // closed when hostapd says AP-ENABLED
	isUp    bool
	said    []string                // hostapd's last lines before the access point was up, for the error when it is not
	joined  map[string]bool         // the phones that joined, by hardware address; only ever counted
	locked  string                  // the one phone let past the fence, once it has an address
	allowed map[string]map[int]bool // the sign-in page's addresses the phones may reach, and on which ports
	capped  bool                    // maxSignIn or maxPorts was reached, and said
	hosts   map[string]bool         // the sign-in page's hosts and ports, as redirects named them, already let through

	// What was changed, for teardown to put back: ip_forward's value before (nil: not touched).
	forward []byte

	down sync.Once
}

// openSession sets the hotspot up, in the order that keeps it fenced at every step: the firewall
// first (so the access point is closed before anything can join), then hostapd (or the access point's
// wpa_supplicant, after p2p0 is made), the address, forwarding, and last
// dnsmasq. Any step that fails takes everything back down (teardown) before the error is returned.
func openSession(ctx context.Context, h host, pl plan) (*session, error) {
	s := &session{h: h, pl: pl, ready: make(chan struct{}), joined: map[string]bool{}, allowed: map[string]map[int]bool{},
		hosts: map[string]bool{hostPort(pl.signInHost, pl.signInPort): true}}
	for _, d := range pl.signIn {
		if s.allowed[d.ip] == nil {
			s.allowed[d.ip] = map[int]bool{}
		}
		for _, port := range d.ports {
			s.allowed[d.ip][port] = true
		}
	}
	if err := s.open(ctx); err != nil {
		s.teardown()
		return nil, err
	}
	return s, nil
}

func (s *session) open(ctx context.Context) error {
	h, pl := s.h, s.pl
	h.hold(true) // the keeper must not restart the supplicant under the hotspot
	// The folder can be passed through (not read) by dnsmasq's user, for the one file it owns there.
	if err := h.mkdir(runDir, 0o711); err != nil {
		return err
	}
	for _, r := range pl.firewall() {
		if _, err := h.run(ctx, r[0], r[1:]...); err != nil {
			// A chain already there is one a teardown kept (the fence, while forwarding would not go
			// off): emptied and used again, so its jump never goes missing in between.
			if i := slices.Index(r, "-N"); i >= 0 {
				flush := slices.Clone(r)
				flush[i] = "-F"
				if _, ferr := h.run(ctx, flush[0], flush[1:]...); ferr == nil {
					continue
				}
			}
			return fmt.Errorf("portal: the hotspot's firewall: %w", err)
		}
	}
	if pl.makeAP {
		// Marked before it is made, so a daemon that dies in between still has it taken away (cleanup).
		if err := h.write(madeAP, nil, 0o600); err != nil {
			return err
		}
		for _, c := range [][]string{
			{"iw", "dev", pl.wan, "interface", "add", pl.ap, "type", "__ap"},
			{"ip", "link", "set", pl.ap, "address", pl.apMAC},
		} {
			if _, err := h.run(ctx, c[0], c[1:]...); err != nil {
				return fmt.Errorf("portal: making the access point: %w", err)
			}
		}
	}
	if pl.wakeP2P {
		if err := wakeP2P(h); err != nil {
			return err
		}
	}
	p, err := s.startAP()
	if err != nil {
		return err
	}
	s.hostapd = p
	select {
	case <-s.ready:
	case <-p.exited():
		return fmt.Errorf("portal: the access point's program stopped before it was up: %s", s.hostapdSaid())
	case <-time.After(readyWithin):
		return fmt.Errorf("portal: the access point did not come up: %s", s.hostapdSaid())
	case <-ctx.Done():
		return ctx.Err()
	}
	for _, c := range [][]string{
		{"ip", "addr", "flush", "dev", pl.ap},
		{"ip", "addr", "add", pl.gateway() + "/24", "dev", pl.ap},
		{"ip", "link", "set", pl.ap, "up"},
	} {
		if _, err := h.run(ctx, c[0], c[1:]...); err != nil {
			return err
		}
	}
	if pl.route {
		// What it was before the hotspot: kept from an earlier one that could not turn it back off, else
		// as it is now.
		was, err := h.read(forwardWas)
		if err != nil || len(strings.TrimSpace(string(was))) != 1 {
			if was, err = h.read(ipForward); err != nil {
				return err
			}
		}
		was = []byte(strings.TrimSpace(string(was)) + "\n")
		if err := h.write(forwardWas, was, 0o600); err != nil {
			return err
		}
		s.forward = was
		if err := h.write(ipForward, []byte("1\n"), 0o644); err != nil {
			return err
		}
	}
	// The leases are the one file dnsmasq writes once it is no longer root.
	if err := h.write(leaseFile, nil, 0o600); err != nil {
		return err
	}
	if err := h.chown(leaseFile, pl.dnsUser, pl.dnsGroup); err != nil {
		return err
	}
	if err := h.write(dnsmasqConf, nil, 0o600); err != nil {
		return err
	}
	// Its stderr is read and dropped: a pipe of its own rather than /dev/null, which is not to be counted
	// on (dnsmasqConf), and nothing of what it says is kept.
	d, err := h.start("dnsmasq", pl.dnsmasqArgs(), func(string) {})
	if err != nil {
		return err
	}
	s.dnsmasq = d
	return nil
}

// startAP starts what runs the access point: hostapd, or wpa_supplicant in access point mode
// (apWay.supplicant), from a configuration of root's alone that holds the password, which is never on
// its command line. What either prints is read (hostapdLine) and kept nowhere.
func (s *session) startAP() (proc, error) {
	h, pl := s.h, s.pl
	if !pl.supplicant {
		if err := h.write(hostapdConf, []byte(pl.hostapdConfig()), 0o600); err != nil {
			return nil, err
		}
		return h.start("hostapd", []string{"-P", hostapdPid, hostapdConf}, s.hostapdLine)
	}
	// Its control socket's folder is made root's alone first: wpa_supplicant would make it open to
	// root's group.
	if err := h.mkdir(apSupCtrl, 0o700); err != nil {
		return nil, err
	}
	if err := h.write(apSupConf, []byte(pl.supplicantConfig()), 0o600); err != nil {
		return nil, err
	}
	// No -d, -K or -f: its default level prints the access point's events (AP-ENABLED, AP-STA-CONNECTED)
	// and nothing of a key.
	return h.start("wpa_supplicant", []string{"-i", pl.ap, "-D", "nl80211", "-c", apSupConf, "-P", apSupPid}, s.hostapdLine)
}

// p2pWithin is how long p2p0 has to appear after wmtWifi is told S.
var p2pWithin = 5 * time.Second

// wakeP2P tells the MT8163's driver S (station and P2P), as Fire OS does, which registers p2p0 beside
// wlan0 and leaves wlan0 as it is, and waits for p2p0. Once: the plan asks for it only while there is no
// p2p0, and it is never told anything else, nor told S again once p2p0 is there.
func wakeP2P(h host) error {
	if err := h.write(wmtWifi, []byte("S\n"), 0o200); err != nil {
		return fmt.Errorf("portal: the Wi-Fi driver did not take station and P2P mode: %w", err)
	}
	for end := time.Now().Add(p2pWithin); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		if h.exists("/sys/class/net/" + p2pAP) {
			return nil
		}
	}
	return errors.New("portal: the Wi-Fi driver made no p2p0")
}

// hostapdLine reads one line the access point's program (hostapd, or wpa_supplicant) printed: the access
// point coming up, and a phone joining, which is counted by its address and never written anywhere. A
// line with the password in it, or anything of a key, is not kept even for the log of a failed start.
func (s *session) hostapdLine(line string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.isUp && !strings.Contains(line, s.pl.password) && !strings.Contains(strings.ToLower(line), "psk") {
		if s.said = append(s.said, strings.TrimSpace(line)); len(s.said) > 6 {
			s.said = s.said[1:]
		}
	}
	switch {
	case strings.Contains(line, "AP-ENABLED"):
		if !s.isUp {
			s.isUp = true
			close(s.ready)
		}
	case strings.Contains(line, "AP-STA-CONNECTED "):
		f := strings.Fields(line[strings.Index(line, "AP-STA-CONNECTED "):])
		if len(f) >= 2 {
			s.joined[strings.ToLower(f[1])] = true
		}
	}
}

// hostapdSaid is what hostapd last said before the access point was up, for the log.
func (s *session) hostapdSaid() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.said, " | ")
}

// lease is one address dnsmasq gave: to which hardware address.
type lease struct{ mac, ip string }

// leases is the addresses dnsmasq has given, the first first: dnsmasq writes the file afresh with the
// newest lease at the top, so the first given is the last line.
func (s *session) leases() []lease {
	b, _ := s.h.read(leaseFile)
	var out []lease
	lines := strings.Split(string(b), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if f := strings.Fields(lines[i]); len(f) >= 3 {
			out = append(out, lease{strings.ToLower(f[1]), f[2]})
		}
	}
	return out
}

// phones is how many phones have joined the hotspot: those hostapd said joined, and those dnsmasq gave
// an address to, which counts them where hostapd printed nothing.
func (s *session) phones() int {
	ls := s.leases()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, l := range ls {
		s.joined[l.mac] = true
	}
	return len(s.joined)
}

// lockTo lets only the first phone given an address past the fence (lockRules), once there is one.
// Max_num_sta and ap_isolate are left to a driver that may not keep them; this does not depend on it.
func (s *session) lockTo(ctx context.Context) error {
	s.mu.Lock()
	locked := s.locked
	s.mu.Unlock()
	if locked != "" {
		return nil
	}
	ls := s.leases()
	if len(ls) == 0 {
		return nil
	}
	first := ls[0]
	for _, r := range lockRules(s.pl.ap, first.mac, first.ip) {
		if _, err := s.h.run(ctx, r[0], r[1:]...); err != nil {
			return fmt.Errorf("portal: the hotspot's firewall: %w", err)
		}
	}
	s.mu.Lock()
	s.locked = first.mac
	s.mu.Unlock()
	return nil
}

// allow lets the phones reach addresses of the sign-in page found during the session (a redirect to
// another host than the first), or more ports of one (a redirect to the same host on another port).
// The gateway is reached on every port already.
func (s *session) allow(ctx context.Context, ds []signInDest) error {
	if !s.pl.route {
		return nil
	}
	for _, d := range ds {
		if d.ip == s.pl.wanGateway {
			continue
		}
		for _, port := range d.ports {
			s.mu.Lock()
			ports := s.allowed[d.ip]
			had := ports[port]
			full := !had && ((ports == nil && len(s.allowed) >= maxSignIn) || len(ports) >= maxPorts)
			say := full && !s.capped
			if full {
				s.capped = true
			} else if !had {
				if ports == nil {
					ports = map[int]bool{}
					s.allowed[d.ip] = ports
				}
				ports[port] = true
			}
			s.mu.Unlock()
			if say {
				slog.Warn("portal: the sign-in page moved to more addresses or ports than are let through; no more are")
			}
			if had || full {
				continue
			}
			r := allowRule(d.ip, port)
			if _, err := s.h.run(ctx, r[0], r[1:]...); err != nil {
				return fmt.Errorf("portal: the hotspot's firewall: %w", err)
			}
		}
	}
	return nil
}

// seenHost is whether a redirect's host and port have been let through already, and marks them as they
// now are: its name is looked up once a session for each port, not at every look.
func (s *session) seenHost(host string, port int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := hostPort(host, port)
	had := s.hosts[k]
	s.hosts[k] = true
	return had
}

// hostPort is a host and port as one key.
func hostPort(host string, port int) string { return net.JoinHostPort(host, strconv.Itoa(port)) }

// gone is whether hostapd or dnsmasq has stopped by itself.
func (s *session) gone() bool {
	for _, p := range []proc{s.hostapd, s.dnsmasq} {
		if p == nil {
			continue
		}
		select {
		case <-p.exited():
			return true
		default:
		}
	}
	return false
}

// guard checks the fence is still whole: each jump still there, and each on top of its chain (put back
// there when it is not, as tailscaled starting puts its own above it). A jump that is gone is an error,
// and the session ends on it.
func (s *session) guard(ctx context.Context) error {
	for _, c := range guardChecks(s.pl.ap) {
		if _, err := s.h.run(ctx, c[0], c[1:]...); err != nil {
			return fmt.Errorf("portal: the hotspot's firewall changed: %w", err)
		}
	}
	for _, t := range tops(s.pl.ap) {
		out, err := s.h.run(ctx, t.cmd, "-w", "-t", t.table, "-S", t.chain)
		if err != nil {
			return err
		}
		if onTop(out, t.chain, t.ours) {
			continue
		}
		// Each put in at the top again first and only then its old copy taken out, by its number, so the
		// chain is never without it; the last first, so they end in their order.
		for i := len(t.ours) - 1; i >= 0; i-- {
			spec := strings.Fields(t.ours[i])
			ins := append([]string{"-w", "-t", t.table, "-I", t.chain, "1"}, spec...)
			if _, err := s.h.run(ctx, t.cmd, ins...); err != nil {
				return err
			}
			out, err := s.h.run(ctx, t.cmd, "-w", "-t", t.table, "-S", t.chain)
			if err != nil {
				return err
			}
			// The copies after the one just put in at 1 are the old ones.
			nums := ruleNumbers(out, t.chain, t.ours[i])
			for j := len(nums) - 1; j >= 1; j-- {
				if _, err := s.h.run(ctx, t.cmd, "-w", "-t", t.table, "-D", t.chain, strconv.Itoa(nums[j])); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// teardown takes away everything the session set up, whatever state it got to, in the reverse order:
// dnsmasq and hostapd (or the access point's wpa_supplicant) stopped, forwarding put back, the address off
// the access point and ap0 down (p2p0 is left up, registered, as its driver wants it), the firewall's
// chains out, the files in /run removed, and the keeper's flag let go. Every step runs whether or not
// the one before it did. Once only.
func (s *session) teardown() {
	s.down.Do(func() {
		for _, p := range []proc{s.dnsmasq, s.hostapd} {
			if p != nil {
				p.stop()
			}
		}
		if s.forward != nil {
			_ = s.h.write(ipForward, s.forward, 0o644)
		}
		undo(s.h, s.pl.ap, s.forward != nil && strings.TrimSpace(string(s.forward)) == "0")
	})
}

// step runs one command of a teardown with its own time.
func step(h host, r []string) error {
	ctx, cancel := context.WithTimeout(context.Background(), stepWithin)
	defer cancel()
	_, err := h.run(ctx, r[0], r[1:]...)
	return err
}

// undo is the part of a teardown that needs no session: the address, the firewall, the files and the
// flag. It is also the end of the cleanup after a daemon that died with a hotspot up.
//
// Forwarding that was off before the hotspot and is still on after it was put back (the write did not
// take) keeps the mangle fence, which then is all that stops the device forwarding anything anywhere,
// and says so; wantOff is whether it was off before. Forwarding that was on before is somebody else's,
// and the fence goes with the rest. The folder in /run goes only once every chain is gone, so a teardown that could not finish
// is finished by the next start (cleanup); the password's file goes in any case.
func undo(h host, ap string, wantOff bool) {
	_ = step(h, []string{"ip", "addr", "flush", "dev", ap})
	if ap != p2pAP {
		// p2p0 stays as its driver made it: it is told nothing again until a restart.
		_ = step(h, []string{"ip", "link", "set", ap, "down"})
	}
	if h.exists(madeAP) {
		// The mark stays while ap0 does, so the next start (cleanup) tries again rather than taking a
		// made ap0 for the driver's own.
		if step(h, []string{"iw", "dev", ap, "del"}) == nil || !h.exists("/sys/class/net/"+ap) {
			_ = h.removeAll(madeAP)
		}
	}
	keepGuard := false
	if b, err := h.read(ipForward); wantOff && err == nil && strings.TrimSpace(string(b)) == "1" {
		keepGuard = true
		slog.Warn("portal: forwarding is still on after the hotspot; its fence stays in the firewall")
	}
	for _, r := range unfirewall(ap, keepGuard) {
		_ = step(h, r)
	}
	whole := true
	for _, r := range leftChains(keepGuard) {
		if step(h, r) == nil {
			whole = false
		}
	}
	_ = h.removeAll(hostapdConf)
	_ = h.removeAll(apSupConf)
	_ = h.removeAll(apSupCtrl)
	_ = h.removeAll(dnsmasqConf)
	_ = h.removeAll(leaseFile)
	if whole && !keepGuard && !h.exists(madeAP) {
		_ = h.removeAll(runDir)
	} else if !whole {
		slog.Warn("portal: some of the hotspot's firewall could not be taken out; the next start tries again")
	}
	h.hold(false)
}

// cleanup is what Run does before anything else: a hotspot a daemon that died left behind is taken
// down. Nothing is done where nothing was left (no runDir), so a start without one runs no commands.
// ip_forward goes back to what the hotspot found, or off when that was not kept: the device forwards
// nothing of its own.
func cleanup(h host, ap string) {
	if !h.exists(runDir) {
		return
	}
	h.endLeftover(dnsmasqPid, "dnsmasq")
	h.endLeftover(hostapdPid, "hostapd")
	// Only the access point's: endLeftover ends a process whose command line names this package's
	// files, never the station's wpa_supplicant.
	h.endLeftover(apSupPid, "wpa_supplicant")
	was, err := h.read(forwardWas)
	if err != nil || len(strings.TrimSpace(string(was))) != 1 {
		was = []byte("0\n")
	}
	_ = h.write(ipForward, was, 0o644)
	undo(h, ap, strings.TrimSpace(string(was)) == "0")
}
