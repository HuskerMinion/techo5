//go:build linux

package update

import (
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/update/delta"
)

// testEchodSize, when set, makes the test rootfs's echod that many bytes that do not compress, so a test
// can stand in the Dot 5's 44 MB echod at a scale a test writes quickly.
var testEchodSize int

func testEchod(version string) string {
	if testEchodSize == 0 {
		return "echod " + version
	}
	r := rand.New(rand.NewPCG(uint64(len(version)), 7))
	b := make([]byte, testEchodSize)
	for i := range b {
		b[i] = byte(r.Uint32())
	}
	return string(b)
}

// ubifsModel stands in for the store's UBIFS as the Dot 5 bench measured it: data written and not yet
// synced holds its whole size (uncompressed) until it is written, and takes ratio of it once it is;
// emptying the spare slot gives back what its tree took (spareFlash), not its apparent bytes.
type ubifsModel struct {
	mu         sync.Mutex
	base       int64   // free before the build
	ratio      float64 // what written data takes
	used       int64   // what synced data takes
	reserved   int64   // written, not yet synced
	releases   bool    // false: a sync does not give the reservation back (the control)
	spareDir   string
	spareFlash int64
	gone       bool
}

func (m *ubifsModel) free(string) int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	f := m.base - m.used - m.reserved
	if _, err := os.Lstat(m.spareDir); err != nil {
		m.gone = true // once emptied, what it held stays given back, whatever later takes its name
	}
	if m.gone {
		f += m.spareFlash
	}
	return f
}

type modelFile struct {
	m       *ubifsModel
	f       *os.File
	pending int64
}

func (f *modelFile) Write(p []byte) (int, error) {
	f.m.mu.Lock()
	f.m.reserved += int64(len(p))
	f.m.mu.Unlock()
	f.pending += int64(len(p))
	return f.f.Write(p)
}

func (f *modelFile) Sync() error {
	if f.m.releases {
		f.m.mu.Lock()
		f.m.reserved -= f.pending
		f.m.used += int64(float64(f.pending) * f.m.ratio)
		f.m.mu.Unlock()
		f.pending = 0
	}
	return f.f.Sync()
}

func (f *modelFile) Close() error { return f.f.Close() }

// modelRig is newDeltaRig with a 640 KiB echod, the build's room scaled to it, and the store's free
// space from the model.
func modelRig(t *testing.T, base int64) (*deltaRig, *ubifsModel) {
	t.Helper()
	set(t, &testEchodSize, 640<<10)
	rig := newDeltaRig(t, "v1.9.0")
	set(t, &slotMargin, int64(16<<10))
	set(t, &deltaSyncEvery, int64(16<<10))
	set(t, &deltaRoomEvery, int64(4<<10))
	set(t, &fsRatio, func(string) float64 { return 0.75 })
	set(t, &memAvailable, func() int64 { return 1 << 30 })
	m := &ubifsModel{base: base, ratio: 0.5, releases: true, spareDir: filepath.Join(rig.root, "slots", "b")}
	set(t, &freeAt, m.free)
	set(t, &deltaCreate, func(r *os.Root, name string) (delta.File, error) {
		f, err := r.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return nil, err
		}
		return &modelFile{m: m, f: f}, nil
	})
	return rig, m
}

