package zigbee

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// The device's firewall (techo5-firewall) never lets Port in. While the radio is on, the daemon does, on
// Wi-Fi and from the addresses that may use it alone, a rule for each, put first in INPUT as a plain SIP
// line's is (feature/phone, door.go). Nobody else's connection reaches the daemon, which checks the address
// again all the same. A rule taken away does not end a connection that is open: the server does.

// iptables runs one iptables command; a variable, for tests. -w waits for the tables' lock: the firewall's
// script and other features change them too.
var iptables = func(tool string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, tool, append([]string{"-w"}, args...)...).Run()
}

// there asks whether a rule is in the firewall. known is false when that could not be found out: iptables ends
// with 1 for a rule that is not there, and with something else, or not in time, when it could not look (the
// tables' lock held, 4).
func there(tool string, rule []string) (is, known bool) {
	err := iptables(tool, append([]string{"-C"}, rule...)...)
	var exit *exec.ExitError
	return err == nil, err == nil || errors.As(err, &exit) && exit.ExitCode() == 1
}

// doorRecord names the addresses with a rule, one a line, so that a daemon that ended without taking them
// away has them taken away when it starts again. In /run: memory only, gone with the rules at a restart. A
// variable, for tests.
var doorRecord = "/run/techo5/zigbee-doors"

// doorsAgain is how often the rules are looked at: techo5-firewall run again takes them away, and an
// address's grace runs out. A variable, for tests.
var doorsAgain = time.Minute

// doors is the addresses let in now. One goroutine at a time uses it.
type doors struct{ open map[netip.Addr]bool }

// doorRule is the tool and the rule for an address, chain first, as -C and -D take it.
func doorRule(a netip.Addr) (tool string, rule []string) {
	tool = "iptables-legacy"
	if a.Is6() {
		tool = "ip6tables-legacy"
	}
	return tool, []string{"INPUT", "-i", "wlan0", "-p", "tcp", "-s", a.String(), "--dport", Port, "-j", "ACCEPT"}
}

// leftovers has the doors an earlier daemon left open taken for this one's, for set to shut.
func (d *doors) leftovers() {
	d.open = map[netip.Addr]bool{}
	b, err := os.ReadFile(doorRecord)
	if err != nil {
		return
	}
	for _, f := range strings.Fields(string(b)) {
		if a, err := netip.ParseAddr(f); err == nil {
			d.open[a] = true
		}
	}
}

// set has the port let in from want and nobody else, putting back any rule that is gone. It answers whether
// everyone in want is let in. A rule that could not be looked at is taken to be there: it stays in the
// record, and is not added a second time.
func (d *doors) set(want []netip.Addr) bool {
	was := slices.SortedFunc(maps.Keys(d.open), netip.Addr.Compare)
	all := map[netip.Addr]bool{}
	for _, a := range slices.Concat(was, want) {
		all[a] = true
	}
	// The record first, naming the old and the new: killed at any point, no rule is there that it does not
	// name.
	if len(all) != len(d.open) {
		record(all)
	}
	for _, a := range was {
		if !slices.Contains(want, a) {
			tool, rule := doorRule(a)
			for range 4 { // every copy, should there be more than one
				if iptables(tool, append([]string{"-D"}, rule...)...) != nil {
					break
				}
			}
			if is, known := there(tool, rule); is || !known {
				slog.Warn("zigbee: a rule of the firewall could not be taken away, trying again later")
				continue
			}
			delete(d.open, a)
		}
	}
	ok := true
	for _, a := range want {
		tool, rule := doorRule(a)
		switch is, known := there(tool, rule); {
		case is:
		case !known:
			ok = false
		default:
			if err := iptables(tool, append([]string{"-I", rule[0], "1"}, rule[1:]...)...); err != nil {
				if ok {
					slog.Debug("zigbee: letting an address in failed", "tool", tool, "err", err)
				}
				ok = false
			}
		}
		d.open[a] = true
	}
	if len(all) != len(d.open) {
		record(d.open)
	}
	return ok
}

func record(open map[netip.Addr]bool) {
	if len(open) == 0 {
		_ = os.Remove(doorRecord)
		return
	}
	var b strings.Builder
	for _, a := range slices.SortedFunc(maps.Keys(open), netip.Addr.Compare) {
		b.WriteString(a.String() + "\n")
	}
	err := os.MkdirAll(filepath.Dir(doorRecord), 0o755)
	if err == nil {
		err = os.WriteFile(doorRecord, []byte(b.String()), 0o600)
	}
	if err != nil {
		slog.Warn("zigbee: could not record the firewall's rules", "err", err)
	}
}
