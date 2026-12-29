//go:build !dot && !spot && !panel

package mic

import (
	"errors"
	"testing"
)

func TestIvyMicBits(t *testing.T) {
	for _, c := range []struct {
		name  string
		table []byte
		bits  int
	}{
		{"16-bit DSP", []byte{0, 0, 1, 1, 0x1b, 0x40}, 16},
		{"32-bit I2S", []byte{0, 0, 1, 1, 0x1b, 0x30}, 32},
		{"the last write counts", []byte{0, 0, 0x1b, 0x30, 0x1b, 0x40}, 16},
		{"another page's register is not it", []byte{0, 0, 0x1b, 0x30, 0, 1, 0x1b, 0x40}, 32},
		{"only on another page", []byte{0, 1, 0x1b, 0x30}, 0},
		{"no interface write", []byte{0, 0, 1, 1}, 0},
		{"16-bit I2S is neither firmware's", []byte{0, 0, 0x1b, 0x00}, 0},
		{"24 bits", []byte{0, 0, 0x1b, 0x20}, 0},
		{"empty", nil, 0},
	} {
		got, err := ivyMicBits(c.table)
		if got != c.bits || (err == nil) != (c.bits != 0) {
			t.Errorf("%s: %d, %v; want %d", c.name, got, err, c.bits)
		}
	}
}

func TestIvyTableSetsTheCapturesWidth(t *testing.T) {
	k := ivyKernel
	k.setTable([]byte{0, 0, 0x1b, 0x30}, nil)
	if k.micBits != 32 || k.micFull != 1<<31 {
		t.Errorf("retail: %d bits, full %v", k.micBits, k.micFull)
	}
	k.setTable([]byte{0, 0, 0x1b, 0x40}, nil)
	if k.micBits != 16 || k.micFull != 1<<15 {
		t.Errorf("factory: %d bits, full %v", k.micBits, k.micFull)
	}
	k = ivyKernel
	k.setTable(nil, errors.New("no file"))
	if k.micBits != 16 || k.micFull != 1<<15 {
		t.Errorf("no table: %d bits, full %v", k.micBits, k.micFull)
	}
}