// Bench case d1: the other slot holds the previous release, a delta-built tree of 640 KiB that took 288
// KiB (its record says so), and the store is short. Counted by its apparent bytes the build seemed to
// fit, the slot was emptied, and the build then failed for room: the previous release lost, nothing
// installed. Now the slot is given up only when the conservative bound says the build fits, and here it
// does not: nothing is removed.
func TestBenchD1TheRollbackSlotIsNotGivenUpOnApparentBytes(t *testing.T) {
	rig, m := modelRig(t, 300<<10)
	b := filepath.Join(rig.root, "slots", "b")
	os.MkdirAll(filepath.Join(b, "usr", "local", "bin"), 0o755)
	os.WriteFile(filepath.Join(b, "usr", "local", "bin", "echod"), []byte(testEchod("v1.6.40")), 0o755)
	m.spareFlash = 288 << 10
	os.WriteFile(filepath.Join(b, delta.SumsFile), []byte("the list the build wrote\n"), 0o644)
	recordFlash(filepath.Join(rig.root, "slots"), "b", 294912) // the tree took 288 KiB
	if _, ok := readFlashRecord(filepath.Join(rig.root, "slots"), "b"); !ok {
		t.Fatal("the record does not hold for its own tree")
	}

	err := installDelta(t.Context(), rig.m, rootfsArch(), rig.m.Rootfs[rootfsArch()], nil, nil)
	if err == nil || !strings.Contains(err.Error(), "nothing was removed") {
		t.Fatalf("err %v", err)
	}
	keptPrevious(t, rig.root)
	if _, err := os.Stat(filepath.Join(b, "usr", "local", "bin", "echod")); err != nil {
		t.Error("the previous release's echod is gone")
	}
	// With the tarball path after it: neither the room for its download nor an in-place install is
	// there, and the slot is still not given up.
	if err := installRootfs(t.Context(), rig.m, nil, nil); err == nil {
		t.Fatal("installed with no room")
	}
	keptPrevious(t, rig.root)
	if strings.Contains(rig.calls(), "install") {
		t.Errorf("slotctl ran: %s", rig.calls())
	}
}

// Bench case d2: the other slot is empty and the build fits by what it takes once written, but UBIFS
// holds a file's whole size while it is written: writing echod took the free space under the margin and
// the build stopped. Now the file is synced every few KiB (MiB on a unit) and a check that fails syncs
// and asks again, so the reservation never piles up. The control: a filesystem whose sync gives nothing
// back still stops the build, safely.
func TestBenchD2TheBuildIsNotStoppedByRoomOnlyReserved(t *testing.T) {
	for _, releases := range []bool{true, false} {
		rig, m := modelRig(t, 650<<10)
		m.releases = releases
		os.RemoveAll(filepath.Join(rig.root, "slots", "b"))
		os.Remove(filepath.Join(rig.root, "slots", "b.state"))
		m.spareDir = filepath.Join(rig.root, "nothing")
		err := installDelta(t.Context(), rig.m, rootfsArch(), rig.m.Rootfs[rootfsArch()], nil, nil)
		if releases && err != nil {
			t.Fatalf("a build that fits once written: %v", err)
		}
		if !releases && (err == nil || !strings.Contains(err.Error(), "no space left")) {
			t.Fatalf("control, sync gives nothing back: %v", err)
		}
		if releases {
			if !rootfsOK(filepath.Join(rig.root, "slots", "b")) {
				t.Error("slot b is not the new tree")
			}
			if f := m.free(""); f < slotMargin {
				t.Errorf("the build ended with %d free, under the margin", f)
			}
		}
	}
}

// Bench observation after d2: the tarball path's room check passed, the 41 MB download took the store to
// nothing free, and the in-place install was then refused, so the download was written for nothing. Now
// a refusal the in-place install would give is known from the index's size before anything is fetched.
func TestAnInPlaceRefusalIsKnownBeforeTheDownload(t *testing.T) {
	rig := newDeltaRig(t, "v1.9.0")
	*rig.bad = true // the delta fails, and the tarball path runs
	flag := filepath.Join(t.TempDir(), "inplace")
	os.WriteFile(flag, nil, 0o644)
	set(t, &inPlaceFlag, flag)
	tb := rig.m.Rootfs[rootfsArch()].Size
	*rig.free = tb + 4<<10 // room for the download, none for the tree in place
	err := installRootfs(t.Context(), rig.m, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "nothing was downloaded") {
		t.Fatalf("err %v", err)
	}
	if names, _ := os.ReadDir(filepath.Join(rig.root, "incoming")); len(names) != 0 {
		t.Errorf("downloaded: %v", names)
	}
	keptPrevious(t, rig.root)
}

