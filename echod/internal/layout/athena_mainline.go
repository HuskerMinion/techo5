//go:build !dot && !spot && !panel

package layout

import "os"

// The 2nd gen Show 8 can also run a mainline 64-bit kernel of TECHO5's own (tools/linux/athena/kernel)
// instead of Amazon's 32-bit 4.4 one. The board is the same and the device tree keeps Amazon's root
// compatible, so Board still reads athena; what changes is every driver's name. AthenaMainline
// tells the two apart, from the kernel's release alone, so it holds from the first moment of boot.
var athenaMainline = Board == boardAthena && mainlineRelease(kernelRelease())

// AthenaMainline is whether this is the 2nd gen Show 8 on TECHO5's mainline kernel.
func AthenaMainline() bool { return athenaMainline }

// cronosMainline is the same question for the 2nd gen Show 5, whose vendor kernel is LineageOS's 4.9.
var cronosMainline = Board == boardCronos && mainlineRelease(kernelRelease())

// CronosMainline is whether this is the 2nd gen Show 5 on a mainline kernel.
func CronosMainline() bool { return cronosMainline }

// checkersMainline is the same question for the 1st gen Show 5, also on LineageOS's 4.9.
var checkersMainline = Board == boardCheckers && mainlineRelease(kernelRelease())

// CheckersMainline is whether this is the 1st gen Show 5 on a mainline kernel.
func CheckersMainline() bool { return checkersMainline }

// crownMainline is the same question for the 1st gen Show 8, also on LineageOS's 4.9.
var crownMainline = Board == boardCrown && mainlineRelease(kernelRelease())

// CrownMainline is whether this is the 1st gen Show 8 on a mainline kernel.
func CrownMainline() bool { return crownMainline }

// ShowMainline is whether this is a Show 5 or the 1st gen Show 8 on a mainline kernel: what follows from TECHO5's 6.18
// kernel on MT8163, not from any board's parts. A difference in parts (the 2nd gen's MAX98396, the
// 1st gen's RT5616) asks CronosMainline, CheckersMainline or CrownMainline by name.
func ShowMainline() bool { return cronosMainline || checkersMainline || crownMainline }

// boardIdme, where a board of this build sets it, answers for idme on a board that has none of its
// own, in place of everything below: its stand-in for a field, or false. Nil on every board here.
var boardIdme func(name string) (string, bool)

// idmeFallback reads one idme field from the eMMC where /proc/idme is missing. On the Skylight,
// which has no idme at all, only the MAC has a stand-in (skylight.go).
func idmeFallback(name string) (string, bool) {
	if boardIdme != nil {
		return boardIdme(name)
	}
	if Skylight() {
		if name == "mac_addr" {
			return skylightMAC()
		}
		return "", false
	}
	if !athenaMainline && !cronosMainline && !checkersMainline && !crownMainline {
		return "", false
	}
	b, err := os.ReadFile(idmeBootArea)
	if err != nil {
		return "", false
	}
	return parseIdme(b, name)
}
