package redact

import (
	"strings"
	"testing"
)

// A kernel command line in a crash record carries the unit's serial, its MACs without colons and its
// idme values: the values go, the names stay so the line still reads.
func TestBootArgumentIDsGo(t *testing.T) {
	line := "[    0.000000] Kernel command line: console=ttyS0,921600n1 androidboot.serialno=G0K0AB12345678CD " +
		"wifimac=0a1b2c3d4e5f btmac=0A1B2C3D4E60 idme.board_id=0123456789 androidboot.hardware=mt8163"
	got := New().Text(line)
	for _, leak := range []string{"G0K0AB12345678CD", "0a1b2c3d4e5f", "0A1B2C3D4E60", "0123456789"} {
		if strings.Contains(got, leak) {
			t.Errorf("%q got out:\n%s", leak, got)
		}
	}
	for _, keep := range []string{"androidboot.serialno=<hwid-", "wifimac=<hwid-", "btmac=<hwid-", "idme.board_id=<hwid-",
		"console=ttyS0,921600n1", "androidboot.hardware=mt8163"} {
		if !strings.Contains(got, keep) {
			t.Errorf("lacks %q:\n%s", keep, got)
		}
	}
}

// A quoted value goes as well.
func TestQuotedBootIDsGo(t *testing.T) {
	got := New().Text(`serial="G0K0AB12345678CD" idme.foo='0123456789'`)
	for _, leak := range []string{"G0K0AB12345678CD", "0123456789"} {
		if strings.Contains(got, leak) {
			t.Errorf("%q got out: %s", leak, got)
		}
	}
}

// The MAC keys the idme and the bootloader really use go too, whatever is around "mac" in the name.
func TestIdmeMACKeysGo(t *testing.T) {
	line := "bt_mac_addr=0a1b2c3d4e61 wifi_mac_addr=0a1b2c3d4e62 nmacaddr=0a1b2c3d4e63 androidboot.btmacaddr=0A1B2C3D4E64"
	got := New().Text(line)
	for _, leak := range []string{"0a1b2c3d4e61", "0a1b2c3d4e62", "0a1b2c3d4e63", "0A1B2C3D4E64"} {
		if strings.Contains(got, leak) {
			t.Errorf("%q got out: %s", leak, got)
		}
	}
	for _, keep := range []string{"bt_mac_addr=<hwid-", "wifi_mac_addr=<hwid-", "nmacaddr=<hwid-", "androidboot.btmacaddr=<hwid-"} {
		if !strings.Contains(got, keep) {
			t.Errorf("lacks %q: %s", keep, got)
		}
	}
}
