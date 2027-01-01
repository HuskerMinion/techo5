package wifi

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The names tools/test_ipv6_private.py gives the shell's t5_dhcp_name, with what both must send: the
// client the daemon starts sends what the boot's does.
var dhcpNameCases = []struct{ file, want string }{
	{"Kitchen\n", "kitchen"},
	{"Anna's room\n", "anna-s-room"},
	{"Küche\n", "k-che"},
	{"厨房\n", "techo5"},
	{"living_room\n", "living-room"},
	{"--Bad--Name--\n", "bad-name"},
	{"", "techo5"},
	{"Living Room 2\n", "living-room-2"},
	{"x; reboot\n", "x-reboot"},
	{"$(reboot)\n", "reboot"},
	{"`id` -F evil\n", "id-f-evil"},
	{"Hall\r\n", "hall"},
	{"Kitchen\nsecond line\n", "kitchen"},
	// Cut to 63 before the end's "-" goes: 62 letters and " b" is 62 letters, "-" and b, cut to the
	// 62 letters and the "-".
	{strings.Repeat("a", 62) + " b\n", strings.Repeat("a", 62)},
	{strings.Repeat("a", 70) + "\n", strings.Repeat("a", 63)},
}

func TestTheDHCPHostnameIsTheShellsLabel(t *testing.T) {
	if len(dhcpNameCases) != 15 {
		t.Fatalf("%d cases, the shell's test has 15", len(dhcpNameCases))
	}
	dir := t.TempDir()
	wn := dhcpNameFile
	t.Cleanup(func() { dhcpNameFile = wn })
	dhcpNameFile = filepath.Join(dir, "name")
	for _, c := range dhcpNameCases {
		if err := os.WriteFile(dhcpNameFile, []byte(c.file), 0o644); err != nil {
			t.Fatal(err)
		}
		got := dhcpHostname()
		if got != c.want {
			t.Errorf("name %q sends %q, want %q", c.file, got, c.want)
		}
		if len(got) > 63 || strings.Trim(got, "abcdefghijklmnopqrstuvwxyz0123456789-") != "" ||
			strings.HasPrefix(got, "-") || strings.HasSuffix(got, "-") {
			t.Errorf("name %q sends %q, not a DNS label", c.file, got)
		}
	}
	// A device with no name file at all.
	if err := os.Remove(dhcpNameFile); err != nil {
		t.Fatal(err)
	}
	if got := dhcpHostname(); got != "techo5" {
		t.Errorf("no name file sends %q, want techo5", got)
	}
}
