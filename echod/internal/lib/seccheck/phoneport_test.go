package seccheck

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// The phone's TCP or TLS listener is allowed by its record, and only while the process that wrote the
// record holds every socket on the port.
func TestThePhonesOwnPortIsAllowed(t *testing.T) {
	const (
		head  = "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n"
		phone = "   0: 146433C6:A112 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 3001\n" // 41234
		same  = "   1: 00000000:A112 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 3002\n" // 41234, another socket
		other = "   2: 00000000:A113 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 3003\n" // 41235
		low   = "   3: 00000000:08AE 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 3001\n" // 2222
		adb   = "   4: 00000000:15B3 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 3001\n" // 5555
		over6 = "   0: 00000000000000000000000000000000:A112 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 3002\n"
	)
	for _, c := range []struct {
		name, tcp, tcp6, record string
		mode                    os.FileMode
		held                    string
		want                    Status
	}{
		{"the phone's port", phone, "", "77 41234\n", 0o644, "socket:[3001]", Pass},
		{"no record", phone, "", "", 0, "socket:[3001]", Fail},
		{"a record left behind, the port another process's", phone, "", "77 41234\n", 0o644, "socket:[9999]", Fail},
		{"the process is gone", phone, "", "78 41234\n", 0o644, "socket:[3001]", Fail},
		{"another port", other, "", "77 41234\n", 0o644, "socket:[3003]", Fail},
		{"a second socket on the port", phone + same, "", "77 41234\n", 0o644, "socket:[3001]", Fail},
		{"a second socket on the port over IPv6", phone, over6, "77 41234\n", 0o644, "socket:[3001]", Fail},
		{"a low port", low, "", "77 2222\n", 0o644, "socket:[3001]", Fail},
		{"adb", adb, "", "77 5555\n", 0o644, "socket:[3001]", Fail},
		{"a record anyone can write", phone, "", "77 41234\n", 0o666, "socket:[3001]", Fail},
		{"a broken record", phone, "", "41234\n", 0o644, "socket:[3001]", Fail},
	} {
		t.Run(c.name, func(t *testing.T) {
			root, env, _ := buildHealthyFixture(t)
			writeFile(t, root, "proc/net/tcp", head+c.tcp, 0o444)
			writeFile(t, root, "proc/net/tcp6", head+c.tcp6, 0o444)
			if c.record != "" {
				writeFile(t, root, "run/techo5/sip-port", c.record, c.mode)
				if err := os.Chmod(filepath.Join(root, "run/techo5/sip-port"), c.mode); err != nil {
					t.Fatal(err)
				}
			}
			fd := filepath.Join(root, "proc/77/fd")
			if err := os.MkdirAll(fd, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(c.held, filepath.Join(fd, "9")); err != nil {
				t.Fatal(err)
			}
			if it := itemByID(t, Run(context.Background(), env), "open_ports"); it.Status != c.want {
				t.Fatalf("open_ports = %+v, want %v", it, c.want)
			}
		})
	}
}
