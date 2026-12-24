package phone

import (
	"context"
	"fmt"
	"net"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/emiago/diago"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/seccheck"
)

// A TCP or TLS line records the port it really listens on, for the security check, and takes the record
// away when it goes. A UDP line has none.
func TestALineRecordsItsPort(t *testing.T) {
	if layout.OnAndroid() {
		t.Skip("no record on Android")
	}
	old := portRecord
	portRecord = t.TempDir() + "/run/sip-port"
	t.Cleanup(func() { portRecord = old })

	for _, transport := range []string{transportTCP, transportTLS, transportUDP} {
		t.Run(transport, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			l, err := open(ctx, Account{Server: "127.0.0.1", Username: "u", Password: "x", Transport: transport}, func(*diago.DialogServerSession) {})
			if err != nil {
				t.Fatal(err)
			}
			b, err := os.ReadFile(portRecord)
			if transport == transportUDP {
				l.close()
				if err == nil {
					t.Fatalf("a UDP line recorded %q", b)
				}
				return
			}
			if err != nil {
				l.close()
				t.Fatal(err)
			}
			var pid, port int
			var start string
			if _, err := fmt.Sscan(string(b), &pid, &port, &start); err != nil || pid != os.Getpid() {
				t.Errorf("record %q, want this process, a port and a start", b)
			}
			if want, err := seccheck.StartTime("/proc", pid); err != nil || start != want {
				t.Errorf("start %q, want %q (%v)", start, want, err)
			}
			if fi, err := os.Stat(portRecord); err != nil || fi.Mode().Perm() != 0o600 {
				t.Errorf("the record's mode: %v %v", fi, err)
			}
			c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 2*time.Second)
			if err != nil {
				t.Errorf("nothing listens on the recorded port: %v", err)
			} else {
				c.Close()
			}
			l.close()
			if _, err := os.Stat(portRecord); !os.IsNotExist(err) {
				t.Errorf("the record is still there: %v", err)
			}
		})
	}
}
