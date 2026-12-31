//go:build linux && dot && donut

package update

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/update/delta"
)

// The 2019 Echo Dot 3rd gen updates in place from the build it shares with the 2018 one, which keeps the
// A/B install.
func TestOnlyTheCrumpetUpdatesInPlace(t *testing.T) {
	set(t, &inPlaceBoard, inPlaceBoard)
	set(t, &inPlaceSuffix, inPlaceSuffix)
	set(t, &deltaBoard, deltaBoard)
	set(t, &markedBoard, markedBoard)
	set(t, &memFloor, memFloor)
	set(t, &fsRatio, fsRatio)
	set(t, &creditShare, creditShare)
	set(t, &memAvailable, func() int64 { return 160 << 20 })
	set(t, &storeDir, t.TempDir())
	root := filepath.Join(storeDir, "techo5")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".techo5-store"), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	inPlaceForCrumpet(false)
	if blobInMemory(17 << 20) {
		t.Error("the 2018 Dot 3's memory floor moved")
	}
	if inPlaceBoard || deltaBoard || tarballDir() != rootfsDir {
		t.Errorf("the 2018 Dot 3: inPlaceBoard %v, tarball in %q; want the A/B install and %q", inPlaceBoard, tarballDir(), rootfsDir)
	}

	inPlaceForCrumpet(true)
	if !inPlaceBoard || !deltaBoard {
		t.Fatalf("the 2019 Dot 3: inPlaceBoard %v, deltaBoard %v; want both", inPlaceBoard, deltaBoard)
	}
	if !blobInMemory(17 << 20) {
		t.Error("the daemon's blob is spooled to a store with no room for it")
	}
	// Inside the store, so that staging it for the ramdisk is a rename.
	if got, want := tarballDir(), filepath.Join(root, "incoming"); got != want {
		t.Errorf("tarballDir %q, want %q", got, want)
	}
	if g := noRoomGuide(); !strings.Contains(g, "install-crumpet.md") {
		t.Errorf("noRoomGuide %q does not name the crumpet's guide", g)
	}

	inPlaceForDoebrite(false)
	if markedBoard != "crumpet" {
		t.Errorf("without a clock it looks for the mark %q, want crumpet", markedBoard)
	}
	// With a clock: the same updates, but only of a release made for it.
	inPlaceForDoebrite(true)
	if !inPlaceBoard || !deltaBoard || markedBoard != "doebrite" {
		t.Errorf("with a clock: inPlaceBoard %v, deltaBoard %v, mark %q", inPlaceBoard, deltaBoard, markedBoard)
	}
	if g := noRoomGuide(); !strings.Contains(g, "install-doebrite.md") {
		t.Errorf("noRoomGuide %q does not name the doebrite's guide", g)
	}
}

// The crumpet's second update, with the sizes measured on one after its first, and a second large program
// (techo5-librespot) changed as well as the daemon: it fits once the other slot is emptied, which three
// quarters, counted everywhere once, would not say.
func TestTheCrumpetsSecondUpdateFits(t *testing.T) {
	set(t, &inPlaceBoard, inPlaceBoard)
	set(t, &inPlaceSuffix, inPlaceSuffix)
	set(t, &deltaBoard, deltaBoard)
	set(t, &markedBoard, markedBoard)
	set(t, &memFloor, memFloor)
	set(t, &fsRatio, func(path string) float64 {
		if strings.HasPrefix(path, "/ubifs") {
			return 0.75
		}
		return 1
	})
	set(t, &creditShare, creditShare)
	set(t, &flashEstimate, func(string) int64 { return 18_291_148 })

	const free = 35_278_848
	plan := &delta.Plan{WriteBytes: 45_745_442 + 9_670_944, Fetched: 6, Linked: 1069, Copied: 116}
	sp := spareSlot{root: "/ubifs", name: "a", dir: "/ubifs/slots/a", size: 45_879_359}

	if _, err := deltaWhere(free, "/ubifs/slots", plan, 0, sp); err == nil {
		t.Error("it fits at three quarters: crumpetRatio is not needed")
	}
	inPlaceForCrumpet(true)
	if emptyFirst, err := deltaWhere(free, "/ubifs/slots", plan, 0, sp); err != nil || !emptyFirst {
		t.Errorf("emptyFirst %v, err %v; want it to fit once slot a is emptied", emptyFirst, err)
	}
	if r := fsRatio("/ext4"); r != 1 {
		t.Errorf("a store that does not compress counts %v, want 1", r)
	}
}

// The update of techo5-dot#189, with the sizes from its log: both slots full, refused for 1.4 MB, and in with
// 21 MB to spare once the other slot was removed by hand. What the slot is counted on for stays under what it
// gave back.
func TestTheCrumpetsRefusedUpdateFits(t *testing.T) {
	set(t, &inPlaceBoard, inPlaceBoard)
	set(t, &inPlaceSuffix, inPlaceSuffix)
	set(t, &deltaBoard, deltaBoard)
	set(t, &markedBoard, markedBoard)
	set(t, &memFloor, memFloor)
	set(t, &creditShare, creditShare)
	set(t, &fsRatio, func(string) float64 { return ubifsRatio })
	const (
		free     = 20_418_560
		needed   = 48_203_061
		worked   = 26_362_604 * 5 / 4 // the slot's files, which the log had at four fifths
		gaveBack = 30_500 << 10       // 19.5 to 50.0 MiB free
	)
	set(t, &flashEstimate, func(string) int64 { return creditOf(worked) })
	sp := spareSlot{root: "/ubifs", name: "a", dir: "/ubifs/slots/a", size: 57_000_000}

	inPlaceForCrumpet(true)
	plan := &delta.Plan{}
	plan.WriteBytes = int64((needed - deltaNeed("/ubifs/slots", plan, 0)) * 10 / 6)
	if n := deltaNeed("/ubifs/slots", plan, 0); n < needed-1 || n > needed+1 {
		t.Fatalf("the plan needs %d, want %d", n, needed)
	}
	if emptyFirst, err := deltaWhere(free, "/ubifs/slots", plan, 0, sp); err != nil || !emptyFirst {
		t.Errorf("emptyFirst %v, err %v; want it to fit once slot a is emptied", emptyFirst, err)
	}
	if c := spareFreed(sp); c > gaveBack {
		t.Errorf("counted on %d from a slot that gave back %d", c, gaveBack)
	}
	creditShare = creditMost
	if _, err := deltaWhere(free, "/ubifs/slots", plan, 0, sp); err == nil {
		t.Error("it fits at the other boards' share: crumpetCredit is not needed")
	}
}
