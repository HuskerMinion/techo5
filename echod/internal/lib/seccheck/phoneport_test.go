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
		ssh   = "   5: 00000000:0016 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 3001\n" // 22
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
		{"the phone's port", phone, "", "77 41234 900\n", 0o644, "socket:[3001]", Pass},
		{"no record", phone, "", "", 0, "socket:[3001]", Fail},
		{"a record left behind, the port another process's", phone, "", "77 41234 900\n", 0o644, "socket:[9999]", Fail},
		{"the process is gone", phone, "", "78 41234 900\n", 0o644, "socket:[3001]", Fail},
		{"another port", other, "", "77 41234 900\n", 0o644, "socket:[3003]", Fail},
		{"a second socket on the port", phone + same, "", "77 41234 900\n", 0o644, "socket:[3001]", Fail},
		{"a second socket on the port over IPv6", phone, over6, "77 41234 900\n", 0o644, "socket:[3001]", Fail},
		{"a low port", low, "", "77 2222 900\n", 0o644, "socket:[3001]", Fail},
		{"adb", adb, "", "77 5555 900\n", 0o644, "socket:[3001]", Fail},
		{"SSH while its switch is off", ssh, "", "77 22 900\n", 0o644, "socket:[3001]", Fail},
		{"the number given to a later process", phone, "", "77 41234 800\n", 0o644, "socket:[3001]", Fail},
		{"a record with no start time", phone, "", "77 41234\n", 0o644, "socket:[3001]", Fail},
		{"a record anyone can write", phone, "", "77 41234 900\n", 0o666, "socket:[3001]", Fail},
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
			writeFile(t, root, "proc/77/stat", "77 (a (b) c) S 1 77 77 0 -1 4194560 1 0 0 0 0 0 0 0 20 0 1 0 900 1 1\n", 0o444)
			if err := os.Symlink(c.held, filepath.Join(fd, "9")); err != nil {
				t.Fatal(err)
			}
			if it := itemByID(t, Run(context.Background(), env), "open_ports"); it.Status != c.want {
				t.Fatalf("open_ports = %+v, want %v", it, c.want)
			}
		})
	}
}

// A process of another user is not the daemon, whatever its number and start say.
func TestThePhonesProcessIsRoots(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("everything here is root's")
	}
	if !trustedOwner(Env{Root: "/"}, "/proc/1") {
		t.Error("process 1 is root's")
	}
	if trustedOwner(Env{Root: "/"}, "/proc/self/") {
		t.Error("this test's own process was taken for root's")
	}
}
