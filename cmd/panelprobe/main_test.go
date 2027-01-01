//go:build linux

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMT8163Gate(t *testing.T) {
	orig := compatiblePath
	t.Cleanup(func() { compatiblePath = orig })

	cases := []struct {
		name string
		data []byte
		want bool
	}{
		{name: "exact entry", data: []byte("amzn,checkers\x00mediatek,mt8163\x00"), want: true},
		{name: "variant suffix", data: []byte("mediatek,mt8163-evb\x00"), want: true},
		{name: "board name only (crown)", data: []byte("amzn,crown-pvt\x00"), want: true},
		{name: "different SoC", data: []byte("amzn,brownie\x00mediatek,mt8512\x00"), want: false},
		{name: "split across NUL", data: []byte("mediatek,\x00mt8163\x00"), want: false},
		{name: "empty file", data: nil, want: false},
	}

	dir := t.TempDir()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(dir, "compatible")
			if err := os.WriteFile(p, tc.data, 0o644); err != nil {
				t.Fatal(err)
			}
			compatiblePath = p
			if got := mt8163(); got != tc.want {
				t.Errorf("mt8163() = %v, want %v", got, tc.want)
			}
		})
	}

	t.Run("missing file", func(t *testing.T) {
		compatiblePath = filepath.Join(dir, "does-not-exist")
		if mt8163() {
			t.Error("mt8163() = true for missing compatible file, want false")
		}
	})

	t.Run("refuses all ioctl commands on non-MT8163", func(t *testing.T) {
		p := filepath.Join(dir, "non-mt8163")
		if err := os.WriteFile(p, []byte("amzn,brownie\x00mediatek,mt8512\x00"), 0o644); err != nil {
			t.Fatal(err)
		}
		compatiblePath = p
		for _, args := range [][]string{
			{"show"},
			{"clock", "lp"},
			{"porch", "16", "20"},
			{"hporch", "20", "30"},
			{"show", "diff-hsd"},
			{"preset", "hsd-c6"},
			{"dcs", "C6:21"},
			{"watch"},
		} {
			if code := run(args); code != 1 {
				t.Errorf("run(%v) on non-MT8163 = %d, want 1", args, code)
			}
		}
	})
}
