package kernel

import (
	"bytes"
	"crypto/sha1"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	cronos618Cmdline = "bootopt=64S3,32N2,64N2 clk_ignore_unused pd_ignore_unused regulator_ignore_unused cpuidle.off=1 panic=5"
	cronos49Cmdline  = "bootopt=64S3,32N2,64N2 console=ttyMT0,921600n1 firmware_class.path=/vendor/firmware androidboot.selinux=permissive buildvariant=userdebug techo5=linux"
)

// mkCronosImage is a header version 0 boot image (kernel, ramdisk, no second stage) with its id as
// mkbootimg makes it, or, with goodID false, as the 4.9 cronos image has it: not matching.
// testRelease and testBuild are the banner every test image carries (see kernelBanner).
const (
	testRelease = "6.18.56-techo5"
	testBuild   = "7"
)

func mkCronosImage(t *testing.T, tag, cmdline string, goodID bool) []byte {
	t.Helper()
	k := append([]byte("arm kernel "+tag+" Linux version "+testRelease+" (b@h) #"+testBuild+" SMP "), bytes.Repeat([]byte{0x5a}, 5000)...)
	if cmdline == cronos618Cmdline {
		// The 6.18 image carries its board's device tree behind the kernel.
		k = append(k, mkFDT("amazon,cronos", "mediatek,mt8163")...)
	}
	r := []byte("ramdisk " + tag)
	img := make([]byte, page+pad(len(k), page)+pad(len(r), page))
	copy(img, "ANDROID!")
	le := binary.LittleEndian
	le.PutUint32(img[8:], uint32(len(k)))
	le.PutUint32(img[16:], uint32(len(r)))
	le.PutUint32(img[36:], page)
	copy(img[64:], cmdline)
	copy(img[page:], k)
	copy(img[page+pad(len(k), page):], r)
	h := sha1.New()
	var n [4]byte
	for _, b := range [][]byte{k, r, nil} {
		h.Write(b)
		le.PutUint32(n[:], uint32(len(b)))
		h.Write(n[:])
	}
	id := h.Sum(nil)
	if !goodID {
		id[0] ^= 0xff
	}
	copy(img[headerID:], id)
	return img
}

// newCronosRig is a cronos boot partition (16 KiB larger than the image, filled with 0xee) holding
// running, with prev kept as the previous kernel when given.
func newCronosRig(t *testing.T, running, prev []byte) *rig {
	t.Helper()
	d := t.TempDir()
	p := Paths{
		Board:      Cronos,
		Shipped:    filepath.Join(d, "slot", "boot-cronos.img"),
		ShippedSum: filepath.Join(d, "slot", "boot-cronos.img.sha256"),
		Boot:       filepath.Join(d, "boot-partition"),
		Dir:        filepath.Join(d, "data", "kernel"),
	}
	part := bytes.Repeat([]byte{0xee}, len(running)+16384)
	copy(part, running)
	if err := os.WriteFile(p.Boot, part, 0o644); err != nil {
		t.Fatal(err)
	}
	if prev != nil {
		writeFile(p.file("prev.img"), prev)
		writeFile(p.file("prev.sha256"), []byte(sha(prev)+"\n"))
	}
	return &rig{t, p}
}

func pin(t *testing.T, img []byte) {
	t.Helper()
	im, err := parseImage(img)
	if err != nil {
		t.Fatal(err)
	}
	old := pinnedCronos49
	pinnedCronos49 = map[string]string{sha(img[:im.extent]): "test"}
	t.Cleanup(func() { pinnedCronos49 = old })
}

func TestCronosPathsAreTheUnits(t *testing.T) {
	if CronosDefault.Board != Cronos || Cronos.Partition() != "boot" {
		t.Fatal("cronos's kernel is not taken from boot")
	}
	if CronosDefault.Dir != Default.Dir {
		t.Fatal("cronos keeps its kernel state somewhere else")
	}
	if CronosDefault.Shipped != "/usr/share/techo5/kernel/boot-cronos.img" || CronosDefault.ShippedSum != CronosDefault.Shipped+".sha256" {
		t.Fatalf("shipped %s, %s", CronosDefault.Shipped, CronosDefault.ShippedSum)
	}
	if len(pinnedCronos49) == 0 {
		t.Fatal("no 4.9 image is pinned")
	}
}

func TestCronos49ImageHasABadIDButIsTold(t *testing.T) {
	old49 := mkCronosImage(t, "4.9", cronos49Cmdline, false)
	im, _ := parseImage(old49)
	if im.idOK() || cronosBoot(im) {
		t.Fatal("the 4.9 fixture should have a bad id and not be a 6.18 image")
	}
	new618 := mkCronosImage(t, "6.18", cronos618Cmdline, true)
	if _, err := checkShippedCronos(new618); err != nil {
		t.Fatal(err)
	}
	if _, err := checkShippedCronos(old49); err == nil {
		t.Fatal("the 4.9 image passed as a shipped 6.18 kernel")
	}
}