// On UBIFS the tarball's download keeps a tenth more and the margin free; elsewhere it is as before.
func TestTheTarballDownloadKeepsAMarginOnUBIFS(t *testing.T) {
	for _, ubifs := range []bool{true, false} {
		rig := newDeltaRig(t, "v1.9.0")
		b := rig.m.Rootfs[rootfsArch()]
		b.Delta = nil
		rig.m.Rootfs[rootfsArch()] = b
		set(t, &slotMargin, int64(4<<10))
		if ubifs {
			set(t, &fsRatio, func(string) float64 { return 0.75 })
		} else {
			set(t, &fsRatio, func(string) float64 { return 1 })
		}
		*rig.free = b.Size + b.Size/20 // more than the tarball, less than a tenth more and the margin
		err := installRootfs(t.Context(), rig.m, nil, nil)
		if ubifs && (err == nil || !strings.Contains(err.Error(), "bytes free")) {
			t.Errorf("UBIFS: %v", err)
		}
		if !ubifs && err != nil && strings.Contains(err.Error(), "bytes free on") && strings.Contains(err.Error(), "incoming") {
			t.Errorf("not UBIFS, refused for the download's room: %v", err)
		}
	}
}

// Bench round 2 ([review]'s overlay): slot b is filled from a tarball, committed, and the unit switched
// back to a, the way an install from a computer or an older ramdisk leaves it, with nothing told about a
// record. stale: b kept a record from the delta-built tree before (640 of 640 KiB), which no longer
// applies; absent: b has no record and its 1400 KiB give back 630. In both, emptying b does not make the
// room, and b is the good rollback slot: it must not be emptied, by the delta path or by the tarball
// path after it.
func TestBenchRound2AGoodSlotIsNotEmptiedOnACreditThatDoesNotHold(t *testing.T) {
	for _, stale := range []bool{true, false} {
		t.Run(map[bool]string{true: "stale record", false: "no record"}[stale], func(t *testing.T) {
			rig, m := modelRig(t, 230<<10)
			m.spareFlash = 288 << 10
			n := 640 << 10
			if !stale {
				m.base, m.spareFlash, n = 80<<10, 630<<10, 1400<<10
			}
			slots := filepath.Join(rig.root, "slots")
			if stale {
				// The record the earlier delta build wrote, for the tree that was there then.
				os.MkdirAll(filepath.Join(slots, "b", "etc"), 0o755)
				os.WriteFile(filepath.Join(slots, "b", delta.SumsFile), []byte("the earlier tree's list\n"), 0o644)
				recordFlash(slots, "b", 640<<10)
			}
			dir := t.TempDir()
			for _, f := range []string{"sbin/init", "usr/local/bin/echod", "etc/techo5/boot.sh", "etc/inittab", "etc/techo5-release"} {
				p := filepath.Join(dir, f)
				os.MkdirAll(filepath.Dir(p), 0o755)
				body := "test"
				if strings.HasSuffix(f, "echod") {
					body = strings.Repeat("x", n)
				}
				os.WriteFile(p, []byte(body), 0o644)
			}
			tb := filepath.Join(t.TempDir(), "slot.tar")
			if out, err := exec.Command("tar", "-cf", tb, "-C", dir, ".").CombinedOutput(); err != nil {
				t.Fatal(err, string(out))
			}
			// slotctl install as it unpacks a slot, knowing nothing of records (an older ramdisk's), then
			// a commit of b and a switch back to a.
			sh := fmt.Sprintf("S=%s; rm -rf $S/slots/b && mkdir $S/slots/b && tar -xf %s -C $S/slots/b && "+
				"echo good > $S/slots/b.state && echo a > $S/active", rig.root, tb)
			if out, err := exec.Command("sh", "-c", sh).CombinedOutput(); err != nil {
				t.Fatal(err, string(out))
			}
			sp, ok := findSpare(t.Context(), rig.root)
			if !ok || sp.state != "good" {
				t.Fatal("slot b is not a good spare")
			}
			// Not measured on this tree: credited by its estimate, never above what it gives back.
			if c := spareFreed(sp); c > m.spareFlash {
				t.Errorf("credit %d for a slot that gives back %d", c, m.spareFlash)
			}
			err := installRootfs(t.Context(), rig.m, nil, nil)
			if err == nil {
				t.Fatal("installed with no room")
			}
			if st, _ := slotState(rig.root, "b"); st != "good" {
				t.Errorf("slot b is %q: the rollback slot was given up (%v)", st, err)
			}
			if !rootfsOK(filepath.Join(slots, "b")) {
				t.Errorf("slot b's tree is gone (%v)", err)
			}
		})
	}
}

