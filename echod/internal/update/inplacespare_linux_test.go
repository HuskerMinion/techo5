package update

import (
	"os"
	"path/filepath"
	"testing"
)

// The check before a whole tarball is downloaded counts what the install after it does: the other slot
// emptied, and the files the two slots share the running slot's own by then (#1293).
func TestAnInPlaceUpdateCountsTheSpareSlotBeforeTheDownload(t *testing.T) {
	const tarball, unpacked = 40000, 90000
	for _, c := range []struct {
		name               string
		free               int64
		spare, own, shared int
		refused            bool
	}{
		{name: "room for the download only with the spare emptied", free: 40000, spare: 40000, own: 47000},
		{name: "a running slot that shares files", free: 60000, spare: 20000, own: 20000, shared: 45000},
		{name: "too little even so", free: 5000, spare: 20000, own: 47000, refused: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			rig := newOneStoreRig(t, oneStoreOpts{booted: "a", active: "a", stateA: "good", stateB: "good", otherBytes: c.spare})
			flag := filepath.Join(rig.dir, "flag")
			slots := filepath.Join(rig.root, "slots")
			for p, n := range map[string]int{flag: 0, filepath.Join(slots, "a", "own"): c.own, filepath.Join(slots, "a", "shared"): c.shared} {
				if err := os.WriteFile(p, make([]byte, n), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Link(filepath.Join(slots, "a", "shared"), filepath.Join(slots, "b", "shared")); err != nil {
				t.Fatal(err)
			}
			set(t, &inPlaceFlag, flag)
			set(t, &freeAt, func(string) int64 { return c.free })
			if err := inPlaceWouldRefuse(tarball, 0, unpacked); (err != nil) != c.refused {
				t.Errorf("inPlaceWouldRefuse: %v, want refused %v", err, c.refused)
			}
		})
	}
}

// Only an Echo with both systems on the data partition is told it keeps Fire OS.
func TestSharesStorageWithFireOS(t *testing.T) {
	rig := newOneStoreRig(t, oneStoreOpts{booted: "a", active: "a", stateA: "good", stateB: "good"})
	want := !inPlaceGuide().oneCopy
	if got := SharesStorageWithFireOS(); got != want {
		t.Errorf("both systems in one store: %v, want %v", got, want)
	}
	if err := os.WriteFile(filepath.Join(rig.root, "slot-volumes"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if SharesStorageWithFireOS() {
		t.Error("systems on volumes of their own: said to share")
	}
	os.Remove(filepath.Join(rig.root, "slot-volumes"))
	set(t, &inPlaceBoard, false)
	if SharesStorageWithFireOS() {
		t.Error("a board that always has two slots: said to share")
	}
}
