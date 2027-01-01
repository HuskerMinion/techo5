package wifi

import (
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/rootonly"
)

// The DHCP client. A boot with no network starts none (techo5-net stops at "no network configured"),
// so a network joined later, by the setup page, the hotspot or Improv, got no IPv4 address: renewLease
// starts one when there is none running, with the arguments the boot uses.
//
// The client runs the script it is given as root, and the pid file says whether one is running, so both
// are taken only as root left them (rootonly): an older initramfs mounted /run so that anyone could
// write to it, and a script another user put at the name would run as root. The Dot's techo5-net puts
// its script in /run/techo5, root's alone; /run/udhcpc.sh is where an older Dot image left it.
var (
	dhcpPid     = "/run/udhcpc.pid"
	dhcpScripts = []string{"/etc/techo5/udhcpc.sh", "/run/techo5/udhcpc.sh", "/run/udhcpc.sh"}
	// dhcpOwn is where the script goes when no boot left one (a Dot that started with no network), in
	// root's own folder.
	dhcpOwn = "/run/techo5/udhcpc.sh"
	// dhcpUnicast is there when this network's router answers only a client that does not ask for a
	// broadcast (an Orange Livebox 6, #1193). The rootfs's techo5-dhcp-retry finds that out and keeps it.
	dhcpUnicast = "/data/techo5-linux/dhcp-unicast"
	startDHC    = func(args ...string) error {
		cmd := exec.Command("udhcpc", args...)
		if err := cmd.Start(); err != nil {
			return err
		}
		// With -b the first process exits once the client has gone to the background: reaped here,
		// so it is not left behind as a zombie.
		go func() { _ = cmd.Wait() }()
		return nil
	}
)

// dhcpScript is the Dot's techo5-net's: the address, the route and the name servers from the lease.
const dhcpScript = `#!/bin/sh
case "$1" in
deconfig)
	ifconfig "$interface" 0.0.0.0
	;;
leasefail)
	# A whole round and no answer: ask once the other way (techo5-dhcp-retry, #1193).
	[ -r /usr/local/sbin/techo5-dhcp-retry ] && sh /usr/local/sbin/techo5-dhcp-retry $PPID
	;;
bound | renew)
	ifconfig "$interface" "$ip" netmask "$subnet"
	if [ -n "$router" ]; then
		while route del default gw 0.0.0.0 dev "$interface" 2>/dev/null; do :; done
		route add default gw "${router%% *}" dev "$interface"
	fi
	[ -n "$dns" ] && { for s in $dns; do echo "nameserver $s"; done > /etc/resolv.conf; }
	# NTP servers the network offered (option 42), kept in RAM for the clock and the setup page's time server card. Only valid
	# IPv4 addresses are kept (t5_ntp_ip, checked before the four are counted): the file ends up as ntpd's arguments, and a network's answer is not trusted
	# to be only addresses. A renew with the same servers changes nothing.
	t5_ntp_ip() {
		# Four decimal octets, 0-255, no leading zeros; not 0/8, 127/8, or 224.0.0.0 and above (multicast,
		# reserved, broadcast), none of which a time server can be.
		case "$1" in "" | *[!0-9.]* | .* | *. | *..*) return 1 ;; esac
		_t5_ifs=$IFS; IFS=.
		set -- $1
		IFS=$_t5_ifs
		[ $# -eq 4 ] || return 1
		_t5_first=$1
		for _t5_o in "$@"; do
			case "$_t5_o" in 0) continue ;; 0* | ????*) return 1 ;; esac
			[ "$_t5_o" -le 255 ] || return 1
		done
		[ "$_t5_first" -ne 0 ] && [ "$_t5_first" -ne 127 ] && [ "$_t5_first" -lt 224 ]
	}
	ntp=
	n=0
	for s in $ntpsrv; do
		t5_ntp_ip "$s" || continue
		[ $n -lt 4 ] || break
		ntp="$ntp $s"
		n=$((n+1))
	done
	ntp=$(echo $ntp)
	if [ "$ntp" != "$(echo $(cat /run/techo5/ntp-dhcp 2>/dev/null))" ]; then
		mkdir -p /run/techo5
		if [ -n "$ntp" ]; then
			for s in $ntp; do echo "$s"; done > /run/techo5/ntp-dhcp.tmp && mv -f /run/techo5/ntp-dhcp.tmp /run/techo5/ntp-dhcp
		else
			rm -f /run/techo5/ntp-dhcp
		fi
	fi
	;;
esac
`

// dhcpNameFile is the device's name file, which the shell's t5_dhcp_name reads too (techo5-lib.sh,
// techo5-net). Read here rather than taken from the config: the config's name, for a device that has
// none yet, is one made from its MAC address, where the shell sends techo5, and a rename writes the
// file before the daemon restarts with it, so the file is what both agree on.
var dhcpNameFile = layout.NamePath

// dhcpHostname is the name the DHCP client sends (option 12): the name file's first line as a DNS
// label (dhcpLabel).
func dhcpHostname() string {
	b, _ := os.ReadFile(dhcpNameFile)
	line, _, _ := strings.Cut(string(b), "\n")
	return dhcpLabel(line)
}