func TestCronosRollbackWritesExactlyThePinned49Image(t *testing.T) {
	old49 := mkCronosImage(t, "4.9", cronos49Cmdline, false)
	pin(t, old49)
	trial := mkCronosImage(t, "6.18", cronos618Cmdline, true)
	r := newCronosRig(t, trial, old49)
	// A trial seeded as the install does, with no tries left.
	if err := r.p.writeState(state{kind: "trial", tries: 0, written: sha(trial), length: len(trial), shipped: sha(trial)}); err != nil {
		t.Fatal(err)
	}
	again, err := Boot(r.p)
	if err != nil || !again {
		t.Fatalf("Boot = %v, %v; want the 4.9 image back and a reboot", again, err)
	}
	part := r.boot()
	if !bytes.HasPrefix(part, old49) {
		t.Fatal("the partition does not hold the 4.9 image byte for byte")
	}
	// Whatever follows the old image's length is what the 6.18 image left: the write is the image only.
	if !bytes.Equal(part[len(old49):len(trial)], trial[len(old49):]) && len(old49) < len(trial) {
		t.Fatal("the write went past the 4.9 image")
	}
	if len(part) != len(trial)+16384 {
		t.Fatal("the partition changed size")
	}
	if r.state() != "" {
		t.Fatalf("state %q after the rollback", r.state())
	}
}

func TestCronosRestoreRefusesAnUnpinnedImageWithABadID(t *testing.T) {
	old49 := mkCronosImage(t, "4.9", cronos49Cmdline, false) // not pinned
	trial := mkCronosImage(t, "6.18", cronos618Cmdline, true)
	r := newCronosRig(t, trial, old49)
	before := r.boot()
	if err := r.p.restore(); err == nil {
		t.Fatal("an unpinned 4.9 image with a bad id was written")
	}
	if !bytes.Equal(before, r.boot()) {
		t.Fatal("the partition was touched")
	}
	// A pinned image with bytes after its end is not the pinned image.
	pin(t, old49)
	long := append(bytes.Clone(old49), 0, 0)
	r2 := newCronosRig(t, trial, long)
	if err := r2.p.restore(); err == nil {
		t.Fatal("a pinned image with trailing bytes was written")
	}
	// The athena/Skylight rule is unchanged: a bad id is refused.
	r3 := newCronosRig(t, trial, old49)
	r3.p.Board = Athena
	if err := r3.p.restore(); err == nil {
		t.Fatal("the id check was dropped for another board")
	}
}

func TestCronosRestoreAccepts6Dot18WithAGoodID(t *testing.T) {
	trial := mkCronosImage(t, "6.18b", cronos618Cmdline, true)
	other := mkCronosImage(t, "6.18a", cronos618Cmdline, true)
	r := newCronosRig(t, trial, other)
	if err := r.p.restore(); err != nil || !r.holds(other) {
		t.Fatalf("restore = %v", err)
	}
	// A good-id image that is not a cronos kernel is refused.
	r2 := newCronosRig(t, trial, mkCronosImage(t, "x", "console=ttyS0 root=/dev/ram", true))
	if err := r2.p.restore(); err == nil {
		t.Fatal("a foreign image was written to the cronos boot partition")
	}
}

func TestCronosWritesOnlyOverAllowedImages(t *testing.T) {
	old49 := mkCronosImage(t, "4.9", cronos49Cmdline, false)
	other49 := mkCronosImage(t, "4.9-other", cronos49Cmdline, false)
	img618 := mkCronosImage(t, "6.18", cronos618Cmdline, true)
	pin(t, old49)
	next := mkCronosImage(t, "6.18next", cronos618Cmdline, true)
	for name, c := range map[string]struct {
		holds []byte
		ok    bool
	}{
		"pinned 4.9":     {old49, true},
		"6.18":           {img618, true},
		"unpinned 4.9":   {other49, false},
		"garbage":        {bytes.Repeat([]byte{0xa5}, 8192), false},
		"empty":          {nil, false},
		"6.18 bad id":    {mkCronosImage(t, "bad", cronos618Cmdline, false), false},
		"skylight image": {mkSkyImage(t, "sky", skyBootCmdline), false},
	} {
		running := c.holds
		if running == nil {
			running = []byte{}
		}
		r := newCronosRig(t, running, nil)
		err := r.p.writeBoot(next)
		if c.ok && (err != nil || !r.holds(next)) {
			t.Errorf("%s: writeBoot = %v", name, err)
		}
		if !c.ok && err == nil {
			t.Errorf("%s: written over", name)
		}
		if !c.ok && !bytes.Equal(r.boot()[:len(running)], running) {
			t.Errorf("%s: the partition changed", name)
		}
	}
}

