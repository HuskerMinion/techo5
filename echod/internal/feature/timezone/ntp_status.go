package timezone

import (
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"
)

// What the time server card shows beside the setting, read-only. All of it is in RAM: the DHCP client's
// script writes the servers the network offered, and ntpd's event script (ntp-event.sh) writes what its
// last sync measured and why it lost one. None of it is written to flash, and none of it is a setting.
var (
	dhcpServersFile = "/run/techo5/ntp-dhcp"
	ntpOKFile       = "/run/techo5/ntp-ok"
	ntpErrFile      = "/run/techo5/ntp-err"
)

// Where the servers in use came from.
const (
	FromSetHere = "set"
	FromDHCP    = "dhcp"
	FromDefault = "default"
)

// defaultServers are the internet servers every device asks last (techo5-lib.sh t5_ntp_peers, and
// etc/techo5/ntp.sh on a Dot), and the only ones when nothing else is set or offered. The first four
// are the same everywhere; each board adds its own tail (boardDefaultServers).
var defaultServers = append([]string{"time.cloudflare.com", "time.google.com", "0.pool.ntp.org", "1.pool.ntp.org"}, boardDefaultServers...)

// maxDHCPServers is how many offered servers are kept, so a network cannot make ntpd ask for a long
// list; the DHCP script keeps the same number.
const maxDHCPServers = 4

// DHCPServers are the NTP servers (DHCP option 42) the network offered at the last lease, as the DHCP
// script saved them, one address in a line. Anything that is not an IPv4 address is dropped: the file is
// read by the shell as ntpd's arguments, and a network's answer is not trusted to be only addresses.
func DHCPServers() []string {
	b, err := os.ReadFile(dhcpServersFile)
	if err != nil {
		return nil
	}
	return parseDHCPServers(string(b))
}

// usableServer is the rule the shell's t5_ntp_ip applies as well, so the card and ntpd list the same
// servers: IPv4 (netip refuses leading zeros), not 0/8, 127/8, or 224.0.0.0 and above.
func usableServer(a netip.Addr) bool {
	if !a.Is4() {
		return false
	}
	first := a.As4()[0]
	return first != 0 && first != 127 && first < 224
}

func parseDHCPServers(s string) []string {
	var out []string
	for _, f := range strings.Fields(s) {
		a, err := netip.ParseAddr(f)
		if err != nil || !usableServer(a) {
			continue
		}
		out = append(out, a.String())
		if len(out) == maxDHCPServers {
			break
		}
	}
	return out
}

// Peers are the servers asked first, and where they came from: the one set on the setup page when there
// is one, else the ones the network offered, else the internet's only. The internet's are asked after
// the first two as well, as a fallback, which is not repeated here.
func Peers() (servers []string, from string) {
	if s := Server(); s != "" {
		return []string{s}, FromSetHere
	}
	if d := DHCPServers(); len(d) > 0 {
		return d, FromDHCP
	}
	return defaultServers, FromDefault
}

// SyncStatus is what ntpd last reported.
type SyncStatus struct {
	Synced bool
	At     time.Time
	Offset float64 // seconds, as ntpd measured it at that sync
	Err    string  // "", ErrLost or ErrNoServer
	ErrAt  time.Time
}

// The reasons the last attempt failed.
const (
	ErrLost     = "lost"
	ErrNoServer = "none"
)

// Status reads the two files the event script writes: "<unix time> <offset in seconds>" for the last
// sync, "<unix time> <reason>" for the last failure, which the next sync removes.
func Status() SyncStatus {
	var st SyncStatus
	if f := fields(ntpOKFile); len(f) >= 2 {
		if at, err := strconv.ParseInt(f[0], 10, 64); err == nil && at > 0 {
			if off, err := strconv.ParseFloat(f[1], 64); err == nil {
				st.Synced, st.At, st.Offset = true, time.Unix(at, 0), off
			}
		}
	}
	if f := fields(ntpErrFile); len(f) >= 2 && (f[1] == ErrLost || f[1] == ErrNoServer) {
		if at, err := strconv.ParseInt(f[0], 10, 64); err == nil && at > 0 {
			st.Err, st.ErrAt = f[1], time.Unix(at, 0)
		}
	}
	return st
}

func fields(path string) []string {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return strings.Fields(string(b))
}

// FormatOffset is an offset the way the card says it: milliseconds under a second, else seconds, with
// the sign, so "+12 ms" is the device's clock having been that much behind.
func FormatOffset(sec float64) string {
	unit, v, prec := " s", sec, 1
	if sec > -1 && sec < 1 {
		unit, v, prec = " ms", sec*1000, 0
	}
	out := strconv.FormatFloat(v, 'f', prec, 64)
	if v >= 0 && !strings.HasPrefix(out, "-") {
		out = "+" + out
	}
	return out + unit
}
