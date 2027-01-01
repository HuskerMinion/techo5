package timezone

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func statusDir(t *testing.T) string {
	dir := t.TempDir()
	ws, wd, wo, we := serverFile, dhcpServersFile, ntpOKFile, ntpErrFile
	t.Cleanup(func() { serverFile, dhcpServersFile, ntpOKFile, ntpErrFile = ws, wd, wo, we })
	serverFile = filepath.Join(dir, "ntp-server")
	dhcpServersFile = filepath.Join(dir, "ntp-dhcp")
	ntpOKFile = filepath.Join(dir, "ntp-ok")
	ntpErrFile = filepath.Join(dir, "ntp-err")
	return dir
}

func put(t *testing.T, path, s string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

// What the network offers is read as addresses only, at most four: the shell hands the file to ntpd.
// Unusable addresses never use up one of the four, and the shell's t5_ntp_ip says the same.
func TestDHCPServersDropUnusableAddresses(t *testing.T) {
	statusDir(t)
	put(t, dhcpServersFile, "0.0.0.0\n0.1.2.3\n224.0.0.1\n255.255.255.255\n127.0.0.1\n256.1.1.1\n01.2.3.4\n1.2.3\n192.0.2.1\n192.0.2.2\n223.255.255.254\n198.51.100.1\n198.51.100.2\n")
	want := []string{"192.0.2.1", "192.0.2.2", "223.255.255.254", "198.51.100.1"}
	if got := DHCPServers(); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

// The default list is the board's own: a Dot's ends at 1.pool.ntp.org, the others' at 2.pool.ntp.org.
func TestDefaultServersEndWhereTheBoardsListEnds(t *testing.T) {
	got := defaultServers
	if len(got) < 4 || got[0] != "time.cloudflare.com" || got[3] != "1.pool.ntp.org" {
		t.Fatalf("got %v", got)
	}
	hasLast := len(got) == 5 && got[4] == "2.pool.ntp.org"
	if hasLast != (len(boardDefaultServers) == 1) {
		t.Fatalf("got %v with board tail %v", got, boardDefaultServers)
	}
}

func TestDHCPServersKeepAddressesOnly(t *testing.T) {
	statusDir(t)
	put(t, dhcpServersFile, "192.0.2.1\n-q\n0.0.0.0\nntp.example\n224.0.0.1\n198.51.100.7 2001:db8::1\n192.0.2.9\n192.0.2.10\n192.0.2.11\n")
	want := []string{"192.0.2.1", "198.51.100.7", "192.0.2.9", "192.0.2.10"}
	if got := DHCPServers(); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

// A server set on the page wins, then the network's, then the internet's.
func TestPeersPrefersSetThenDHCPThenDefault(t *testing.T) {
	statusDir(t)
	if s, from := Peers(); from != FromDefault || len(s) == 0 || s[0] != "time.cloudflare.com" {
		t.Fatalf("nothing set: %v %s", s, from)
	}
	put(t, dhcpServersFile, "192.0.2.1\n")
	if s, from := Peers(); from != FromDHCP || !reflect.DeepEqual(s, []string{"192.0.2.1"}) {
		t.Fatalf("offered: %v %s", s, from)
	}
	put(t, serverFile, "ntp.lan\n")
	if s, from := Peers(); from != FromSetHere || !reflect.DeepEqual(s, []string{"ntp.lan"}) {
		t.Fatalf("set here: %v %s", s, from)
	}
}

func TestStatusReadsLastSyncAndLastError(t *testing.T) {
	statusDir(t)
	if st := Status(); st.Synced || st.Err != "" {
		t.Fatalf("no files: %+v", st)
	}
	put(t, ntpOKFile, "1766200000 0.0123\n")
	put(t, ntpErrFile, "1766203600 lost\n")
	st := Status()
	if !st.Synced || !st.At.Equal(time.Unix(1766200000, 0)) || st.Offset != 0.0123 || st.Err != ErrLost || !st.ErrAt.Equal(time.Unix(1766203600, 0)) {
		t.Fatalf("got %+v", st)
	}
	put(t, ntpErrFile, "1766203600 <script>\n")
	if st := Status(); st.Err != "" {
		t.Fatalf("an unknown reason is dropped: %+v", st)
	}
}

func TestFormatOffset(t *testing.T) {
	for in, want := range map[float64]string{0.0123: "+12 ms", -0.0004: "-0 ms", -0.25: "-250 ms", 2.34: "+2.3 s", -61.04: "-61.0 s"} {
		if got := FormatOffset(in); got != want {
			t.Errorf("FormatOffset(%v) = %q, want %q", in, got, want)
		}
	}
}
