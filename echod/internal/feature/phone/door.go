package phone

import (
	"context"
	"log/slog"
	"net"
	"os/exec"
	"strconv"
	"time"
)

// A plain (UDP) line's calls come to its listener, whose port the kernel picks when the line opens. An
// Echo's firewall (techo5-firewall) lets in only what answers something the device sent, and a SIP server
// may send its INVITE from another port than the one the registration went to (a Home Assistant VoIP
// stack does): dropped, the call never rang (#849). So while a plain line is open, its listener's port is
// let in from the server's address, and from nowhere else; the rule goes with the line. Over TLS calls
// arrive on the registration's own connection, which the firewall already lets in. A panel has no
// firewall (hasFirewall), and checks a call's source itself (checkCallSource).

// door is the rule letting the SIP server in to one line's listener.
type door struct {
	tool string   // iptables-legacy or ip6tables-legacy
	rule []string // the rule, chain first, as -C and -D take it
}

// iptables runs one iptables command; a variable, for tests. -w waits for the tables' lock, as
// feature/streaming's door does: the firewall's script and the add-ons' chain change them too.
var iptables = func(tool string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, tool, append([]string{"-w"}, args...)...).Run()
}

// openDoor lets server in to port over UDP on Wi-Fi. It goes first in INPUT, ahead of the firewall's
// own jump, so it holds on a Show (TECHO5-IN) and a Dot (INPUT itself) alike. Nil where there is
// nothing to open: no firewall, or no address or port to open it for.
func openDoor(server net.IP, port int) *door {
	if !hasFirewall || server == nil || server.IsUnspecified() || port <= 0 {
		return nil
	}
	tool := "iptables-legacy"
	if server.To4() == nil {
		tool = "ip6tables-legacy"
	}
	d := &door{tool: tool, rule: []string{"INPUT", "-i", "wlan0", "-p", "udp", "-s", server.String(),
		"--dport", strconv.Itoa(port), "-j", "ACCEPT"}}
	d.keep()
	return d
}

// keep puts the rule back if it has gone, as a firewall run again would take it; called each time the
// line registers, so a call is never dropped for long.
func (d *door) keep() {
	if d == nil || iptables(d.tool, append([]string{"-C"}, d.rule...)...) == nil {
		return
	}
	ins := append([]string{"-I", d.rule[0], "1"}, d.rule[1:]...)
	if err := iptables(d.tool, ins...); err != nil {
		slog.Warn("phone: letting the SIP server's calls in failed", "tool", d.tool, "err", err)
	}
}

// close takes the rule away, every copy of it.
func (d *door) close() {
	if d == nil {
		return
	}
	for range 4 {
		if iptables(d.tool, append([]string{"-D"}, d.rule...)...) != nil {
			return
		}
	}
}
