//go:build !dot

package display

import "testing"

// The Connections card shows the first stable IPv6 address under the Wi-Fi row, read only, and no row
// without one (#1063).
func TestIPv6Row(t *testing.T) {
	find := func(rows []settingRow) (settingRow, bool) {
		for _, r := range rows {
			if r.label == "IPv6 address" {
				return r, true
			}
		}
		return settingRow{}, false
	}
	if _, ok := find(connectionRows(sheetView{})); ok {
		t.Error("a row without an IPv6 address")
	}
	rows := connectionRows(sheetView{st: settings{ipv6: "fd00::a1b2"}})
	r, ok := find(rows)
	if !ok || r.sub != "fd00::a1b2" || r.kind != ctlValue || r.id != "" {
		t.Errorf("got %+v %v", r, ok)
	}
	if rows[1].label != "IPv6 address" {
		t.Errorf("not under the Wi-Fi row: %q", rows[1].label)
	}

	was := ipv6Addresses
	t.Cleanup(func() { ipv6Addresses = was })
	ipv6Addresses = func() []string { return []string{"fd00::1", "2001:db8::1"} }
	if got := firstIPv6(); got != "fd00::1" {
		t.Errorf("firstIPv6 = %q", got)
	}
	ipv6Addresses = func() []string { return nil }
	if got := firstIPv6(); got != "" {
		t.Errorf("firstIPv6 with none = %q", got)
	}
}
