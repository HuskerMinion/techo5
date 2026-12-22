package kernel

import (
	"bytes"
	"crypto/sha1"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The Echo Spot's 6.18 images are synthetic here, as cronos's are: a header version 0 image whose
// kernel part is a stand-in Image.gz with a device tree appended, as pack.py packs it. No unit's
// image is used.

// mkFDT is a small flattened device tree (version 17) whose root node has a compatible property of
// compat, plus one child node after it.
func mkFDT(compat ...string) []byte {
	be := binary.BigEndian
	strs := []byte("model\x00compatible\x00")
	var st []byte
	w := func(v uint32) { st = be.AppendUint32(st, v) }
	padTo4 := func() {
		for len(st)%4 != 0 {
			st = append(st, 0)
		}
	}
	w(1) // BEGIN_NODE, root, empty name
	w(0)
	model := []byte("Test board\x00")
	w(3) // PROP model, before compatible
	w(uint32(len(model)))
	w(0)
	st = append(st, model...)
	padTo4()
	val := []byte(strings.Join(compat, "\x00") + "\x00")
	w(3) // PROP compatible
	w(uint32(len(val)))
	w(6)
	st = append(st, val...)
	padTo4()
	w(1) // BEGIN_NODE child "c"
	st = append(st, 'c', 0, 0, 0)
	w(2) // END_NODE
	w(2) // END_NODE root
	w(9) // END
	const hdr = 40
	rsv := make([]byte, 16) // an empty memory reservation map
	offRsv := hdr
	offStruct := offRsv + len(rsv)
	offStrings := offStruct + len(st)
	total := offStrings + len(strs)
	out := make([]byte, hdr, total)
	be.PutUint32(out[0:], fdtMagic)
	be.PutUint32(out[4:], uint32(total))
	be.PutUint32(out[8:], uint32(offStruct))
	be.PutUint32(out[12:], uint32(offStrings))
	be.PutUint32(out[16:], uint32(offRsv))
	be.PutUint32(out[20:], 17)
	be.PutUint32(out[24:], 16)
	be.PutUint32(out[32:], uint32(len(strs)))
	be.PutUint32(out[36:], uint32(len(st)))
	out = append(out, rsv...)
	out = append(out, st...)
	return append(out, strs...)
}

// mkImageWithKernel is mkCronosImage with the kernel part given.
func mkImageWithKernel(k []byte, tag, cmdline string, goodID bool) []byte {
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

// mkRookImage is a Spot 6.18 image: the 6.18 command line, a kernel with an amazon,rook tree appended.
func mkRookImage(t *testing.T, tag string) []byte {
	t.Helper()
	k := append([]byte("arm kernel gz "+tag+" "), bytes.Repeat([]byte{0x5b}, 5000)...)
	return mkImageWithKernel(append(k, mkFDT("amazon,rook", "mediatek,mt8163")...), tag, cronos618Cmdline, true)
}

// mkRook49Image is a stand-in for a Spot's own 4.9 image: Amazon's command line, a bad id.
func mkRook49Image(t *testing.T, tag string) []byte {
	t.Helper()
	k := append([]byte("arm kernel 4.9 "+tag+" "), bytes.Repeat([]byte{0x49}, 5000)...)
	return mkImageWithKernel(append(k, mkFDT("mediatek,mt8163")...), tag, cronos49Cmdline, false)
}

// newRookRig is newCronosRig for the Spot.
func newRookRig(t *testing.T, running, prev []byte) *rig {
	t.Helper()
	r := newCronosRig(t, running, prev)
	d := filepath.Dir(filepath.Dir(r.p.Shipped))
	r.p.Board = Rook
	r.p.Shipped = filepath.Join(d, "slot", "boot-rook.img")
	r.p.ShippedSum = r.p.Shipped + ".sha256"
	return r
}

func pinRook(t *testing.T, img []byte) {
	t.Helper()
	im, err := parseImage(img)
	if err != nil {
		t.Fatal(err)
	}
	old := pinnedRook49
	pinnedRook49 = map[string]string{sha(img[:im.extent]): "test"}
	t.Cleanup(func() { pinnedRook49 = old })
}

// rookSlotWith is slotWith for the Spot's image name.
func rookSlotWith(t *testing.T, img []byte) string {
	t.Helper()
	d := filepath.Join(t.TempDir(), "slot")
	k := filepath.Join(d, "usr/share/techo5/kernel")
	if err := os.MkdirAll(k, 0o755); err != nil {
		t.Fatal(err)
	}
	if img != nil {
		os.WriteFile(filepath.Join(k, "boot-rook.img"), img, 0o644)
		os.WriteFile(filepath.Join(k, "boot-rook.img.sha256"), []byte(sha(img)+"  boot-rook.img\n"), 0o644)
	}
	return d
}

func TestRookPathsAreTheUnits(t *testing.T) {
	if RookDefault.Board != Rook || Rook.Partition() != "boot" {
		t.Fatal("the Spot's kernel is not taken from boot")
	}
	if RookDefault.Dir != Default.Dir {
		t.Fatal("the Spot keeps its kernel state somewhere else")
	}
	if RookDefault.Shipped != "/usr/share/techo5/kernel/boot-rook.img" || RookDefault.ShippedSum != RookDefault.Shipped+".sha256" {
		t.Fatalf("shipped %s, %s", RookDefault.Shipped, RookDefault.ShippedSum)
	}
	if "/"+Rook.slotImage() != RookDefault.Shipped || "/"+Cronos.slotImage() != CronosDefault.Shipped {
		t.Fatal("a slot's image path is not the unit's")
	}
	if len(pinnedRook49) == 0 {
		t.Fatal("no Spot 4.9 image is pinned")
	}
	for sum := range pinnedRook49 {
		if !isSum(sum) {
			t.Fatalf("pin %q is not a sha256", sum)
		}
		if _, ok := pinnedCronos49[sum]; ok {
			t.Fatal("a Spot pin is also a cronos one")
		}
	}
	// The other boards are as they were.
	if Athena.Partition() != "boot" || Skylight.Partition() != "recovery" || Cronos.Partition() != "boot" {
		t.Fatal("another board's partition changed")
	}
	if Athena.pair618() || Skylight.pair618() || !Cronos.pair618() || !Rook.pair618() {
		t.Fatal("the 6.18 pair is not cronos and rook")
	}
}

// The command line is the same on both boards; the appended device tree tells them apart.
func TestRookImageIsToldByItsDeviceTree(t *testing.T) {
	rook := mkRookImage(t, "6.18")
	cronos := mkCronosImage(t, "6.18", cronos618Cmdline, true)
	if _, err := checkShipped618(Rook, rook); err != nil {
		t.Fatalf("a Spot 6.18 image: %v", err)
	}
	if _, err := checkShipped618(Rook, cronos); err == nil {
		t.Fatal("a cronos image passed as the Spot's")
	}
	k := append([]byte("kernel "), bytes.Repeat([]byte{1}, 3000)...)
	for name, img := range map[string][]byte{
		"cronos tree":          mkImageWithKernel(append(bytes.Clone(k), mkFDT("amazon,cronos", "mediatek,mt8163")...), "c", cronos618Cmdline, true),
		"no tree":              mkImageWithKernel(k, "n", cronos618Cmdline, true),
		"bytes after the tree": mkImageWithKernel(append(append(bytes.Clone(k), mkFDT("amazon,rook")...), 0, 1, 2, 3), "x", cronos618Cmdline, true),
		"rook tree, 4.9 line":  mkImageWithKernel(append(bytes.Clone(k), mkFDT("amazon,rook")...), "o", cronos49Cmdline, true),
		"bad id":               mkImageWithKernel(append(bytes.Clone(k), mkFDT("amazon,rook")...), "b", cronos618Cmdline, false),
	} {
		if _, err := checkShipped618(Rook, img); err == nil {
			t.Errorf("%s: passed as the Spot's 6.18 kernel", name)
		}
	}
	// Two trees, the Spot's second: still the Spot's.
	two := mkImageWithKernel(append(append(bytes.Clone(k), mkFDT("amazon,other")...), mkFDT("amazon,rook")...), "2", cronos618Cmdline, true)
	if _, err := checkShipped618(Rook, two); err != nil {
		t.Fatalf("two trees: %v", err)
	}
	// A cronos takes its own image, with its tree, and never the Spot's or one with no tree.
	if _, err := checkShippedCronos(cronos); err != nil {
		t.Fatal(err)
	}
	withTree := mkImageWithKernel(append(bytes.Clone(k), mkFDT("amazon,cronos", "mediatek,mt8163")...), "c", cronos618Cmdline, true)
	if _, err := checkShippedCronos(withTree); err != nil {
		t.Fatalf("a cronos image with its tree: %v", err)
	}
	for name, img := range map[string][]byte{"rook": rook, "two trees, the Spot's second": two,
		"no tree": mkImageWithKernel(k, "n", cronos618Cmdline, true)} {
		if _, err := checkShippedCronos(img); err == nil {
			t.Errorf("%s: passed as the cronos 6.18 kernel", name)
		}
	}
}

// A Spot image is refused on a cronos everywhere it could be written or put back.
func TestCronosRefusesARookImage(t *testing.T) {
	rook := mkRookImage(t, "6.18 spot")
	cur := mkCronosImage(t, "6.18.a", cronos618Cmdline, true)
	if err := (Paths{Board: Cronos}).mayOverwrite(rook); err == nil {
		t.Fatal("a cronos may overwrite a Spot image")
	}
	// Not written over: a partition holding a Spot image.
	r := newCronosRig(t, rook, nil)
	if err := r.p.writeBoot(mkCronosImage(t, "6.18.b", cronos618Cmdline, true)); err == nil || !r.holds(rook) {
		t.Fatalf("written over a Spot image: %v", err)
	}
	// Not prepared from a slot.
	r2 := newCronosRig(t, cur, nil)
	if ok, err := Prepare(r2.p, slotWith(t, rook), "618"); err == nil || ok || !r2.holds(cur) {
		t.Fatalf("a Spot kernel was prepared on a cronos: %v, %v", ok, err)
	}
	// Not put back from prev.img.
	r3 := newCronosRig(t, cur, rook)
	if err := r3.p.restore(); err == nil || !r3.holds(cur) {
		t.Fatalf("a Spot image was put back on a cronos: %v", err)
	}
}

func TestRookFailedTrialPutsBackPrevImg(t *testing.T) {
	old := mkRookImage(t, "6.18.a")
	next := mkRookImage(t, "6.18.b")
	r := newRookRig(t, old, nil)
	calls := slotsRig(t, "618b")
	if ok, err := Prepare(r.p, rookSlotWith(t, next), "618"); err != nil || !ok {
		t.Fatalf("Prepare = %v, %v", ok, err)
	}
	if !r.holds(next) {
		t.Fatal("the new kernel is not in the partition")
	}
	if b, _ := os.ReadFile(r.p.file("prev.img")); !bytes.Equal(b, old) {
		t.Fatal("prev.img is not the image replaced")
	}
	for i := 0; i < Tries; i++ { // three unsettled boots take their tries
		if again, err := Boot(r.p); err != nil || again {
			t.Fatalf("boot %d: %v, %v", i, again, err)
		}
	}
	if *calls != 0 || !r.holds(next) {
		t.Fatal("put back before the tries were used")
	}
	again, err := Boot(r.p)
	if err != nil || !again {
		t.Fatalf("Boot = %v, %v; want prev.img back and a reboot", again, err)
	}
	if !r.holds(old) {
		t.Fatal("prev.img is not back")
	}
	if *calls != 1 {
		t.Fatalf("the slot was reverted %d times", *calls)
	}
	if !r.p.bad()[sha(next)] || r.state() != "" {
		t.Fatalf("bad %v, state %q", r.p.bad(), r.state())
	}
	if ok, err := Prepare(r.p, rookSlotWith(t, next), "618"); err == nil || ok {
		t.Fatalf("written again: %v, %v", ok, err)
	}
}

func TestRookRollbackWritesExactlyThePinned49Image(t *testing.T) {
	old49 := mkRook49Image(t, "4.9")
	pinRook(t, old49)
	trial := mkRookImage(t, "6.18")
	r := newRookRig(t, trial, old49)
	if err := r.p.writeState(state{kind: "trial", tries: 0, written: sha(trial), length: len(trial), shipped: sha(trial)}); err != nil {
		t.Fatal(err)
	}
	again, err := Boot(r.p)
	if err != nil || !again {
		t.Fatalf("Boot = %v, %v; want the 4.9 image back", again, err)
	}
	if !r.holds(old49) || len(r.boot()) != len(trial)+16384 {
		t.Fatal("the 4.9 image is not back byte for byte, or the partition changed size")
	}
}

// The way back refuses what is not pinned for this board: another unit's 4.9 image, a cronos pin, a
// cronos 6.18 image; the partition is not touched.
func TestRookRefusesANonPinnedPartitionOrImage(t *testing.T) {
	mine49 := mkRook49Image(t, "4.9 this unit")
	other49 := mkRook49Image(t, "4.9 another unit")
	pinRook(t, mine49)
	pin(t, other49) // pinned for cronos only
	next := mkRookImage(t, "6.18.next")
	for name, c := range map[string]struct {
		holds []byte
		ok    bool
	}{
		"pinned 4.9":            {mine49, true},
		"Spot 6.18":             {mkRookImage(t, "6.18"), true},
		"another unit's 4.9":    {other49, false},
		"cronos 6.18":           {mkCronosImage(t, "6.18", cronos618Cmdline, true), false},
		"Spot 6.18 with bad id": {mkImageWithKernel(append([]byte("k"), mkFDT("amazon,rook")...), "b", cronos618Cmdline, false), false},
		"garbage":               {bytes.Repeat([]byte{0xa5}, 8192), false},
		"Skylight image":        {mkSkyImage(t, "sky", skyBootCmdline), false},
		"an Android boot image": {mkCronosImage(t, "amazon", "console=ttyMT0 androidboot.selinux=permissive", true), false},
	} {
		r := newRookRig(t, c.holds, nil)
		err := r.p.writeBoot(next)
		if c.ok && (err != nil || !r.holds(next)) {
			t.Errorf("%s: writeBoot = %v", name, err)
		}
		if !c.ok && (err == nil || !bytes.Equal(r.boot()[:len(c.holds)], c.holds)) {
			t.Errorf("%s: written over (%v)", name, err)
		}
	}
	// restore and RestoreTo49 refuse a kept image that is not pinned for the Spot.
	trial := mkRookImage(t, "6.18")
	r := newRookRig(t, trial, other49)
	if err := r.p.restore(); err == nil || !r.holds(trial) {
		t.Fatalf("an unpinned 4.9 image was put back: %v", err)
	}
	writeFile(r.p.file("way-back-4.9.img"), other49)
	if err := RestoreTo49(r.p); err == nil || !r.holds(trial) {
		t.Fatalf("RestoreTo49 wrote an unpinned image: %v", err)
	}
	r2 := newRookRig(t, trial, mkCronosImage(t, "6.18.c", cronos618Cmdline, true))
	if err := r2.p.restore(); err == nil || !r2.holds(trial) {
		t.Fatalf("a cronos 6.18 image was put back on a Spot: %v", err)
	}
	// Prepare refuses a cronos kernel in the slot, and a partition holding another unit's 4.9.
	r3 := newRookRig(t, trial, nil)
	if ok, err := Prepare(r3.p, rookSlotWith(t, mkCronosImage(t, "6.18.c", cronos618Cmdline, true)), "618"); err == nil || ok {
		t.Fatalf("a cronos kernel was prepared on a Spot: %v, %v", ok, err)
	}
	r4 := newRookRig(t, other49, nil)
	if ok, err := Prepare(r4.p, rookSlotWith(t, next), "618"); err == nil || ok || !r4.holds(other49) {
		t.Fatalf("written over another unit's 4.9: %v, %v", ok, err)
	}
}

func TestRookPrepareKeepsThePinned49ImageAndRestoreTo49(t *testing.T) {
	old49 := mkRook49Image(t, "4.9")
	pinRook(t, old49)
	first := mkRookImage(t, "6.18.a")
	next := mkRookImage(t, "6.18.b")
	r := newRookRig(t, first, old49)
	if ok, err := Prepare(r.p, rookSlotWith(t, next), "618"); err != nil || !ok {
		t.Fatalf("%v, %v", ok, err)
	}
	if b, _ := os.ReadFile(r.p.file("way-back-4.9.img")); !bytes.Equal(b, old49) {
		t.Fatal("the 4.9 image was not kept apart")
	}
	Settled(r.p)
	if err := RestoreTo49(r.p); err != nil || !r.holds(old49) {
		t.Fatalf("RestoreTo49 = %v", err)
	}
}

func TestRookApplyWritesNothingAndClearDropsTheTrial(t *testing.T) {
	old := mkRookImage(t, "6.18.a")
	next := mkRookImage(t, "6.18.b")
	r := newRookRig(t, old, nil)
	os.MkdirAll(filepath.Dir(r.p.Shipped), 0o755)
	os.WriteFile(r.p.Shipped, next, 0o644)
	os.WriteFile(r.p.ShippedSum, []byte(sha(next)+"\n"), 0o644)
	if w, err := Apply(r.p); w || err != nil || !r.holds(old) {
		t.Fatalf("Apply = %v, %v", w, err)
	}
	if !strings.Contains(Status(r.p), "slot's kernel: "+sha(next)) {
		t.Fatal("status does not show the slot's kernel")
	}
	// A Spot back on its pinned 4.9 with a trial and a writing mark left over.
	old49 := mkRook49Image(t, "4.9")
	pinRook(t, old49)
	r2 := newRookRig(t, old49, nil)
	r2.p.writeState(state{kind: "trial", tries: 2, written: sha(next), length: len(next), shipped: sha(next)})
	writeFile(r2.p.file("writing"), []byte(sha(next)+"\n"))
	if err := Clear(r2.p); err != nil || OnTrial(r2.p) || r2.p.exists("writing") {
		t.Fatalf("Clear = %v; trial %v, writing %v", err, OnTrial(r2.p), r2.p.exists("writing"))
	}
}

// A restore after the kernel settled finds the slot that ships the image put back by the Spot's name.
func TestRookRestoreAfterSettlingUsesTheSpotsImageName(t *testing.T) {
	old := mkRookImage(t, "6.18.a")
	next := mkRookImage(t, "6.18.b")
	r := newRookRig(t, old, nil)
	calls := slotsRig(t, "618b")
	d := t.TempDir()
	oldStore := SlotStore
	SlotStore = d
	t.Cleanup(func() { SlotStore = oldStore })
	os.Rename(rookSlotWith(t, old), filepath.Join(d, "618"))
	if ok, err := Prepare(r.p, rookSlotWith(t, next), "618"); err != nil || !ok {
		t.Fatal(ok, err)
	}
	Settled(r.p)
	if err := Restore(r.p); err != nil || !r.holds(old) {
		t.Fatalf("Restore = %v", err)
	}
	if *calls != 1 {
		t.Fatalf("slot reverted %d times, want 1", *calls)
	}
}

// A first 6.18 update on a unit whose 4.9 image is not pinned: prev.img holds the only copy of that
// image on the unit, so Prepare writes nothing over it, on a Spot and on a cronos alike.
func TestPrepareRefusesToReplaceAnUnpinned49PrevImg(t *testing.T) {
	for _, c := range []struct {
		name   string
		rig    func(t *testing.T, running, prev []byte) *rig
		img618 func(tag string) []byte
		old49  []byte
		slot   func(t *testing.T, img []byte) string
	}{
		{"rook", newRookRig, func(tag string) []byte { return mkRookImage(t, tag) }, mkRook49Image(t, "4.9 unpinned"), rookSlotWith},
		{"cronos", newCronosRig, func(tag string) []byte { return mkCronosImage(t, tag, cronos618Cmdline, true) },
			mkCronosImage(t, "4.9 unpinned", cronos49Cmdline, false), slotWith},
	} {
		t.Run(c.name, func(t *testing.T) {
			first, next := c.img618("6.18.a"), c.img618("6.18.b")
			r := c.rig(t, first, c.old49) // the install seeded prev.img with the unit's 4.9 image
			before := r.boot()
			ok, err := Prepare(r.p, c.slot(t, next), "618")
			if err == nil || ok || !strings.Contains(err.Error(), "pinned") {
				t.Fatalf("Prepare = %v, %v; want a refusal naming the missing pin", ok, err)
			}
			if !bytes.Equal(r.boot(), before) {
				t.Fatal("the partition changed")
			}
			if b, _ := os.ReadFile(r.p.file("prev.img")); !bytes.Equal(b, c.old49) {
				t.Fatal("prev.img changed")
			}
			if r.p.exists("state") || r.p.exists("prev-slot") || r.p.exists("way-back-4.9.img") {
				t.Fatal("a state file was written")
			}
			// Pinned, the same update goes ahead and keeps the 4.9 image apart.
			if c.name == "rook" {
				pinRook(t, c.old49)
			} else {
				pin(t, c.old49)
			}
			if ok, err := Prepare(r.p, c.slot(t, next), "618"); err != nil || !ok {
				t.Fatalf("pinned: Prepare = %v, %v", ok, err)
			}
			if b, _ := os.ReadFile(r.p.file("way-back-4.9.img")); !bytes.Equal(b, c.old49) {
				t.Fatal("the 4.9 image was not kept apart")
			}
		})
	}
	// A way-back-4.9.img that is not pinned is not trusted: prev.img is checked as if there were none.
	r := newRookRig(t, mkRookImage(t, "6.18.a"), []byte("not an image"))
	writeFile(r.p.file("way-back-4.9.img"), mkRook49Image(t, "kept, unpinned"))
	before := r.boot()
	if ok, err := Prepare(r.p, rookSlotWith(t, mkRookImage(t, "6.18.b")), "618"); err == nil || ok || !bytes.Equal(r.boot(), before) {
		t.Fatalf("with an unpinned way-back-4.9.img: %v, %v", ok, err)
	}
	if b, _ := os.ReadFile(r.p.file("prev.img")); string(b) != "not an image" {
		t.Fatal("prev.img changed")
	}
}

// waybackBoard is one of the two 6.18 pair boards, with its rig, images, slot and pin.
type waybackBoard struct {
	name  string
	rig   func(t *testing.T, running, prev []byte) *rig
	i618  func(t *testing.T, tag string) []byte
	i49   func(t *testing.T, tag string) []byte
	slot  func(t *testing.T, img []byte) string
	pinIt func(t *testing.T, img []byte)
}

var waybackBoards = []waybackBoard{
	{"rook", newRookRig, mkRookImage, mkRook49Image, rookSlotWith, pinRook},
	{"checkers", newCheckersRig, mkCheckersImage, mkCheckers49Image, checkersSlotWith, pinCheckers},
	{"cronos", newCronosRig,
		func(t *testing.T, tag string) []byte { return mkCronosImage(t, tag, cronos618Cmdline, true) },
		func(t *testing.T, tag string) []byte { return mkCronosImage(t, tag, cronos49Cmdline, false) },
		slotWith, pin},
}

// The reviewer's case: way-back-4.9.img damaged (truncated), the pinned 4.9 image still in prev.img.
// Prepare puts the verified image back in way-back-4.9.img before prev.img is replaced, and
// RestoreTo49 still works after the update.
func TestPrepareRepairsADamagedWayBackFromAPinnedPrevImg(t *testing.T) {
	for _, b := range waybackBoards {
		t.Run(b.name, func(t *testing.T) {
			old49 := b.i49(t, "4.9")
			b.pinIt(t, old49)
			r := b.rig(t, b.i618(t, "6.18.a"), old49)
			writeFile(r.p.file("way-back-4.9.img"), old49[:len(old49)/2])
			next := b.i618(t, "6.18.b")
			if ok, err := Prepare(r.p, b.slot(t, next), "618"); err != nil || !ok {
				t.Fatalf("Prepare = %v, %v", ok, err)
			}
			if got, _ := os.ReadFile(r.p.file("way-back-4.9.img")); !bytes.Equal(got, old49) {
				t.Fatal("way-back-4.9.img was not repaired from prev.img")
			}
			Settled(r.p)
			if err := RestoreTo49(r.p); err != nil || !r.holds(old49) {
				t.Fatalf("RestoreTo49 after the update: %v", err)
			}
		})
	}
}

// A damaged way-back-4.9.img with nothing pinned to repair it from refuses as a missing one would,
// when prev.img is not a known image.
func TestPrepareRefusesADamagedWayBackWithNoPinnedSeed(t *testing.T) {
	for _, b := range waybackBoards {
		t.Run(b.name, func(t *testing.T) {
			old49 := b.i49(t, "4.9 unpinned")
			r := b.rig(t, b.i618(t, "6.18.a"), old49)
			writeFile(r.p.file("way-back-4.9.img"), old49[:len(old49)/2])
			before := r.boot()
			if ok, err := Prepare(r.p, b.slot(t, b.i618(t, "6.18.b")), "618"); err == nil || ok || !bytes.Equal(r.boot(), before) {
				t.Fatalf("Prepare = %v, %v; want a refusal", ok, err)
			}
			if got, _ := os.ReadFile(r.p.file("prev.img")); !bytes.Equal(got, old49) {
				t.Fatal("prev.img changed")
			}
		})
	}
}

// A damaged way back that nothing verified can repair (6.18 running, a 6.18 prev.img, no pinned 4.9 at
// hand) refuses before anything is written: a new kernel would only take the unit further from 4.9.
func TestPrepareRefusesADamagedWayBackItCannotRepair(t *testing.T) {
	for _, b := range waybackBoards {
		t.Run(b.name, func(t *testing.T) {
			prev618 := b.i618(t, "6.18.a")
			r := b.rig(t, b.i618(t, "6.18.b"), prev618)
			old49 := b.i49(t, "4.9")
			writeFile(r.p.file("way-back-4.9.img"), old49[:len(old49)/2])
			before := r.boot()
			ok, err := Prepare(r.p, b.slot(t, b.i618(t, "6.18.c")), "618")
			if err == nil || ok || !strings.Contains(err.Error(), "way back to 4.9") || !bytes.Equal(r.boot(), before) {
				t.Fatalf("Prepare = %v, %v; want a refusal with the partition untouched", ok, err)
			}
			if got, _ := os.ReadFile(r.p.file("prev.img")); !bytes.Equal(got, prev618) {
				t.Fatal("prev.img changed")
			}
			if r.p.exists("state") {
				t.Fatal("a state was written")
			}
		})
	}
}

// A kept file that cannot be read (here a directory in its place) refuses, way-back and prev.img alike.
func TestPrepareRefusesOnAKeptFileReadError(t *testing.T) {
	for _, b := range waybackBoards {
		for _, name := range []string{"way-back-4.9.img", "prev.img"} {
			t.Run(b.name+" "+name, func(t *testing.T) {
				old49 := b.i49(t, "4.9")
				b.pinIt(t, old49)
				r := b.rig(t, b.i618(t, "6.18.a"), nil)
				if name == "way-back-4.9.img" {
					writeFile(r.p.file("prev.img"), old49)
				} else {
					writeFile(r.p.file("way-back-4.9.img"), old49)
				}
				if err := os.MkdirAll(r.p.file(name), 0o755); err != nil {
					t.Fatal(err)
				}
				before := r.boot()
				ok, err := Prepare(r.p, b.slot(t, b.i618(t, "6.18.b")), "618")
				if err == nil || ok || !strings.Contains(err.Error(), "can be read") || !bytes.Equal(r.boot(), before) {
					t.Fatalf("Prepare = %v, %v; want a refusal", ok, err)
				}
				if r.p.exists("state") {
					t.Fatal("a state was written")
				}
			})
		}
	}
}

// A valid way-back-4.9.img is used as before: kept as it is, and prev.img is then only the last image.
func TestPrepareUsesAValidWayBackAsBefore(t *testing.T) {
	for _, b := range waybackBoards {
		t.Run(b.name, func(t *testing.T) {
			old49 := b.i49(t, "4.9")
			b.pinIt(t, old49)
			a, c := b.i618(t, "6.18.a"), b.i618(t, "6.18.c")
			r := b.rig(t, b.i618(t, "6.18.b"), a)
			writeFile(r.p.file("way-back-4.9.img"), old49)
			if ok, err := Prepare(r.p, b.slot(t, c), "618b"); err != nil || !ok {
				t.Fatalf("Prepare = %v, %v", ok, err)
			}
			if got, _ := os.ReadFile(r.p.file("way-back-4.9.img")); !bytes.Equal(got, old49) {
				t.Fatal("way-back-4.9.img changed")
			}
			if !r.holds(c) {
				t.Fatal("the new kernel is not in the partition")
			}
		})
	}
}

// A Spot whose 4.9 image is no built-in pin, moved to 6.18 by the installer, which recorded the image's sum:
// the first update keeps that image apart, and the way back writes it.
func TestRookGoesBackToItsOwnRecorded49(t *testing.T) {
	old49 := mkRook49Image(t, "4.9 of another Spot")
	first, next := mkRookImage(t, "6.18.a"), mkRookImage(t, "6.18.b")
	r := newRookRig(t, first, old49)
	if r.p.valid49(old49) {
		t.Fatal("an unrecorded 4.9 image counts as the unit's own")
	}
	writeFile(r.p.file(unit49File), []byte(sha(old49)+"\n"))
	if ok, err := Prepare(r.p, rookSlotWith(t, next), "618"); err != nil || !ok {
		t.Fatalf("Prepare = %v, %v", ok, err)
	}
	if b, _ := os.ReadFile(r.p.file("way-back-4.9.img")); !bytes.Equal(b, old49) {
		t.Fatal("the 4.9 image was not kept apart")
	}
	if err := RestoreTo49(r.p); err != nil || !r.holds(old49) {
		t.Fatalf("RestoreTo49 = %v; 4.9 in the partition: %v", err, r.holds(old49))
	}
	// A failed first trial puts it back as well (prev.img is the 4.9 image then).
	r = newRookRig(t, first, old49)
	writeFile(r.p.file(unit49File), []byte(sha(old49)+"\n"))
	if err := r.p.restore(); err != nil || !r.holds(old49) {
		t.Fatalf("restore = %v", err)
	}
}

// What the record does not vouch for: another image, a damaged one, one not shaped as TECHO5's 4.9 image
// whatever its sum, a record that is not exactly one sum, and any image on a cronos.
func TestRecorded49Refusals(t *testing.T) {
	old49 := mkRook49Image(t, "4.9")
	lineage := mkImageWithKernel([]byte("kernel"), "l", strings.Replace(cronos49Cmdline, " techo5=linux", "", 1), false)
	r := newRookRig(t, mkRookImage(t, "6.18"), nil)
	put := func(s string) { writeFile(r.p.file(unit49File), []byte(s)) }
	put(sha(old49) + "\n")
	damaged := bytes.Clone(old49)
	damaged[page+20] ^= 1
	for name, img := range map[string][]byte{"another": mkRook49Image(t, "other"), "damaged": damaged,
		"longer": append(bytes.Clone(old49), 0), "not an image": []byte("x")} {
		if r.p.valid49(img) {
			t.Errorf("%s: taken as the unit's 4.9 image", name)
		}
	}
	put(sha(lineage) + "\n")
	if r.p.valid49(lineage) {
		t.Error("a LineageOS image was taken as TECHO5's 4.9 image")
	}
	for _, s := range []string{"", "\n", sha(old49)[:63], sha(old49) + " x\n", sha(old49) + "\n" + sha(lineage) + "\n", sha(old49) + "\r\n"} {
		put(s)
		if r.p.valid49(old49) {
			t.Errorf("record %q was taken", s)
		}
	}
	c := mkCronosImage(t, "4.9 unpinned", cronos49Cmdline, false)
	cr := newCronosRig(t, mkCronosImage(t, "6.18", cronos618Cmdline, true), c)
	writeFile(cr.p.file(unit49File), []byte(sha(c)+"\n"))
	if cr.p.valid49(c) || cr.p.mayOverwrite(c) == nil {
		t.Error("a cronos took a recorded image; it has pins only")
	}
}

// A return to 4.9 cut off after its mark leaves 6.18 running with 4.9 chosen: no 6.18 kernel is written, what is
// said names no command the Spot lacks, and running the return again finishes it.
func TestRookChosen49NamesItsOwnWayAndFinishes(t *testing.T) {
	old49 := mkRook49Image(t, "4.9")
	pinRook(t, old49)
	first := mkRookImage(t, "6.18.a")
	r := newRookRig(t, first, old49)
	if err := writeFile(r.p.file(chose49), []byte("the owner chose 4.9\n")); err != nil {
		t.Fatal(err)
	}
	ok, err := Prepare(r.p, rookSlotWith(t, mkRookImage(t, "6.18.b")), "618")
	if ok || !errors.Is(err, errChose49) || !r.holds(first) || r.state() != "" {
		t.Fatalf("Prepare = %v, %v; state %q", ok, err, r.state())
	}
	for what, said := range map[string]string{"Prepare": err.Error(), "Status": Status(r.p)} {
		if !strings.Contains(said, "6.18 installer") || strings.Contains(said, "--to-6.18") {
			t.Fatalf("%s says: %s", what, said)
		}
	}
	if err := RestoreTo49(r.p); err != nil || !r.holds(old49) || !r.p.Chose49() {
		t.Fatalf("running it again: %v, chose %v", err, r.p.Chose49())
	}
}
