//go:build linux

package main

import (
	"reflect"
	"testing"
)

// The packing must match what the MediaTek panel drivers hand dsi_set_cmdq: 0x00110500 is sleep out,
// a one-parameter write is 0x15, and a long write is a 0x39 header with the byte count, then the
// bytes little-endian.
func TestPacketMatchesTheVendorDrivers(t *testing.T) {
	for _, tc := range []struct {
		cmd    byte
		params []byte
		want   []uint32
	}{
		{0x11, nil, []uint32{0x00110500}},
		{0xC6, []byte{0x21}, []uint32{0x21C61500}},
		{0xFF, []byte{0x77, 0x01, 0x00, 0x00, 0x10}, []uint32{0x00063902, 0x000177FF, 0x00001000}},
	} {
		got, err := packet(tc.cmd, tc.params)
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("packet(%#x, % x) = %#x, %v; want %#x", tc.cmd, tc.params, got, err, tc.want)
		}
	}
}

// Every preset parses, starts on its own page and ends back on page 0 so later commands reach the
// normal registers; the batches are the ones v1.6.73 sent.
func TestPresetsParseAndEndOnPageZero(t *testing.T) {
	for name, p := range presets {
		cmds := p.cmds()
		for _, c := range cmds {
			if _, _, err := parseCmd(c); err != nil {
				t.Errorf("%s: %v", name, err)
			}
		}
		if cmds[len(cmds)-1] != "FF:77,01,00,00,00" {
			t.Errorf("%s does not end on page 0", name)
		}
	}
	for name, want := range map[string][]string{
		"hsd-c6":    {"FF:77,01,00,00,10", "C6:21", "FF:77,01,00,00,00"},
		"hsd-bb-c0": {"FF:77,01,00,00,11", "BB:00", "C0:09", "FF:77,01,00,00,00"},
	} {
		if got := presets[name].cmds(); !reflect.DeepEqual(got, want) {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
}

// Values typed with 0x, or wrong, are read strictly: 0xC6 is 0xC6, never 0x00, and a ':' with nothing
// after it is refused rather than sent as a write with no parameters.
func TestParseCmdIsStrict(t *testing.T) {
	if c, p, err := parseCmd("0xC6:0x21"); err != nil || c != 0xC6 || len(p) != 1 || p[0] != 0x21 {
		t.Errorf("0xC6:0x21 = %#x % x %v", c, p, err)
	}
	for _, bad := range []string{"C6g", "C6:", "C6:2G", "", "1C6", "C6:21,"} {
		if _, _, err := parseCmd(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}
