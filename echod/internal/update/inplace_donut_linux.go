//go:build linux && dot && donut

package update

import "github.com/HuskerMinion/techo5/echod/internal/layout"

// The Echo Dot 3rd gen's 2019 refresh (crumpet) runs the Dot 3's build and root filesystem, but its store
// has room for one whole slot, where the Dot 3 of 2018 and the Echo Input hold two on their eMMC. A second
// one fits where it shares the files that did not change, which is how a delta update builds it. It has
// 256 MB of memory, about 180 of them available: the daemon's blob (about 17 MB) has to be held there all the
// same, since the store has no room to spool it beside the new slot.
//
// Its store is UBIFS with zlib, where an update of 45.7 MB of files was measured at 23.7 MB of flash and the
// whole tree works out at 55 in 100: crumpetRatio stands in for the ubifsRatio fsRatio takes elsewhere, since
// its store is the tightest of all and its second update has little to spare.
//
// crumpetCredit is what it counts on from emptying a slot. One at 80 was 1.4 MB short on paper for an update that
// then went in with 21 MB to spare: its slot was worked out at 33.0 MB and gave back about 32.0 (techo5-dot#189).
const (
	crumpetRatio  = 0.6
	crumpetCredit = 85
)

func init() {
	inPlaceForCrumpet(layout.Crumpet())
	inPlaceForDoebrite(layout.Doebrite())
}

// inPlaceForDoebrite is what differs on the one with a clock (doebrite), after inPlaceForCrumpet: it takes only a
// release made for it, and has a guide and an installer of its own.
func inPlaceForDoebrite(doebrite bool) {
	if doebrite {
		inPlaceSuffix, markedBoard = "-doebrite", "doebrite"
	}
}

func inPlaceForCrumpet(crumpet bool) {
	if crumpet {
		plain := fsRatio
		fsRatio = func(path string) float64 {
			if r := plain(path); r >= 1 {
				return r // not UBIFS
			}
			return crumpetRatio
		}
		inPlaceBoard, inPlaceSuffix, deltaBoard, markedBoard = true, "-crumpet", true, "crumpet"
		memFloor = 100 << 20
		creditShare = crumpetCredit
	}
}
