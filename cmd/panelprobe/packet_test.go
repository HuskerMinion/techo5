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

// Every preset parses, and each ends back on page 0 so later commands reach the normal registers.
func TestPresetsParseAndEndOnPageZero(t *testing.T) {
	for name, cmds := range presets {
		for _, c := range cmds {
			if _, _, err := parseCmd(c); err != nil {
				t.Errorf("%s: %v", name, err)
			}
		}
		if cmds[len(cmds)-1] != "FF:77,01,00,00,00" {
			t.Errorf("%s does not end on page 0", name)
		}
	}
}
