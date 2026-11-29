package portal

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// readyWithin is how long hostapd has to say the access point is up (AP-ENABLED) before the start is
// given up. A variable, for the tests.
var readyWithin = 15 * time.Second

// session is one hotspot, from the first rule going in to the last thing it set up being taken away.
type session struct {
	h  host
	pl plan

	hostapd, dnsmasq proc

	mu     sync.Mutex
	ready  chan struct{} // closed when hostapd says AP-ENABLED
	isUp   bool
	joined map[string]bool // the phones that joined, by hardware address; only ever counted

	// What was changed, for teardown to put back: ip_forward's value before (nil: not touched).
	forward []byte

	down sync.Once
}

// openSession sets the hotspot up, in the order that keeps it fenced at every step: the firewall
// first (so ap0 is closed before anything can join), then hostapd, the address, forwarding, and last
// dnsmasq. Any step that fails takes everything back down (teardown) before the error is returned.
func openSession(ctx context.Context, h host, pl plan) (*session, error) {
	s := &session{h: h, pl: pl, ready: make(chan struct{}), joined: map[string]bool{}}
	if err := s.open(ctx); err != nil {
		s.teardown()
		return nil, err
	}
	return s, nil
}

func (s *session) open(ctx context.Context) error {
	h, pl := s.h, s.pl
	h.hold(true) // the keeper must not restart the supplicant under the hotspot
	if err := h.mkdir(runDir); err != nil {
		return err
	}
	for _, r := range pl.firewall() {
		if _, err := h.run(ctx, r[0], r[1:]...); err != nil {
			return fmt.Errorf("portal: the hotspot's firewall: %w", err)
		}
	}
	if err := h.write(hostapdConf, []byte(pl.hostapdConfig()), 0o600); err != nil {
		return err
	}
	p, err := h.start("hostapd", []string{"-P", hostapdPid, hostapdConf}, s.hostapdLine)
	if err != nil {
		return err
	}
	s.hostapd = p
	select {
	case <-s.ready:
	case <-p.exited():
		return errors.New("portal: hostapd stopped before the access point was up")
	case <-time.After(readyWithin):
		return errors.New("portal: the access point did not come up")
	case <-ctx.Done():
		return ctx.Err()
	}
	for _, c := range [][]string{
		{"ip", "addr", "flush", "dev", apIface},
		{"ip", "addr", "add", pl.gateway() + "/24", "dev", apIface},
		{"ip", "link", "set", apIface, "up"},
	} {
		if _, err := h.run(ctx, c[0], c[1:]...); err != nil {
			return err
		}
	}
	if pl.route {
		was, err := h.read(ipForward)
		if err != nil {
			return err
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
	d, err := h.start("dnsmasq", pl.dnsmasqArgs(), nil)
	if err != nil {
		return err
	}
	s.dnsmasq = d
	return nil
}

// hostapdLine reads one line hostapd printed: the access point coming up, and a phone joining, which is
// counted by its address and never written anywhere.
func (s *session) hostapdLine(line string) {
	s.mu.Lock()
	defer s.mu.Unlock()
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

// phones is how many phones have joined the hotspot: those hostapd said joined, and those dnsmasq gave
// an address to, which counts them where hostapd printed nothing.
func (s *session) phones() int {
	b, _ := s.h.read(leaseFile)
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, line := range strings.Split(string(b), "\n") {
		if f := strings.Fields(line); len(f) >= 3 {
			s.joined[strings.ToLower(f[1])] = true
		}
	}
	return len(s.joined)
}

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

// guard checks the fence is still whole: each jump still there, the filter FORWARD jump on top of every
// other (put back there when it is not, as tailscaled starting can put its own above it). A jump that
// is gone is an error, and the session ends on it.
func (s *session) guard(ctx context.Context) error {
	for _, c := range guardChecks {
		if _, err := s.h.run(ctx, c[0], c[1:]...); err != nil {
			return fmt.Errorf("portal: the hotspot's firewall changed: %w", err)
		}
	}
	out, err := s.h.run(ctx, ipt, "-w", "-S", "FORWARD")
	if err != nil {
		return err
	}
	if !firstForward(out) {
		if _, err := s.h.run(ctx, ipt, "-w", "-D", "FORWARD", "-j", chainFwd); err != nil {
			return err
		}
		if _, err := s.h.run(ctx, ipt, "-w", "-I", "FORWARD", "1", "-j", chainFwd); err != nil {
			return err
		}
	}
	return nil
}

// teardown takes away everything the session set up, whatever state it got to, in the reverse order:
// dnsmasq and hostapd stopped, forwarding put back, the address off ap0 and ap0 down, the firewall's
// chains out, the files in /run removed, and the keeper's flag let go. Every step runs whether or not
// the one before it did. Once only.
func (s *session) teardown() {
	s.down.Do(func() {
		for _, p := range []proc{s.dnsmasq, s.hostapd} {
			if p != nil {
				p.stop()
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if s.forward != nil {
			_ = s.h.write(ipForward, s.forward, 0o644)
		}
		undo(ctx, s.h)
	})
}

// undo is the part of a teardown that needs no session: the address, the firewall, the files and the
// flag. It is also the cleanup after a daemon that died with a hotspot up, which first stops what that
// daemon left running, by its pid files, and puts ip_forward back from what it kept.
func undo(ctx context.Context, h host) {
	_, _ = h.run(ctx, "ip", "addr", "flush", "dev", apIface)
	_, _ = h.run(ctx, "ip", "link", "set", apIface, "down")
	for _, r := range unfirewall() {
		_, _ = h.run(ctx, r[0], r[1:]...)
	}
	_ = h.removeAll(runDir)
	h.hold(false)
}

// cleanup is what Run does before anything else: a hotspot a daemon that died left behind is taken
// down. Nothing is done where nothing was left (no runDir), so a start without one runs no commands.
func cleanup(ctx context.Context, h host) {
	if !h.exists(runDir) {
		return
	}
	h.endLeftover(dnsmasqPid, "dnsmasq")
	h.endLeftover(hostapdPid, "hostapd")
	if was, err := h.read(forwardWas); err == nil && len(strings.TrimSpace(string(was))) == 1 {
		_ = h.write(ipForward, was, 0o644)
	}
	undo(ctx, h)
}