func TestCronosApplyDoesNothing(t *testing.T) {
	img618 := mkCronosImage(t, "6.18", cronos618Cmdline, true)
	next := mkCronosImage(t, "6.18next", cronos618Cmdline, true)
	r := newCronosRig(t, img618, nil)
	os.MkdirAll(filepath.Dir(r.p.Shipped), 0o755)
	os.WriteFile(r.p.Shipped, next, 0o644)
	os.WriteFile(r.p.ShippedSum, []byte(sha(next)+"\n"), 0o644)
	before := r.boot()
	if w, err := Apply(r.p); w || err != nil {
		t.Fatalf("Apply = %v, %v", w, err)
	}
	if !bytes.Equal(before, r.boot()) || r.state() != "" {
		t.Fatal("Apply touched a cronos")
	}
	if !strings.Contains(Status(r.p), "slot's kernel: "+sha(next)) {
		t.Fatal("status does not show the slot's kernel")
	}
}

func TestClearDropsTheTrialAndKeepsWhatRestoreNeeds(t *testing.T) {
	r := newCronosRig(t, mkCronosImage(t, "4.9", cronos49Cmdline, false), []byte("prev"))
	s := sha([]byte("x"))
	r.p.writeState(state{kind: "trial", tries: 3, written: s, length: 5, shipped: s})
	writeFile(r.p.file("noroute"), []byte(s+" 1 2\n"))
	if !OnTrial(r.p) {
		t.Fatal("setup: no trial")
	}
	if err := Clear(r.p); err != nil {
		t.Fatal(err)
	}
	if OnTrial(r.p) || r.state() != "" {
		t.Fatal("the trial is still there")
	}
	if _, err := os.Stat(r.p.file("noroute")); err == nil {
		t.Fatal("noroute left")
	}
	if _, err := os.Stat(r.p.file("prev.img")); err != nil {
		t.Fatal("prev.img removed")
	}
	if err := Clear(r.p); err != nil { // nothing left: still fine
		t.Fatal(err)
	}
}

// slotWith is a slot directory carrying img as its release kernel, and where it is.
func slotWith(t *testing.T, img []byte) string {
	t.Helper()
	d := filepath.Join(t.TempDir(), "slot")
	k := filepath.Join(d, "usr/share/techo5/kernel")
	if err := os.MkdirAll(k, 0o755); err != nil {
		t.Fatal(err)
	}
	if img != nil {
		os.WriteFile(filepath.Join(k, "boot-cronos.img"), img, 0o644)
		os.WriteFile(filepath.Join(k, "boot-cronos.img.sha256"), []byte(sha(img)+"  boot-cronos.img\n"), 0o644)
	}
	return d
}

