//go:build !dot && !spot && !panel

package layout

import (
	"os"
	"path/filepath"
	"testing"
)

// The 6.18 device trees name their board, which wins over the command line and over the guess made
// where there is no panel name. The lists are the root compatibles of tools/linux/mt8163/kernel/dts.
func TestShowBoardFromTheMainlineTree(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "amazon-gating")
	here := t.TempDir()
	for _, c := range []struct {
		name, cmdline, gating string
		compatible            []string
		want                  string
	}{
		{"checkers, no panel name, no gating", "console=ttyS0", gone, []string{"amazon,checkers", "amzn,checkers", "mediatek,mt8163"}, boardCheckers},
		{"checkers over a panel name", "lcm=1-st7701s_wsvga_dsi_vdo_cronos_st_truly", gone, []string{"amazon,checkers"}, boardCheckers},
		{"cronos, gating present", "console=ttyS0", here, []string{"amazon,cronos", "mediatek,mt8163"}, boardCronos},
		{"crown", "console=ttyS0", here, []string{"amazon,crown", "mediatek,mt8163"}, boardCrown},
		{"a name that only starts the same", "lcm=1-x_crown_y", gone, []string{"amazon,checkersx"}, boardCrown},
	} {
		if got := showBoard(c.cmdline, c.gating, c.compatible); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// checkers on 6.18 has no /proc/idme either; on 4.9 it has, and the eMMC is not read. ShowMainline is
// a Show 5 or the 1st gen Show 8 on a mainline kernel, and nothing else.
func TestCheckersMainline(t *testing.T) {
	img := filepath.Join(t.TempDir(), "boot1")
	if err := os.WriteFile(img, fakeIdme("serial", "TESTSERIAL0001"), 0o644); err != nil {
		t.Fatal(err)
	}
	defer func(p string, a, c, k, w bool) {
		idmeBootArea, athenaMainline, cronosMainline, checkersMainline, crownMainline = p, a, c, k, w
	}(idmeBootArea, athenaMainline, cronosMainline, checkersMainline, crownMainline)
	idmeBootArea = img
	for _, tc := range []struct{ athena, cronos, checkers, crown bool }{
		{}, {athena: true}, {cronos: true}, {checkers: true}, {crown: true},
	} {
		athenaMainline, cronosMainline, checkersMainline, crownMainline = tc.athena, tc.cronos, tc.checkers, tc.crown
		if got, want := ShowMainline(), tc.cronos || tc.checkers || tc.crown; got != want {
			t.Errorf("%+v: ShowMainline = %v, want %v", tc, got, want)
		}
		if CheckersMainline() != tc.checkers || CronosMainline() != tc.cronos || CrownMainline() != tc.crown {
			t.Errorf("%+v: CheckersMainline = %v, CronosMainline = %v, CrownMainline = %v", tc, CheckersMainline(), CronosMainline(), CrownMainline())
		}
		_, ok := idmeFallback("serial")
		if want := tc.athena || tc.cronos || tc.checkers || tc.crown; ok != want {
			t.Errorf("%+v: idmeFallback ok = %v, want %v", tc, ok, want)
		}
	}
}
