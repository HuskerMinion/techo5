//go:build !panel

package phone

import (
	"errors"
	"net"
	"strings"
	"testing"
)

// fakeTables records iptables commands and keeps the rules they leave, one string each.
type fakeTables struct {
	cmds  []string
	rules map[string]int
}

func useFakeTables(t *testing.T) *fakeTables {
	f := &fakeTables{rules: map[string]int{}}
	old := iptables
	iptables = func(tool string, args ...string) error {
		f.cmds = append(f.cmds, tool+" "+strings.Join(args, " "))
		op, rest := args[0], args[1:]
		if op == "-I" { // -I CHAIN POS match...
			rest = append([]string{rest[0]}, rest[2:]...)
		}
		key := tool + " " + strings.Join(rest, " ")
		switch op {
		case "-C":
			if f.rules[key] == 0 {
				return errors.New("no such rule")
			}
		case "-I":
			f.rules[key]++
		case "-D":
			if f.rules[key] == 0 {
				return errors.New("no such rule")
			}
			f.rules[key]--
		}
		return nil
	}
	oldRec := doorRecord
	doorRecord = t.TempDir() + "/sip-door"
	t.Cleanup(func() { iptables = old; doorRecord = oldRec })
	return f
}

// A plain line lets its SIP server, and only it, in to its listener's port on Wi-Fi, ahead of the
// firewall's own chain; and takes the rule away again with the line (#849).
func TestAPlainLineLetsItsServerIn(t *testing.T) {
	f := useFakeTables(t)
	d := openDoor(net.ParseIP("198.51.100.20"), 41550)
	want := "iptables-legacy -I INPUT 1 -i wlan0 -p udp -s 198.51.100.20 --dport 41550 -j ACCEPT"
	if len(f.cmds) != 2 || f.cmds[1] != want {
		t.Fatalf("opening the door ran %q, want a check then %q", f.cmds, want)
	}
	d.keep()
	if n := len(f.cmds); n != 3 {
		t.Errorf("keeping a door that is there put it in again: %q", f.cmds[2:])
	}
	d.close()
	for k, n := range f.rules {
		if n != 0 {
			t.Errorf("closing the line left %q", k)
		}
	}
}

// A firewall run again takes the door away; the next registration puts it back.
func TestTheDoorComesBackAfterAFirewallRun(t *testing.T) {
	f := useFakeTables(t)
	d := openDoor(net.ParseIP("198.51.100.20"), 5060)
	clear(f.rules)
	d.keep()
	if got := f.rules["iptables-legacy INPUT -i wlan0 -p udp -s 198.51.100.20 --dport 5060 -j ACCEPT"]; got != 1 {
		t.Errorf("after the rule went, keep left %d copies, want 1", got)
	}
}

// An IPv6 server gets its door in ip6tables; with no address or port there is nothing to open.
func TestDoorFamiliesAndNothingToOpen(t *testing.T) {
	f := useFakeTables(t)
	openDoor(net.ParseIP("2001:db8::20"), 5060)
	if !strings.HasPrefix(f.cmds[len(f.cmds)-1], "ip6tables-legacy -I INPUT 1 ") {
		t.Errorf("an IPv6 server's door went in with %q", f.cmds[len(f.cmds)-1])
	}
	n := len(f.cmds)
	for _, d := range []*door{openDoor(nil, 5060), openDoor(net.ParseIP("198.51.100.20"), 0), openDoor(net.IPv4zero, 5060)} {
		if d != nil {
			t.Error("a door was opened with nothing to open it for")
		}
		d.keep()
		d.close()
	}
	if len(f.cmds) != n {
		t.Errorf("no door, yet iptables ran: %q", f.cmds[n:])
	}
}

// A door the last run left open (the daemon was killed with its line up) is taken away when the next
// line opens, so restarts don't pile up rules to ports nothing listens on any more.
func TestALeftoverDoorIsClosedAtTheNextOpen(t *testing.T) {
	f := useFakeTables(t)
	openDoor(net.ParseIP("198.51.100.20"), 41550) // never closed: the daemon died
	openDoor(net.ParseIP("198.51.100.20"), 52011)
	old := "iptables-legacy INPUT -i wlan0 -p udp -s 198.51.100.20 --dport 41550 -j ACCEPT"
	now := "iptables-legacy INPUT -i wlan0 -p udp -s 198.51.100.20 --dport 52011 -j ACCEPT"
	if f.rules[old] != 0 {
		t.Errorf("the last run's rule is still there")
	}
	if f.rules[now] != 1 {
		t.Errorf("the new rule is there %d times, want 1", f.rules[now])
	}
	d := readDoor()
	if d == nil || d.rule[len(d.rule)-3] != "52011" {
		t.Fatalf("the record names %v, want the new door", d)
	}
	d.close()
	if readDoor() != nil {
		t.Error("closing the door left its record")
	}
}