func readState(t *testing.T, p Paths) state {
	t.Helper()
	s, err := p.readState()
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestPrepareWritesThe618KernelOnTrialWithTheSlotItReplaces(t *testing.T) {
	old := mkCronosImage(t, "6.18.a", cronos618Cmdline, true)
	next := mkCronosImage(t, "6.18.b", cronos618Cmdline, true)
	r := newCronosRig(t, old, nil)
	ok, err := Prepare(r.p, slotWith(t, next), "618")
	if err != nil || !ok {
		t.Fatalf("Prepare = %v, %v", ok, err)
	}
	if !bytes.HasPrefix(r.boot(), next) {
		t.Fatal("the new kernel is not in the partition")
	}
	if len(r.boot()) != len(old)+16384 {
		t.Fatal("the partition changed size")
	}
	prev, _ := os.ReadFile(r.p.file("prev.img"))
	if !bytes.Equal(prev, old) {
		t.Fatal("prev.img is not the 6.18 image that was there, at its own length")
	}
	if b, _ := os.ReadFile(r.p.file("prev-slot")); strings.TrimSpace(string(b)) != "618" {
		t.Fatalf("prev-slot %q", b)
	}
	s := readState(t, r.p)
	if s.kind != "trial" || s.tries != Tries || s.written != sha(next) || s.length != len(next) {
		t.Fatalf("state %+v", s)
	}
}

func TestPrepareLeavesAnUnchangedKernelAndASlotWithoutOne(t *testing.T) {
	cur := mkCronosImage(t, "6.18.a", cronos618Cmdline, true)
	r := newCronosRig(t, cur, nil)
	for name, slot := range map[string]string{"same": slotWith(t, cur), "none": slotWith(t, nil)} {
		ok, err := Prepare(r.p, slot, "618")
		if err != nil || ok {
			t.Fatalf("%s: Prepare = %v, %v; want nothing written", name, ok, err)
		}
	}
	if _, err := os.Stat(r.p.file("state")); err == nil {
		t.Fatal("a state was written")
	}
}

func TestPrepareRefusesWhatItShouldNotWriteOverOrFrom(t *testing.T) {
	cur := mkCronosImage(t, "6.18.a", cronos618Cmdline, true)
	next := mkCronosImage(t, "6.18.b", cronos618Cmdline, true)
	// a kernel on trial, a failed one
	for _, st := range []state{{kind: "trial", tries: 1, written: sha(cur), length: len(cur), shipped: sha(cur)}, {kind: "failed", shipped: sha(cur)}} {
		r := newCronosRig(t, cur, nil)
		r.p.writeState(st)
		if ok, err := Prepare(r.p, slotWith(t, next), "618"); err == nil || ok {
			t.Fatalf("%s: Prepare = %v, %v", st.kind, ok, err)
		}
		if !bytes.HasPrefix(r.boot(), cur) {
			t.Fatal("the partition changed")
		}
	}
	// over something that is not ours
	r := newCronosRig(t, mkCronosImage(t, "amazon", "console=ttyMT0 androidboot.selinux=permissive", true), nil)
	if ok, err := Prepare(r.p, slotWith(t, next), "618"); err == nil || ok {
		t.Fatalf("over a foreign image: %v, %v", ok, err)
	}
	// a slot kernel that is not a 6.18 image, a bad sum, an unknown slot, a kernel that failed before
	r = newCronosRig(t, cur, nil)
	for name, args := range map[string][2]string{
		"4.9 image": {string(mkCronosImage(t, "4.9", cronos49Cmdline, false)), "618"},
		"bad slot":  {string(next), "a"},
	} {
		if ok, err := Prepare(r.p, slotWith(t, []byte(args[0])), args[1]); err == nil || ok {
			t.Fatalf("%s: %v, %v", name, ok, err)
		}
	}
	slot := slotWith(t, next)
	os.WriteFile(filepath.Join(slot, "usr/share/techo5/kernel/boot-cronos.img.sha256"), []byte(strings.Repeat("0", 64)+"\n"), 0o644)
	if ok, err := Prepare(r.p, slot, "618"); err == nil || ok {
		t.Fatalf("bad sum: %v, %v", ok, err)
	}
	if err := r.p.markBad(sha(next)); err != nil {
		t.Fatal(err)
	}
	if ok, err := Prepare(r.p, slotWith(t, next), "618"); err == nil || ok {
		t.Fatalf("known bad: %v, %v", ok, err)
	}
	if !bytes.HasPrefix(r.boot(), cur) {
		t.Fatal("the partition changed")
	}
}

func TestPrepareKeepsThePinned49ImageApart(t *testing.T) {
	old49 := mkCronosImage(t, "4.9", cronos49Cmdline, false)
	pin(t, old49)
	next := mkCronosImage(t, "6.18.b", cronos618Cmdline, true)
	// the first update, seeded by the install with the 4.9 image in prev.img, on a partition holding 6.18
	first := mkCronosImage(t, "6.18.a", cronos618Cmdline, true)
	r := newCronosRig(t, first, old49)
	if ok, err := Prepare(r.p, slotWith(t, next), "618"); err != nil || !ok {
		t.Fatalf("%v, %v", ok, err)
	}
	if b, _ := os.ReadFile(r.p.file("way-back-4.9.img")); !bytes.Equal(b, old49) {
		t.Fatal("the 4.9 image was not kept apart")
	}
	if b, _ := os.ReadFile(r.p.file("prev.img")); !bytes.Equal(b, first) {
		t.Fatal("prev.img is not the 6.18 image replaced")
	}
}

// slotsRig sets the booted slot and a stand-in for slotctl rollback.
func slotsRig(t *testing.T, booted string) *int {
	t.Helper()
	f := filepath.Join(t.TempDir(), "slot")
	os.WriteFile(f, []byte(booted+"\n"), 0o644)
	oldF, oldR := BootedSlotFile, RevertSlot
	calls := 0
	BootedSlotFile = f
	RevertSlot = func() error { calls++; return nil }
	t.Cleanup(func() { BootedSlotFile, RevertSlot = oldF, oldR })
	return &calls
}

func TestAFailedKernelTrialPutsBackTheKernelAndTheSlot(t *testing.T) {
	old := mkCronosImage(t, "6.18.a", cronos618Cmdline, true)
	next := mkCronosImage(t, "6.18.b", cronos618Cmdline, true)
	r := newCronosRig(t, old, nil)
	calls := slotsRig(t, "618b") // the new slot, where the init booted it for the last time
	if ok, err := Prepare(r.p, slotWith(t, next), "618"); err != nil || !ok {
		t.Fatalf("%v, %v", ok, err)
	}
	for i := Tries - 1; i >= 0; i-- { // three boots take their tries
		if again, err := Boot(r.p); err != nil || again {
			t.Fatalf("boot: %v, %v", again, err)
		}
	}
	if *calls != 0 {
		t.Fatal("the slot was reverted before the tries were used")
	}
	again, err := Boot(r.p)
	if err != nil || !again {
		t.Fatalf("Boot = %v, %v; want the old kernel back and a reboot", again, err)
	}
	if !bytes.HasPrefix(r.boot(), old) || bytes.HasPrefix(r.boot(), next) {
		t.Fatal("the old 6.18 kernel is not back")
	}
	if *calls != 1 {
		t.Fatalf("the slot was reverted %d times", *calls)
	}
	if _, err := os.Stat(r.p.file("prev-slot")); err == nil {
		t.Fatal("prev-slot is still there")
	}
	if !r.p.bad()[sha(next)] {
		t.Fatal("the kernel that failed is not marked bad")
	}
	// it is not written again
	if ok, err := Prepare(r.p, slotWith(t, next), "618"); err == nil || ok {
		t.Fatalf("written again: %v, %v", ok, err)
	}
}

func TestTheSlotIsNotRevertedFromTheSlotItGoesBackTo(t *testing.T) {
	old := mkCronosImage(t, "6.18.a", cronos618Cmdline, true)
	next := mkCronosImage(t, "6.18.b", cronos618Cmdline, true)
	for _, booted := range []string{"618", "a", ""} {
		r := newCronosRig(t, old, nil)
		calls := slotsRig(t, booted)
		Prepare(r.p, slotWith(t, next), "618")
		if err := Restore(r.p); err != nil {
			t.Fatal(err)
		}
		if *calls != 0 {
			t.Fatalf("booted %q: the slot was reverted", booted)
		}
		if !bytes.HasPrefix(r.boot(), old) {
			t.Fatal("the kernel is not back")
		}
	}
}

func TestSettlingEndsTheSlotLink(t *testing.T) {
	old := mkCronosImage(t, "6.18.a", cronos618Cmdline, true)
	next := mkCronosImage(t, "6.18.b", cronos618Cmdline, true)
	r := newCronosRig(t, old, nil)
	calls := slotsRig(t, "618b")
	storeRig(t, "618", next)
	Prepare(r.p, slotWith(t, next), "618")
	if err := Settled(r.p); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(r.p.file("prev-slot")); err == nil {
		t.Fatal("prev-slot survived the settling")
	}
	if err := Restore(r.p); err != nil {
		t.Fatal(err)
	}
	if *calls != 0 {
		t.Fatal("a restore after the trial reverted the slot to one that does not ship the kernel put back")
	}
}

// storeRig is a slot store where slot name ships img (nil: no kernel in it).
func storeRig(t *testing.T, name string, img []byte) {
	t.Helper()
	d := t.TempDir()
	old := SlotStore
	SlotStore = d
	t.Cleanup(func() { SlotStore = old })
	os.Rename(slotWith(t, img), filepath.Join(d, name))
}

// A kernel that settled, then is put back by hand, where both slots carry the same release and build id
// (a change only in the DTB): the init would keep the newer slot, so the restore makes the other slot
// active when it ships exactly the image put back, and only then.
func TestARestoreAfterSettlingPutsBackTheSlotThatShipsTheKernel(t *testing.T) {
	old := mkCronosImage(t, "6.18.a", cronos618Cmdline, true)
	next := mkCronosImage(t, "6.18.b", cronos618Cmdline, true)
	other := mkCronosImage(t, "6.18.c", cronos618Cmdline, true)
	for _, c := range []struct {
		name    string
		booted  string
		slot    string
		ships   []byte
		reverts int
	}{
		{"other slot ships the restored image", "618b", "618", old, 1},
		{"from 618 to 618b", "618", "618b", old, 1},
		{"other slot ships another image", "618b", "618", other, 0},
		{"other slot ships the newer image", "618b", "618", next, 0},
		{"other slot has no kernel", "618b", "618", nil, 0},
		{"not on the 6.18 pair", "a", "618", old, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newCronosRig(t, old, nil)
			calls := slotsRig(t, c.booted)
			storeRig(t, c.slot, c.ships)
			if ok, err := Prepare(r.p, slotWith(t, next), c.slot); err != nil || !ok {
				t.Fatalf("%v, %v", ok, err)
			}
			if err := Settled(r.p); err != nil {
				t.Fatal(err)
			}
			if err := Restore(r.p); err != nil {
				t.Fatal(err)
			}
			if !bytes.HasPrefix(r.boot(), old) {
				t.Fatal("the old kernel is not back")
			}
			if *calls != c.reverts {
				t.Fatalf("slot reverted %d times, want %d", *calls, c.reverts)
			}
			if StateKind(r.p) != "" {
				t.Fatalf("state %q after the restore", StateKind(r.p))
			}
		})
	}
}

