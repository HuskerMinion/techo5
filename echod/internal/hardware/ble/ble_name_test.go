package ble

import "testing"

// Name reads the complete local name, or else the shortened one, from an advertisement's data; Printed
// writes the address first byte first.
func TestAnAdvertisementsNameAndAddress(t *testing.T) {
	a := Advertisement{Address: [6]byte{0x05, 0x04, 0x03, 0x02, 0x01, 0xD0},
		Data: []byte{2, 0x01, 0x06, 4, 0x08, 'E', 'S', '-', 9, 0x09, 'E', 'S', '-', 'S', 'N', 'G', '0', '1'}}
	if got := a.Name(); got != "ES-SNG01" {
		t.Errorf("Name = %q, want the complete name", got)
	}
	if got := a.Printed(); got != "D0:01:02:03:04:05" {
		t.Errorf("Printed = %q", got)
	}
	short := Advertisement{Data: []byte{4, 0x08, 'E', 'S', '-'}}
	if got := short.Name(); got != "ES-" {
		t.Errorf("Name = %q, want the shortened name", got)
	}
	if got := (Advertisement{Data: []byte{5, 0x09, 'a'}}).Name(); got != "" {
		t.Errorf("Name of a cut-off field = %q, want none", got)
	}
}
