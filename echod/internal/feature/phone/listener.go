package phone

import (
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/seccheck"
)

// A TCP or TLS line's calls come over the connection its registration keeps open, but diago still
// listens on a port of its own on the home network, another one at each start. The security self-check
// (lib/seccheck, open_ports) takes any port it does not know for a problem, so the line says which is its.

// portRecord holds this process, the port its TCP or TLS line listens on and when the process started:
// "<pid> <port> <start>". The check believes it only while that very process has that socket open, so one
// left by a daemon that was killed excuses nothing, also when its number goes to another process. In /run:
// memory only. seccheck.phoneLine reads it. A variable, for tests.
var portRecord = "/run/techo5/sip-port"

// freeTCPPort is a TCP port free on host, found by binding one and letting it go, or 0 (the kernel then
// picks one in diago, unknown to the check). Picked here for the reason freeUDPPort's is.
func freeTCPPort(host string) int {
	ln, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
	if err != nil {
		return 0
	}
	defer ln.Close()
	if a, ok := ln.Addr().(*net.TCPAddr); ok {
		return a.Port
	}
	return 0
}

// recordPort says that port is the line's.
func recordPort(port int) {
	if port <= 0 || layout.OnAndroid() {
		return
	}
	start, err := seccheck.StartTime("/proc", os.Getpid())
	if err == nil {
		err = os.MkdirAll(filepath.Dir(portRecord), 0o755)
	}
	if err == nil {
		err = os.WriteFile(portRecord+".new", fmt.Appendf(nil, "%d %d %s\n", os.Getpid(), port, start), 0o600)
	}
	if err == nil {
		err = os.Rename(portRecord+".new", portRecord)
	}
	if err != nil {
		slog.Warn("phone: could not record the line's port; the security check will report it", "err", err)
	}
}

// forgetPort takes the record away.
func forgetPort() { os.Remove(portRecord) }