func TestApplyWritesNothingOnCronos(t *testing.T) {
	old := mkCronosImage(t, "6.18.a", cronos618Cmdline, true)
	next := mkCronosImage(t, "6.18.b", cronos618Cmdline, true)
	r := newCronosRig(t, old, nil)
	r.p.Shipped = filepath.Join(slotWith(t, next), "usr/share/techo5/kernel/boot-cronos.img")
	r.p.ShippedSum = r.p.Shipped + ".sha256"
	if w, err := Apply(r.p); err != nil || w || !bytes.HasPrefix(r.boot(), old) {
		t.Fatalf("Apply = %v, %v", w, err)
	}
}

func TestPrepareNeverOverwritesTheKept49Image(t *testing.T) {
	old49 := mkCronosImage(t, "4.9", cronos49Cmdline, false)
	pin(t, old49)
	a := mkCronosImage(t, "6.18.a", cronos618Cmdline, true)
	b := mkCronosImage(t, "6.18.b", cronos618Cmdline, true)
	c := mkCronosImage(t, "6.18.c", cronos618Cmdline, true)
	r := newCronosRig(t, a, old49)
	if ok, err := Prepare(r.p, slotWith(t, b), "618"); err != nil || !ok {
		t.Fatal(ok, err)
	}
	Settled(r.p)
	if ok, err := Prepare(r.p, slotWith(t, c), "618b"); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if got, _ := os.ReadFile(r.p.file("way-back-4.9.img")); !bytes.Equal(got, old49) {
		t.Fatal("way-back-4.9.img changed")
	}
	if got, _ := os.ReadFile(r.p.file("prev.img")); !bytes.Equal(got, b) {
		t.Fatal("prev.img is not the 6.18 image replaced")
	}
}