// dhcpLabel is t5_dhcp_name's rule, byte by byte as the shell's under LC_ALL=C: lower case, every run
// of anything but a-z and 0-9 one "-", cut to 63 bytes (a DNS label's most) and only then no "-" at
// either end; "techo5" when nothing is left. A letter outside ASCII is a "-" (Küche is k-che), and a
// name with no ASCII letter or digit at all sends techo5. Only a-z, 0-9 and "-" come out, so the name
// can go into the client's arguments as it is.
func dhcpLabel(name string) string {
	b := make([]byte, 0, len(name))
	for i := 0; i < len(name); i++ {
		c := name[i]
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		if ('a' <= c && c <= 'z') || ('0' <= c && c <= '9') {
			b = append(b, c)
		} else if len(b) == 0 || b[len(b)-1] != '-' {
			b = append(b, '-')
		}
	}
	if len(b) > 63 {
		b = b[:63]
	}
	if s := strings.Trim(string(b), "-"); s != "" {
		return s
	}
	return "techo5"
}

// dhcpRunning is whether the client the pid file names is alive.
func dhcpRunning() bool {
	if !rootonly.File(dhcpPid) {
		return false
	}
	b, err := os.ReadFile(dhcpPid)
	if err != nil {
		return false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 0 {
		return false
	}
	_, err = os.Stat(filepath.Join("/proc", strconv.Itoa(pid)))
	return err == nil
}

// startDHCP starts a DHCP client on the Wi-Fi interface when none is running; it reports whether it
// started one.
func startDHCP() bool {
	if dhcpRunning() {
		return false
	}
	script := ""
	for _, s := range dhcpScripts {
		if rootonly.File(s) {
			script = s
			break
		}
	}
	if script == "" {
		// Written beside itself and renamed, so whatever was at the name is replaced, never written
		// through, and the file is root's whoever made the old one.
		if !rootonly.MkdirAll(filepath.Dir(dhcpOwn), 0o700) {
			slog.Warn("wifi: no folder of root's for a DHCP script", "dir", filepath.Dir(dhcpOwn))
			return false
		}
		tmp := dhcpOwn + ".new"
		_ = os.Remove(tmp)
		err := os.WriteFile(tmp, []byte(dhcpScript), 0o755)
		if err == nil {
			err = os.Rename(tmp, dhcpOwn)
		}
		if err != nil {
			slog.Warn("wifi: writing a DHCP script failed", "err", err)
			return false
		}
		script = dhcpOwn
	}
	// -B asks for the answers broadcast. Sent to the device, an answer has to be resolved first to an
	// address it does not have yet, and an Omada gateway that still had the device under another network
	// never sent them at all; broadcast, they arrived at once (2026-11-30). Every udhcpc TECHO5 starts
	// asks so (techo5-lib.sh, boot.sh, techo5-net), unless the router was found to answer only without it
	// (dhcpUnicast). -x hostname and -F send the device's name, as
	// those do (t5_dhcp_args), so a client started here does not drop the name from the router's
	// list of leases and its DNS. -O ntpsrv asks for the network's time servers (option 42).
	host := dhcpHostname()
	args := []string{"-i", iface()}
	if _, err := os.Stat(dhcpUnicast); err != nil {
		args = append(args, "-B")
	}
	if err := startDHC(append(args, "-b", "-R", "-t", "10", "-p", dhcpPid,
		"-x", "hostname:"+host, "-F", host, "-O", "ntpsrv", "-s", script)...); err != nil {
		slog.Warn("wifi: starting the DHCP client failed", "err", err)
		return false
	}
	slog.Info("wifi: started a DHCP client")
	return true
}

// RestartDHCP stops the DHCP client and starts another. A client outlives the interface it was started
// on: when the Wi-Fi chip resets itself, its driver takes wlan0 away and makes a new one, and the old
// client goes on with sockets on an interface that is gone, so asking it again gets nothing. A new one
// starts on the wlan0 there is now. A fixed address goes through techo5-net, as a renewal does.
func RestartDHCP() {
	if AddressSupported() && LoadAddress().Fixed {
		renewLease()
		return
	}
	stopDHCP()
	startDHCP()
}

// stopDHCP ends the client the pid file names, and waits a moment for it to be gone so that starting
// the next one does not find it still running.
func stopDHCP() {
	b, err := os.ReadFile(dhcpPid)
	if err != nil {
		return
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 0 || !isDHCPClient(pid) {
		return
	}
	if p, err := os.FindProcess(pid); err == nil {
		_ = p.Signal(syscall.SIGTERM)
	}
	for i := 0; i < 20 && dhcpRunning(); i++ {
		time.Sleep(100 * time.Millisecond)
	}
}

// isDHCPClient is whether the process is udhcpc (busybox's applet, by the name it was started as), so
// a pid file left from a client long gone never ends a process that took its number since.
var isDHCPClient = func(pid int) bool {
	b, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "cmdline"))
	if err != nil {
		return false
	}
	name, _, _ := strings.Cut(string(b), "\x00")
	return filepath.Base(name) == "udhcpc"
}