// A unit as some Dot 5 units with Fire OS kept are today: two slots on userdata, both filled from
// tarballs (an A/B update before in-place updates existed), and little free. Emptying the spare is the
// only way to update, as on main; it is allowed when the estimate of what the spare gives back makes the
// build fit, so the unit is not left without an update. The spare's files compress as a real tree does
// (a model of UBIFS giving back what DEFLATE block by block takes).
func TestALegacySpareFromATarballStillMakesRoom(t *testing.T) {
	rig, m := modelRig(t, 0)
	slots := filepath.Join(rig.root, "slots")
	b := filepath.Join(slots, "b")
	os.MkdirAll(filepath.Join(b, "usr", "lib"), 0o755)
	r := rand.New(rand.NewPCG(3, 9))
	words := []string{"echo", "slot", "update", "rootfs", "kernel", "daemon", "store", "wake", "audio", "net"}
	var text strings.Builder
	for text.Len() < 1200<<10 {
		text.WriteString(words[r.IntN(len(words))])
		text.WriteByte(byte('a' + r.IntN(26)))
		text.WriteByte(' ')
	}
	os.WriteFile(filepath.Join(b, "usr", "lib", "lib.so"), []byte(text.String()), 0o644)
	sp, ok := findSpare(t.Context(), rig.root)
	if !ok {
		t.Fatal("no spare")
	}
	est := flashEstimate(b)
	m.spareFlash = est * 5 / 4 // what UBIFS gives back: about what DEFLATE block by block takes
	need := deltaNeed(slots, &delta.Plan{WriteBytes: 717478, Fetched: 7}, 0)
	m.base = need - est + 20<<10 // short by the plan, and within reach once the spare is emptied
	if spareFreed(sp) != est {
		t.Fatalf("credit %d, want the estimate %d", spareFreed(sp), est)
	}
	if err := installRootfs(t.Context(), rig.m, nil, nil); err != nil {
		t.Fatalf("the unit cannot update: %v", err)
	}
	if !rootfsOK(b) {
		t.Error("slot b is not the new tree")
	}
	if f := m.free(""); f < slotMargin {
		t.Errorf("the build ended with %d free, under the margin", f)
	}
}

// Bench round 3 ([review]'s TestReviewBenchLinks): slot b has a record that holds (its tree took 288
// KiB for its 640 KiB of own bytes) and also a name for a 760 KiB file of slot a's that compresses to
// almost nothing. Slot a drops that name (a slot replaced drops its links), so the file becomes b's own:
// b's own bytes more than double while its list, and so its record, stay as they were. Crediting the new
// bytes at the old files' measured share would count far more than emptying b gives back (340 KiB);
// they are credited by their estimate instead, and the good slot is kept.
func TestBenchRound3FilesThatBecameASlotsOwnAreNotCreditedByAnotherFilesRatio(t *testing.T) {
	rig, m := modelRig(t, 140<<10)
	slots := filepath.Join(rig.root, "slots")
	b := filepath.Join(slots, "b")
	m.spareFlash = 340 << 10
	aFile := filepath.Join(slots, "a", "shared")
	if err := os.WriteFile(aFile, []byte(strings.Repeat("q", 760<<10)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(aFile, filepath.Join(b, "shared")); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(b, "own"), []byte(testEchod("old")), 0o644)
	os.WriteFile(filepath.Join(b, delta.SumsFile), []byte("unchanged list\n"), 0o644)
	recordFlash(slots, "b", 288<<10*5/4) // what was measured: 288 KiB credited of b's own bytes
	sp, _ := findSpare(t.Context(), rig.root)
	before := spareFreed(sp)
	if err := os.Remove(aFile); err != nil {
		t.Fatal(err)
	}
	sp, _ = findSpare(t.Context(), rig.root)
	after := spareFreed(sp)
	if after > m.spareFlash {
		t.Errorf("credit %d (was %d) for a slot that gives back %d", after, before, m.spareFlash)
	}
	err := installRootfs(t.Context(), rig.m, nil, nil)
	if err == nil {
		t.Fatal("installed with no room")
	}
	if st, _ := slotState(rig.root, "b"); st != "good" {
		t.Errorf("slot b is %q: the rollback slot was given up (%v)", st, err)
	}
	if got, _ := os.ReadFile(filepath.Join(b, "own")); string(got) != testEchod("old") {
		t.Error("slot b's own file is gone")
	}
}