func TestRestoreTo49WritesThePinnedImageAndNothingElse(t *testing.T) {
	old49 := mkCronosImage(t, "4.9", cronos49Cmdline, false)
	pin(t, old49)
	cur := mkCronosImage(t, "6.18.a", cronos618Cmdline, true)
	r := newCronosRig(t, cur, mkCronosImage(t, "6.18.p", cronos618Cmdline, true))
	writeFile(r.p.file("way-back-4.9.img"), old49)
	r.p.writeState(state{kind: "good", written: sha(cur), length: len(cur), shipped: sha(cur)})
	if err := RestoreTo49(r.p); err != nil {
		t.Fatal(err)
	}
	part := r.boot()
	if !bytes.HasPrefix(part, old49) || len(part) != len(cur)+16384 {
		t.Fatal("the 4.9 image is not in place, or the partition changed size")
	}
	// A kernel that had settled is not bad: only the owner's choice is recorded.
	if r.state() != "" || r.p.bad()[sha(cur)] || !r.p.Chose49() {
		t.Fatalf("state %q, bad %v, chose %v", r.state(), r.p.bad(), r.p.Chose49())
	}
}

func TestRestoreTo49RefusesWithoutAPinnedImage(t *testing.T) {
	old49 := mkCronosImage(t, "4.9", cronos49Cmdline, false)
	cur := mkCronosImage(t, "6.18.a", cronos618Cmdline, true)
	r := newCronosRig(t, cur, mkCronosImage(t, "6.18.p", cronos618Cmdline, true))
	pin(t, old49)
	if err := RestoreTo49(r.p); err == nil {
		t.Fatal("restored with no 4.9 image kept")
	}
	// a kept file that is not the pinned image
	writeFile(r.p.file("way-back-4.9.img"), mkCronosImage(t, "4.9x", cronos49Cmdline, false))
	if err := RestoreTo49(r.p); err == nil || !bytes.HasPrefix(r.boot(), cur) {
		t.Fatalf("restored an unpinned image: %v", err)
	}
	// while prev.img still is the 4.9 image, it will do
	r2 := newCronosRig(t, cur, old49)
	if err := RestoreTo49(r2.p); err != nil || !bytes.HasPrefix(r2.boot(), old49) {
		t.Fatalf("from prev.img: %v", err)
	}
	// over something that is not ours
	r3 := newCronosRig(t, mkCronosImage(t, "amazon", "console=ttyMT0 androidboot.selinux=permissive", true), old49)
	if err := RestoreTo49(r3.p); err == nil {
		t.Fatal("wrote over a foreign image")
	}
}

// A write of ours that stopped part way (the "writing" mark left) does not block the way back: the
// kept image goes over what it left, by restore and by RestoreTo49; anything unchecked still does not,
// and without the mark the half-written partition is refused as before.
func TestCronosWayBackOverAHalfWrite(t *testing.T) {
	old49 := mkCronosImage(t, "4.9", cronos49Cmdline, false)
	pin(t, old49)
	running := mkCronosImage(t, "6.18", cronos618Cmdline, true)
	next := mkCronosImage(t, "6.18next", cronos618Cmdline, true)
	halfWrite := func(r *rig) {
		t.Helper()
		f, err := os.OpenFile(r.p.Boot, os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		// The new header and part of its kernel: its id no longer matches what follows.
		if _, err := f.WriteAt(next[:page+100], 0); err != nil {
			t.Fatal(err)
		}
		f.Close()
		if cronosMayOverwrite(r.boot()) == nil {
			t.Fatal("the half write still passes the guard: the test proves nothing")
		}
	}

	// The mark is there while writing and gone once the image reads back.
	r := newCronosRig(t, running, nil)
	if err := r.p.writeBoot(next); err != nil || !r.holds(next) {
		t.Fatalf("writeBoot = %v", err)
	}
	if r.p.exists("writing") {
		t.Fatal("the writing mark stayed after a whole write")
	}

	// Without the mark: refused, untouched.
	r = newCronosRig(t, running, running)
	halfWrite(r)
	before := r.boot()
	if err := r.p.restore(); err == nil {
		t.Fatal("a partition no write of ours left half done was written over")
	}
	if !bytes.Equal(before, r.boot()) {
		t.Fatal("the partition was touched")
	}

	// With the mark: restore puts the kept 6.18 image back.
	r = newCronosRig(t, running, running)
	halfWrite(r)
	writeFile(r.p.file("writing"), []byte(sha(next)+"\n"))
	if err := r.p.restore(); err != nil || !r.holds(running) {
		t.Fatalf("restore over the half write = %v", err)
	}
	if r.p.exists("writing") {
		t.Fatal("the writing mark stayed after the restore")
	}

	// With the mark: RestoreTo49 puts the pinned 4.9 image back.
	r = newCronosRig(t, running, old49)
	halfWrite(r)
	writeFile(r.p.file("writing"), []byte(sha(next)+"\n"))
	if err := RestoreTo49(r.p); err != nil || !r.holds(old49) {
		t.Fatalf("RestoreTo49 over the half write = %v", err)
	}

	// With the mark: still never an unchecked image.
	r = newCronosRig(t, running, nil)
	halfWrite(r)
	writeFile(r.p.file("writing"), []byte(sha(next)+"\n"))
	before = r.boot()
	if err := r.p.writeBoot(mkCronosImage(t, "x", "console=ttyS0 root=/dev/ram", true)); err == nil {
		t.Fatal("a foreign image was written over the half write")
	}
	if !bytes.Equal(before, r.boot()) {
		t.Fatal("the partition was touched")
	}
}

// The writing mark is only for a write that reached the partition: a write refused before it (too big)
// leaves none, and Clear drops one only over a known image.
func TestCronosWritingMarkBounds(t *testing.T) {
	running := mkCronosImage(t, "6.18", cronos618Cmdline, true)
	r := newCronosRig(t, running, nil)
	huge := mkCronosImage(t, "6.18huge", cronos618Cmdline+" "+strings.Repeat("x", 10), true)
	huge = append(huge, make([]byte, len(r.boot()))...) // longer than the partition
	if err := r.p.writeBoot(huge); err == nil {
		t.Fatal("an image longer than the partition was written")
	}
	if r.p.exists("writing") {
		t.Fatal("a write refused before the partition changed left the writing mark")
	}
	// Over a known image (the rescue wrote one), Clear drops the mark.
	writeFile(r.p.file("writing"), []byte("x\n"))
	if err := Clear(r.p); err != nil {
		t.Fatal(err)
	}
	if r.p.exists("writing") {
		t.Fatal("Clear left the writing mark over a known image")
	}
	// Over a partition still half written, it stays: the way back needs it.
	f, err := os.OpenFile(r.p.Boot, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	next := mkCronosImage(t, "6.18next", cronos618Cmdline, true)
	f.WriteAt(next[:page+100], 0)
	f.Close()
	writeFile(r.p.file("writing"), []byte("x\n"))
	if err := Clear(r.p); err != nil {
		t.Fatal(err)
	}
	if !r.p.exists("writing") {
		t.Fatal("Clear dropped the writing mark over a half-written partition")
	}
	if err := r.p.writeBoot(running); err != nil || !r.holds(running) {
		t.Fatalf("the way back after Clear = %v", err)
	}
}

// A writing mark that cannot be removed after a whole write is said loudly, and the write still counts
// as done: callers that took it for a failed write would put the previous kernel back over a good one.
func TestCronosWritingMarkThatStaysIsSaid(t *testing.T) {
	running := mkCronosImage(t, "6.18", cronos618Cmdline, true)
	next := mkCronosImage(t, "6.18next", cronos618Cmdline, true)
	r := newCronosRig(t, running, nil)
	// A non-empty directory in the mark's place: it exists, and os.Remove fails on it.
	if err := os.MkdirAll(filepath.Join(r.p.file("writing"), "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	var said []string
	old := Log
	Log = func(format string, a ...any) { said = append(said, fmt.Sprintf(format, a...)) }
	defer func() { Log = old }()
	if err := r.p.writeBoot(next); err != nil || !r.holds(next) {
		t.Fatalf("writeBoot with a mark that cannot be removed = %v", err)
	}
	if !strings.Contains(strings.Join(said, "\n"), "THE WRITING MARK COULD NOT BE REMOVED") {
		t.Fatalf("the mark left behind was not said: %q", said)
	}
}

// ShippedNow says which shipped image the state has in the partition, good or on trial; nothing else.
func TestShippedNow(t *testing.T) {
	sum := strings.Repeat("ab", 32)
	other := strings.Repeat("cd", 32)
	for _, c := range []struct{ state, want string }{
		{"good " + other + " 100 " + sum + "\n", sum},
		{"trial 2 " + other + " 100 " + sum + "\n", sum},
		{"failed " + sum + "\n", ""},
		{"", ""},
		{"nonsense\n", ""},
	} {
		dir := t.TempDir()
		if c.state != "" {
			os.WriteFile(filepath.Join(dir, "state"), []byte(c.state), 0o644)
		}
		if got := ShippedNow(Paths{Board: Cronos, Dir: dir}); got != c.want {
			t.Errorf("state %q: %q, want %q", c.state, got, c.want)
		}
	}
}

// A restore by hand whose slot switch fails (slotctl refuses a slot that is not good) puts the kernel
// back and clears the trial, then returns the error naming the slot, so the CLI does not reboot into the
// newer slot with the older kernel image. Both ways: settled (by the shipped sum) and on trial (prev-slot).
func TestARestoreWhoseSlotSwitchFailsStopsBeforeTheReboot(t *testing.T) {
	old := mkCronosImage(t, "6.18.a", cronos618Cmdline, true)
	next := mkCronosImage(t, "6.18.b", cronos618Cmdline, true)
	for _, settled := range []bool{true, false} {
		r := newCronosRig(t, old, nil)
		calls := slotsRig(t, "618b")
		RevertSlot = func() error { *calls++; return errors.New("slotctl: slot 618 is bad") }
		storeRig(t, "618", old)
		if ok, err := Prepare(r.p, slotWith(t, next), "618"); err != nil || !ok {
			t.Fatalf("%v, %v", ok, err)
		}
		if settled {
			if err := Settled(r.p); err != nil {
				t.Fatal(err)
			}
		}
		err := Restore(r.p)
		if err == nil || !strings.Contains(err.Error(), "slotctl switch 618") {
			t.Fatalf("settled %v: Restore = %v; want the slot error", settled, err)
		}
		if *calls != 1 {
			t.Fatalf("settled %v: %d slot switches", settled, *calls)
		}
		if !bytes.HasPrefix(r.boot(), old) {
			t.Fatalf("settled %v: the old kernel is not back", settled)
		}
		if StateKind(r.p) != "" || !r.p.bad()[sha(next)] {
			t.Fatalf("settled %v: state %q, newer kernel bad %v", settled, StateKind(r.p), r.p.bad()[sha(next)])
		}
	}
}

// A way back to 6.18 cut off before its kernel was written (prev-slot a 4.9 slot) says so, and clearing it
// keeps 4.9 chosen, so updates stay off 6.18; a 6.18 trial (prev-slot 618) is neither.
func TestClearOfAnUnfinishedWayBackTo618KeepsFourNineChosen(t *testing.T) {
	r := newCronosRig(t, mkCronosImage(t, "4.9", cronos49Cmdline, false), []byte("prev"))
	s := sha([]byte("x"))
	r.p.writeState(state{kind: "trial", tries: 3, written: s, length: 5, shipped: s})
	writeFile(r.p.file("prev-slot"), []byte("618\n"))
	if BackTo618Unfinished(r.p) {
		t.Fatal("a 6.18 slot's trial read as a way back from 4.9")
	}
	writeFile(r.p.file("prev-slot"), []byte("b\n"))
	if !BackTo618Unfinished(r.p) {
		t.Fatal("the unfinished way back is not told")
	}
	if err := Clear(r.p); err != nil {
		t.Fatal(err)
	}
	if !r.p.exists(chose49) {
		t.Fatal("clear dropped the owner's choice of 4.9")
	}
	if BackTo618Unfinished(r.p) || OnTrial(r.p) {
		t.Fatal("the trial is still there")
	}
}
