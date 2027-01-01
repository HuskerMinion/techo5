// Package kernel updates the kernel of a unit that runs TECHO5's own mainline kernel (the 2nd gen
// Show 8, the Skylight Calendar 15, the 2nd gen Show 5 and the Echo Spot on 6.18) with the root
// filesystem.
//
// athena boots TECHO5's mainline kernel from its boot partition, which an update of the system slots
// never touched: a kernel fix reached a unit only through the installer. So the athena rootfs carries
// the kernel it was tested with (the released boot image, its tuning slot empty), and once that slot
// has proved itself (committed good) the kernel goes to the boot partition the way the installer puts
// it there: the unit's own amp tuning, taken from the boot partition as it is, in the slot, the header
// id made again.
//
// A new kernel is on trial, as a new slot is: it has three boots to settle, which boot.sh decides (the
// daemon up five minutes, with a network and the hardware that comes up late). Every boot takes a try
// (Boot); one that settles commits it (Settled). One that runs out of tries puts the previous boot
// image back, which is kept for that, and is not written again. A kernel that never gets as far as
// boot.sh (a hang or a panic before it, an /init that cannot find the store) cannot be caught here;
// the only way back from one is the way the unit was installed (mtkclient), so kernels are tested on
// units before they are released.
//
// The Skylight's kernel (Board Skylight) is the same story in another partition: the stock U-Boot
// starts the recovery partition (misc says boot-recovery), and that is where TECHO5's kernel lives.
// Nothing of the unit's own is in it, so the slot's image is written as it is, and only over an image
// that is TECHO5's Skylight kernel already: never over Android's recovery, never as the installer
// image. A kernel on trial that reaches the store's /init but cannot hand over to a slot is put back
// by that /init (tools/linux/skylight/init). Recovery is the only partition the stock U-Boot starts
// TECHO5 from, and the trial kernel is written over the previous one there, so two cases have no way
// back from the unit itself: a power cut during writeBoot (recovery holds part of each image), and a
// kernel that panics before /init (panic=10 restarts it for good). Both need Loader mode
// (docs/install-skylight.md). A spare partition with a one-shot boot from misc would close that
// window, but it rests on U-Boot behavior no unit has tried.
//
// Except when every try failed for want of a network alone: the daemon settled and the hardware was
// there, but there was never a default route (NoRoute, from boot.sh). That may be the kernel's Wi-Fi,
// or only the router being down, which says nothing about the kernel. Its tries are used up and the
// previous kernel is put back all the same, since a kernel that breaks Wi-Fi would otherwise leave
// the unit unreachable for good; but it is not marked bad, and is written again RetryAfter later.
//
// The 2nd gen Show 5 (Cronos) and the Echo Spot (Rook) on TECHO5's 6.18 kernel are one story told
// twice (the 6.18 pair): the kernel goes to the boot partition with the slot that carries its modules
// (Prepare), and the way back to Amazon's 4.9 is a boot image pinned by its sha256. What differs is
// in the board table (boardSpecs): the image's name in a slot, how TECHO5's 6.18 image is told, and
// which 4.9 images are pinned.
//
// The state is a directory on the data partition, which every slot shares:
//
//	state       trial <tries> <written sha256> <written length> <shipped sha256>
//	            | good <written sha256> <written length> <shipped sha256>
//	            | failed <shipped sha256>   (the previous kernel could not be put back: nothing more
//	                                         is done until someone looks; Restore, or the installer)
//	prev.img    the kernel partition's image before the last write (its own length)
//	prev.sha256 its sha256
//	prev-slot   6.18 pair: the 6.18 slot (618 or 618b) the kernel on trial replaced; a failed trial makes
//	            it active again (Prepare, revertSlot); removed when the kernel settles
//	way-back-4.9.img  6.18 pair: the pinned 4.9 image, kept once the first 6.18 update replaced it in
//	            prev.img (nothing writes it back by itself; it is the host's way back to 4.9)
//	chose-4.9   6.18 pair: the owner chose 4.9 (restore --to-4.9); while it is there no 6.18 kernel is
//	            written, by Prepare or anything else; removed by restore --to-6.18 (RestoreTo618,
//	            cronos) or by the host's installer
//	bad         shipped kernels that failed their trial, one sha256 a line
//	writing     6.18 pair: a write of the kernel's partition began and has not read back whole yet; while
//	            it is there, the partition may be written over with a checked image (writeBoot);
//	            Clear drops it once the partition holds a known image again
//	noroute     <shipped sha256> <n> <tries>: boots of the kernel on trial that had everything but a
//	            network, and the tries left at the last one counted (a boot is counted once)
//	retry       <shipped sha256> <unix time>: a kernel put back for want of a network alone, and when
//	            (0: before the clock was set; the first Apply with a set clock puts the time in)
package kernel

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Tries is how many boots a new kernel has to settle in, as slotctl gives a new slot.
const Tries = 3

// RetryAfter is how long a kernel put back for want of a network alone waits before it is written
// again. Not sooner: one whose Wi-Fi is broken would take the unit off the network for its three
// tries every time, and the kernel before it brings the network back within minutes.
const RetryAfter = 24 * time.Hour

// now is the clock; tests set their own.
var now = time.Now

// Board is whose kernel it is: which partition holds it, and how the slot's image becomes the one
// written there.
type Board int

const (
	// Athena is the 2nd gen Show 8: the boot partition, the slot's image filled with the unit's own amp
	// tuning from the image there.
	Athena Board = iota
	// Skylight is the Skylight Calendar 15: the recovery partition, the slot's image as it is.
	Skylight
	// Cronos is the 2nd gen Show 5 on TECHO5's Linux 6.18: the boot partition, the slot's image as it
	// is (no tuning slot). The kernel before it is Amazon's 4.9 boot image the unit came with, which
	// is what a failed first trial puts back (pinnedCronos49), or the 6.18 image the update replaced.
	// The first 6.18 image is put there by the host's install tool, seeding the trial (docs:
	// NOTES-CRONOS-INSTALL-PLAN.md); every later one by Prepare, together with the slot that carries
	// it (NOTES-CRONOS-618-AB.md). Apply does nothing here: a new kernel needs its own slot's modules
	// to boot, so it is written before that slot is first booted, not after it committed.
	Cronos
	// Rook is the Echo Spot on TECHO5's Linux 6.18: Cronos's story on another board (the boot
	// partition, the slot's image as it is, written by Prepare with its slot, Apply doing nothing).
	// Its 4.9 boot image is built per unit (install-spot.py, from the unit's own LineageOS boot image),
	// so a pin in pinnedRook49 covers one unit only; any other Spot's is the one its 6.18 installer
	// recorded on the unit (unit49File).
	Rook
	// Checkers is the 1st gen Show 5 on TECHO5's Linux 6.18: Rook's story on the Show 5's partitions (the
	// boot partition, the slot's image as it is, written by Prepare with its slot). No 4.9 image is
	// pinned for it: nothing has shown that every unit runs the same one, so the way back is the one its
	// 6.18 installer recorded on the unit (unit49File).
	Checkers
	// Crown is the 1st gen Show 8 on TECHO5's Linux 6.18: Checkers's story on another board.
	Crown
)

// boardSpec is what the code needs to know of a board, one row a board (boardSpecs).
type boardSpec struct {
	partition string // the eMMC partition the kernel is in
	image     string // the shipped image's name in a slot's usr/share/techo5/kernel
	// pair618: the kernel goes with a slot of the 6.18 pair (Prepare, revertSlot), the way back is a
	// pinned 4.9 image, and Apply writes nothing.
	pair618 bool
	// pinned49 are the board's 4.9 boot images by their sha256 (a pointer: tests swap the map).
	pinned49 *map[string]string
	// unit49: the 4.9 image is built per unit, so the one the 6.18 installer recorded counts too.
	unit49 bool
	// boot618 tells TECHO5's 6.18 image for the board.
	boot618 func(*image) bool
	// rootKey is the T5_ROOTFS_KEY of the board's 6.18 root (6.18 pair).
	rootKey string
	what    string // the board, for people
	// to618 is how the owner of a unit that chose 4.9 gets 6.18 again, as the messages say it (6.18 pair).
	to618 string
}

var boardSpecs = map[Board]boardSpec{
	Athena:   {partition: "boot", image: "boot-athena.img", what: "the 2nd gen Show 8"},
	Skylight: {partition: "recovery", image: "boot-skylight.img", what: "the Skylight Calendar"},
	Cronos: {partition: "boot", image: "boot-cronos.img", pair618: true, pinned49: &pinnedCronos49,
		boot618: cronos618Boot, rootKey: "arm-cronos618", what: "the 2nd gen Show 5",
		to618: "`techo5 tools kernel restore --to-6.18`"},
	Rook: {partition: "boot", image: "boot-rook.img", pair618: true, pinned49: &pinnedRook49, unit49: true,
		boot618: rookBoot, rootKey: "arm-rook618", what: "the Echo Spot",
		// RestoreTo618 is the Show 5's only: a Spot on 4.9 is moved by the installer again.
		to618: "the Linux 6.18 installer is run again from a computer"},
	Checkers: {partition: "boot", image: "boot-checkers.img", pair618: true, pinned49: &pinnedCheckers49, unit49: true,
		boot618: checkers618Boot, rootKey: "arm-checkers618", what: "the 1st gen Show 5",
		to618: "the Linux 6.18 installer is run again from a computer"},
	Crown: {partition: "boot", image: "boot-crown.img", pair618: true, pinned49: &pinnedCrown49, unit49: true,
		boot618: crown618Boot, rootKey: "arm-crown618", what: "the 1st gen Show 8",
		to618: "the Linux 6.18 installer is run again from a computer"},
}

func (b Board) spec() boardSpec { return boardSpecs[b] }

// Partition is the name of the eMMC partition the board's kernel is in.
func (b Board) Partition() string {
	if p := b.spec().partition; p != "" {
		return p
	}
	return "boot"
}

// pair618 is whether the board's kernel goes with a slot of the 6.18 pair (Cronos, Rook, Checkers, Crown).
func (b Board) pair618() bool { return b.spec().pair618 }

// pinned49 is the name of a 4.9 boot image pinned for the board with this sha256, or "".
func (b Board) pinned49(sum string) string {
	if m := b.spec().pinned49; m != nil {
		return (*m)[sum]
	}
	return ""
}

// is618 is whether im is TECHO5's 6.18 image for the board (false off the 6.18 pair).
func (b Board) is618(im *image) bool {
	f := b.spec().boot618
	return f != nil && f(im)
}

// To618 is how a unit of the board that chose 4.9 gets 6.18 again, for a message that says "until ...".
func (b Board) To618() string { return b.spec().to618 }

// slotImage is where a slot's root filesystem carries the board's kernel, relative to the slot.
func (b Board) slotImage() string { return "usr/share/techo5/kernel/" + b.spec().image }

// Paths are where everything is. Default and SkylightDefault are the units'; tests use their own.
type Paths struct {
	Board      Board
	Shipped    string // the slot's boot image, as released (athena's: its tuning slot empty)
	ShippedSum string // its sha256, hex (sha256sum's format is taken too)
	Boot       string // the partition the kernel is in (Board.Partition)
	Dir        string // the state directory
	Fw         string // cronos: where the mic FPGA program is kept (install-fpga-fw.sh), for RestoreTo618
}

// Default are athena's paths. Boot is found by its partition name at run time (PartitionDevice).
var Default = Paths{
	Board:      Athena,
	Shipped:    "/usr/share/techo5/kernel/boot-athena.img",
	ShippedSum: "/usr/share/techo5/kernel/boot-athena.img.sha256",
	Dir:        "/data/techo5-linux/kernel",
}

// SkylightDefault are the Skylight's, with the same state directory: OnTrial reads either.
var SkylightDefault = Paths{
	Board:      Skylight,
	Shipped:    "/usr/share/techo5/kernel/boot-skylight.img",
	ShippedSum: "/usr/share/techo5/kernel/boot-skylight.img.sha256",
	Dir:        Default.Dir,
}

// CronosDefault are the 2nd gen Show 5's on 6.18, with the same state directory: OnTrial reads any.
var CronosDefault = Paths{
	Board:      Cronos,
	Shipped:    "/usr/share/techo5/kernel/boot-cronos.img",
	ShippedSum: "/usr/share/techo5/kernel/boot-cronos.img.sha256",
	Dir:        Default.Dir,
	Fw:         "/data/techo5-linux/fw",
}

// RookDefault are the Echo Spot's on 6.18, with the same state directory.
var RookDefault = Paths{
	Board:      Rook,
	Shipped:    "/usr/share/techo5/kernel/boot-rook.img",
	ShippedSum: "/usr/share/techo5/kernel/boot-rook.img.sha256",
	Dir:        Default.Dir,
}

// CheckersDefault are the 1st gen Show 5's on 6.18, with the same state directory.
var CheckersDefault = Paths{
	Board:      Checkers,
	Shipped:    "/usr/share/techo5/kernel/boot-checkers.img",
	ShippedSum: "/usr/share/techo5/kernel/boot-checkers.img.sha256",
	Dir:        Default.Dir,
}

// CrownDefault are the 1st gen Show 8's on 6.18, with the same state directory.
var CrownDefault = Paths{
	Board:      Crown,
	Shipped:    "/usr/share/techo5/kernel/boot-crown.img",
	ShippedSum: "/usr/share/techo5/kernel/boot-crown.img.sha256",
	Dir:        Default.Dir,
}

// Log takes the lines worth keeping in the boot log.
var Log = func(format string, a ...any) { fmt.Fprintf(os.Stderr, "kernel: "+format+"\n", a...) }

type state struct {
	kind    string // "", "trial", "good" or "failed"
	tries   int
	written string
	length  int
	shipped string
}

// BackTo618Unfinished is whether a way back to 6.18 (RestoreTo618) began and the unit still boots 4.9:
// a kernel trial whose slot to go back to is a 4.9 one.
func BackTo618Unfinished(p Paths) bool {
	if !OnTrial(p) {
		return false
	}
	b, err := os.ReadFile(p.file("prev-slot"))
	s := strings.TrimSpace(string(b))
	return err == nil && (s == "a" || s == "b")
}

// OnTrial is whether a kernel is on trial now: a system update waits until it is over, so that a bad
// kernel does not take a new slot down with it (update.installRootfs).
func OnTrial(p Paths) bool {
	s, err := p.readState()
	return err == nil && s.kind == "trial"
}

// ShippedNow is the sha256 of the shipped image the kernel state says is in the partition (good or on
// trial), or "" when no state says (none, failed, unreadable).
func ShippedNow(p Paths) string {
	s, err := p.readState()
	if err != nil || (s.kind != "good" && s.kind != "trial") {
		return ""
	}
	return s.shipped
}

// StateKind is the kernel trial state's kind: "" (none), "trial", "good" or "failed"; an unreadable state
// file is "unreadable". A slot update is refused on trial, failed and unreadable: the slot it would
// overwrite is the one the kernel trial's rollback needs (prev.img was the kernel of that slot).
func StateKind(p Paths) string {
	s, err := p.readState()
	if err != nil {
		return "unreadable"
	}
	return s.kind
}

func (p Paths) file(name string) string { return filepath.Join(p.Dir, name) }

// exists says whether the state file name is there.
func (p Paths) exists(name string) bool {
	_, err := os.Stat(p.file(name))
	return err == nil
}

func isSum(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range s {
		if !strings.ContainsRune("0123456789abcdef", c) {
			return false
		}
	}
	return true
}

func (p Paths) readState() (state, error) {
	b, err := os.ReadFile(p.file("state"))
	if errors.Is(err, os.ErrNotExist) {
		return state{}, nil
	}
	if err != nil {
		return state{}, err
	}
	f := strings.Fields(string(b))
	num := func(s string, lo, hi int) (int, bool) {
		n, err := strconv.Atoi(s)
		return n, err == nil && n >= lo && n <= hi
	}
	const maxLen = 64 << 20
	switch {
	case len(f) == 5 && f[0] == "trial":
		t, ok1 := num(f[1], 0, Tries)
		n, ok2 := num(f[3], 1, maxLen)
		if ok1 && ok2 && isSum(f[2]) && isSum(f[4]) {
			return state{kind: "trial", tries: t, written: f[2], length: n, shipped: f[4]}, nil
		}
	case len(f) == 4 && f[0] == "good":
		n, ok := num(f[2], 1, maxLen)
		if ok && isSum(f[1]) && isSum(f[3]) {
			return state{kind: "good", written: f[1], length: n, shipped: f[3]}, nil
		}
	case len(f) == 3 && f[0] == "good" && isSum(f[1]) && isSum(f[2]):
		// Written before good carried the length (the first test builds): no shortcut in Apply.
		return state{kind: "good", written: f[1], shipped: f[2]}, nil
	case len(f) == 2 && f[0] == "failed" && isSum(f[1]):
		return state{kind: "failed", shipped: f[1]}, nil
	}
	return state{}, fmt.Errorf("state file says %q", strings.TrimSpace(string(b)))
}

func (p Paths) writeState(s state) error {
	var line string
	switch s.kind {
	case "trial":
		line = fmt.Sprintf("trial %d %s %d %s", s.tries, s.written, s.length, s.shipped)
	case "good":
		line = fmt.Sprintf("good %s %d %s", s.written, s.length, s.shipped)
	case "failed":
		line = "failed " + s.shipped
	default:
		err := os.Remove(p.file("state"))
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err == nil {
			syncDir(p.Dir)
		}
		return err
	}
	return writeFile(p.file("state"), []byte(line+"\n"))
}

// writeFile writes atomically and durably: a temporary file, synced, renamed over the old one, and
// the directory synced, so that a power cut leaves the old file or the new one.
func writeFile(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	syncDir(filepath.Dir(path))
	return nil
}

func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		d.Close()
	}
}

func (p Paths) bad() map[string]bool {
	m := map[string]bool{}
	b, _ := os.ReadFile(p.file("bad"))
	for _, l := range strings.Fields(string(b)) {
		m[l] = true
	}
	return m
}

func (p Paths) markBad(shipped string) error {
	if shipped == "" || p.bad()[shipped] {
		return nil
	}
	b, _ := os.ReadFile(p.file("bad"))
	return writeFile(p.file("bad"), append(b, []byte(shipped+"\n")...))
}

// readBoot is the whole partition the kernel is in.
func (p Paths) readBoot() ([]byte, error) {
	f, err := os.Open(p.Boot)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	dropCache(f)
	return io.ReadAll(f)
}

// writeBoot writes img at the start of the kernel's partition, syncs, and reads it back past the cache.
// On the Skylight this overwrites the only kernel the unit boots: a power cut before the sync leaves
// it needing Loader mode (see the package comment).
func (p Paths) writeBoot(img []byte) error {
	// Never over anything but TECHO5's athena kernel (uboot.go): U-Boot in the boot partition stays.
	if p.Board == Athena {
		part, err := p.readBoot()
		if err != nil {
			return err
		}
		if err := p.checkBootPartition(part); err != nil {
			return fmt.Errorf("the boot partition: %w; not writing it", err)
		}
	}
	// The 6.18 pair: only over TECHO5's 6.18 image for the board, or over a 4.9 boot image the unit is
	// known by (the way back). Never over anything else the boot partition may hold, except what a write of ours left
	// half done (the "writing" mark): the way back then writes a checked image over it, rather than
	// refusing the partition that write spoiled.
	if p.Board.pair618() {
		part, err := p.readBoot()
		if err != nil {
			return err
		}
		if err := p.mayOverwrite(part); err != nil {
			if !p.exists("writing") {
				return fmt.Errorf("the boot partition: %w; not writing it", err)
			}
			if ierr := p.mayOverwrite(img); ierr != nil {
				return fmt.Errorf("the boot partition, left half written: the image to write: %w; not writing it", ierr)
			}
			Log("the boot partition holds a write of ours that did not finish; writing a checked image over it")
		}
	}
	f, err := os.OpenFile(p.Boot, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	if size, err := f.Seek(0, io.SeekEnd); err != nil {
		return err
	} else if int64(len(img)) > size {
		return fmt.Errorf("%d bytes do not fit the %d-byte %s partition", len(img), size, p.Board.Partition())
	}
	// Marked only now, just before the partition changes: a write that fails before this leaves it
	// as it was, and no mark that would let a later write past the guard.
	// One already there (the way back over a half write) stays as it is: a full data partition must
	// not stop that write.
	if p.Board.pair618() && !p.exists("writing") {
		if err := writeFile(p.file("writing"), []byte(sha(img)+"\n")); err != nil {
			return fmt.Errorf("marking the write: %w", err)
		}
		syncDir(p.Dir)
	}
	if _, err := f.WriteAt(img, 0); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	dropCache(f)
	back := make([]byte, len(img))
	if _, err := f.ReadAt(back, 0); err != nil {
		return err
	}
	if !bytes.Equal(back, img) {
		return fmt.Errorf("the %s partition does not read back what was written", p.Board.Partition())
	}
	if p.Board.pair618() {
		// Whole and read back: the usual guard applies again once the mark is gone. The write itself
		// succeeded, so a mark that will not go is not a failed write (the callers would put the
		// previous kernel back over a good one); it is said loudly instead, since left there it lets
		// a later write past the guard. Clear drops it while the partition holds a known image.
		if err := os.Remove(p.file("writing")); err != nil && !errors.Is(err, os.ErrNotExist) {
			Log("THE WRITING MARK COULD NOT BE REMOVED (%v): the %s partition is whole, but until %s is gone a later write is not checked against what the partition holds",
				err, p.Board.Partition(), p.file("writing"))
		} else {
			syncDir(p.Dir)
		}
	}
	return nil
}

// shipped is the slot's kernel, checked against its sum and as an image. ok false: this slot carries
// none.
func (p Paths) shipped() (img []byte, sum string, ok bool, err error) {
	img, err = os.ReadFile(p.Shipped)
	if errors.Is(err, os.ErrNotExist) {
		return nil, "", false, nil
	}
	if err != nil {
		return nil, "", false, err
	}
	s, err := os.ReadFile(p.ShippedSum)
	if err != nil {
		return nil, "", false, fmt.Errorf("the slot's kernel has no sum: %w", err)
	}
	want := strings.Fields(string(s))
	sum = sha(img)
	if len(want) == 0 || !strings.EqualFold(want[0], sum) {
		return nil, "", false, fmt.Errorf("the slot's kernel is %s, its sum says %s", sum, strings.TrimSpace(string(s)))
	}
	if _, err := p.Board.checkShipped(img); err != nil {
		return nil, "", false, fmt.Errorf("the slot's kernel: %w", err)
	}
	return img, sum, true, nil
}

// sumNumbers reads a "<sha256> <number>..." file holding want numbers; ok false when it is missing,
// unreadable, of another shape or for another kernel.
func (p Paths) sumNumbers(name, shipped string, want int) (n []int64, ok bool) {
	b, err := os.ReadFile(p.file(name))
	if err != nil {
		return nil, false
	}
	f := strings.Fields(string(b))
	if len(f) != want+1 || f[0] != shipped {
		return nil, false
	}
	for _, x := range f[1:] {
		v, err := strconv.ParseInt(x, 10, 64)
		if err != nil {
			return nil, false
		}
		n = append(n, v)
	}
	return n, true
}

// noRoutes is how many boots of the kernel on trial had everything but a network, and the tries left
// at the last of them (-1 for none).
func (p Paths) noRoutes(shipped string) (n int64, tries int64) {
	if v, ok := p.sumNumbers("noroute", shipped, 2); ok {
		return v[0], v[1]
	}
	return 0, -1
}

// clockSet is whether t comes from a clock that has been set: athena's RTC has no battery, and early
// in a boot, before NTP, the clock can say 1970.
func clockSet(t time.Time) bool { return t.Year() >= 2020 }

func (p Paths) removeFile(name string) {
	if err := os.Remove(p.file(name)); err == nil {
		syncDir(p.Dir)
	}
}

// removeFileErr removes a state file and says whether it is gone (a missing file is gone).
func (p Paths) removeFileErr(name string) error {
	err := os.Remove(p.file(name))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err == nil {
		syncDir(p.Dir)
	}
	return nil
}

// NoRoute says this boot of the kernel on trial had everything it needs to settle but a network: the
// daemon up, the hardware there, and never a default route. The boot has used its try all the same.
func NoRoute(p Paths) error {
	s, err := p.readState()
	if err != nil || s.kind != "trial" {
		return err
	}
	n, tries := p.noRoutes(s.shipped)
	if tries == int64(s.tries) {
		return nil // this boot is counted already
	}
	n++
	Log("this boot of the kernel on trial had no network, and nothing else wrong (%d so far)", n)
	return writeFile(p.file("noroute"), []byte(fmt.Sprintf("%s %d %d\n", s.shipped, n, s.tries)))
}

// Status says what the state is, for people.
func Status(p Paths) string {
	s, err := p.readState()
	var b strings.Builder
	switch {
	case err != nil:
		fmt.Fprintf(&b, "state: unreadable: %v\n", err)
	case s.kind == "trial":
		fmt.Fprintf(&b, "state: on trial, %d boots left; written %s, shipped %s\n", s.tries, s.written, s.shipped)
	case s.kind == "good":
		fmt.Fprintf(&b, "state: good; written %s, shipped %s\n", s.written, s.shipped)
	case s.kind == "failed":
		fmt.Fprintf(&b, "state: FAILED: kernel %s failed its trial and the previous one could not be put back; "+
			"nothing more is written (restore, or the installer)\n", s.shipped)
	default:
		b.WriteString("state: none (no kernel written by an update)\n")
	}
	if _, sum, ok, err := p.shipped(); err != nil {
		fmt.Fprintf(&b, "slot's kernel: %v\n", err)
	} else if ok {
		fmt.Fprintf(&b, "slot's kernel: %s\n", sum)
	} else {
		b.WriteString("slot's kernel: none\n")
	}
	if p.Board.pair618() && p.Chose49() {
		fmt.Fprintf(&b, "choice: 4.9 chosen by the owner; no 6.18 kernel is written until %s\n", p.Board.To618())
	}
	if p.Board == Cronos && BackTo618Unfinished(p) {
		b.WriteString("way back to 6.18: begun and not finished (the kernel is on trial and its slot to go back to is a 4.9 one)\n")
	}
	for s := range p.bad() {
		fmt.Fprintf(&b, "bad: %s\n", s)
	}
	for _, name := range []string{"noroute", "retry"} {
		if f, err := os.ReadFile(p.file(name)); err == nil {
			fmt.Fprintf(&b, "%s: %s\n", name, strings.TrimSpace(string(f)))
		}
	}
	return b.String()
}

// Boot runs early at every boot. A kernel on trial takes a try; one with none left is replaced by
// the previous image and marked bad, and reboot says to reboot into it.
func Boot(p Paths) (reboot bool, err error) {
	s, err := p.readState()
	if err != nil || s.kind != "trial" {
		return false, err
	}
	boot, err := p.readBoot()
	if err != nil {
		return false, err
	}
	if len(boot) < s.length || sha(boot[:s.length]) != s.written {
		// The state went down before the write, and the write never happened (or the image was
		// replaced since by other means): there is nothing on trial.
		Log("the %s partition does not hold the kernel on trial; the trial is dropped", p.Board.Partition())
		return false, p.writeState(state{})
	}
	if s.tries > 0 {
		s.tries--
		Log("the kernel is on trial, %d boots left after this one", s.tries)
		return false, p.writeState(s)
	}
	n, _ := p.noRoutes(s.shipped)
	netOnly := n >= Tries
	if netOnly {
		Log("the kernel used all its tries without a network and nothing else wrong; putting the previous one back, "+
			"and this one is tried again in %v", RetryAfter)
	} else {
		Log("the kernel used all its tries without settling; putting the previous one back")
		if err := p.markBad(s.shipped); err != nil {
			return false, err
		}
	}
	if err := p.restore(); err != nil {
		Log("THE PREVIOUS KERNEL COULD NOT BE PUT BACK: %v; leaving the %s partition as it is", err, p.Board.Partition())
		return false, errors.Join(err, p.writeState(state{kind: "failed", shipped: s.shipped}))
	}
	p.revertSlot()
	if netOnly {
		// This runs early in the boot, often before the clock is set: then the time is left for
		// Apply to put in.
		var at int64
		if t := now(); clockSet(t) {
			at = t.Unix()
		}
		if err := p.stampRetry(s.shipped, at); err != nil {
			return false, err
		}
	}
	p.removeFile("noroute")
	return true, p.writeState(state{})
}

func (p Paths) stampRetry(shipped string, at int64) error {
	return writeFile(p.file("retry"), []byte(fmt.Sprintf("%s %d\n", shipped, at)))
}

// Settled commits a kernel on trial: it has run long enough, with what it drives working.
func Settled(p Paths) error {
	s, err := p.readState()
	if err != nil || s.kind != "trial" {
		return err
	}
	Log("the kernel settled; it is good")
	if err := p.writeState(state{kind: "good", written: s.written, length: s.length, shipped: s.shipped}); err != nil {
		return err
	}
	p.removeFile("noroute")
	p.removeFile("retry")
	// The trial is over: the slot it came with is the pair's good one now, and what a later kernel
	// restore does with the slots is the init's fall-back, not this.
	p.removeFile("prev-slot")
	return nil
}

// Apply writes the slot's kernel to its partition when that holds another one. reboot says it was
// written, and the unit should boot into it now. Nothing is written while a kernel is on trial or
// after a failed restore, for a kernel that failed, or when the partition does not hold what this
// board's installer put there: on athena, a tuning the installer knows; on the Skylight, TECHO5's own
// Skylight kernel.
func Apply(p Paths) (reboot bool, err error) {
	s, err := p.readState()
	if err != nil {
		return false, err
	}
	if s.kind == "trial" || s.kind == "failed" {
		return false, nil
	}
	if p.Board.pair618() {
		if p.Chose49() {
			Log("4.9 was chosen by the owner; no 6.18 kernel is written")
		}
		// Not here, after the slot committed: that slot would have had to boot a kernel it has no
		// modules for. Prepare writes the kernel when the slot is installed (see Prepare).
		return false, nil
	}
	img, sum, ok, err := p.shipped()
	if err != nil || !ok {
		return false, err
	}
	if p.bad()[sum] {
		Log("the slot's kernel %s failed its trial before; not written again", sum)
		return false, nil
	}
	if v, ok := p.sumNumbers("retry", sum, 1); ok {
		t := now()
		at := time.Unix(v[0], 0)
		since := t.Sub(at)
		switch {
		case !clockSet(t):
			Log("the slot's kernel %s had no network on any of its tries; it waits for the clock", sum)
			return false, nil
		case v[0] == 0 || !clockSet(at) || since < 0:
			// Put back before the clock was set, or with one that has since gone back: the day
			// starts now.
			Log("the slot's kernel %s had no network on any of its tries; it is tried again in %v", sum, RetryAfter)
			return false, p.stampRetry(sum, t.Unix())
		case since < RetryAfter:
			Log("the slot's kernel %s had no network on any of its tries; it is tried again in %v",
				sum, (RetryAfter - since).Round(time.Minute))
			return false, nil
		}
	}
	part, err := p.readBoot()
	if err != nil {
		return false, err
	}
	// The kernel this wrote and committed is still there: up to date, whatever else holds.
	if s.kind == "good" && s.shipped == sum && s.length > 0 && len(part) >= s.length && sha(part[:s.length]) == s.written {
		return false, nil
	}
	partName := p.Board.Partition()
	cur, err := parseImage(part)
	if err != nil {
		return false, fmt.Errorf("the %s partition: %w", partName, err)
	}
	if !cur.idOK() {
		return false, fmt.Errorf("the %s partition's header id does not match its contents; not touching it", partName)
	}
	if err := p.checkBootPartition(part); err != nil {
		return false, fmt.Errorf("the %s partition: %w; not touching it", partName, err)
	}
	filled, what, err := p.Board.toWrite(cur, img)
	if err != nil || filled == nil {
		return false, err // nil and no error: up to date
	}
	if f, err := parseImage(filled); err != nil || !f.idOK() {
		return false, errors.New("the kernel to write does not check out")
	}
	prev := part[:cur.extent]
	if err := writeFile(p.file("prev.img"), prev); err != nil {
		return false, fmt.Errorf("keeping the previous kernel: %w", err)
	}
	if err := writeFile(p.file("prev.sha256"), []byte(sha(prev)+"\n")); err != nil {
		return false, err
	}
	trial := state{kind: "trial", tries: Tries, written: sha(filled), length: len(filled), shipped: sum}
	if err := p.writeState(trial); err != nil {
		return false, err
	}
	// A new trial counts its own boots without a network.
	p.removeFile("noroute")
	p.removeFile("retry")
	// Everything about the trial is on the disk before the kernel's partition changes.
	syncAll()
	Log("writing the slot's kernel %s into %s%s", sum, partName, what)
	if err := p.writeBoot(filled); err != nil {
		Log("the write failed (%v); putting the previous kernel back", err)
		if rerr := p.restore(); rerr != nil {
			Log("THE PREVIOUS KERNEL COULD NOT BE PUT BACK: %v", rerr)
			return false, errors.Join(fmt.Errorf("writing the kernel: %w", err),
				fmt.Errorf("putting the previous one back: %w", rerr),
				p.writeState(state{kind: "failed", shipped: sum}))
		}
		return false, errors.Join(fmt.Errorf("writing the kernel: %w", err), p.writeState(s))
	}
	return true, nil
}

// Restore puts the kept previous kernel back by hand (from the USB shell, say): a kernel that settled
// but does not work. The kernel the slot carries is marked bad, so it is not written again.
func Restore(p Paths) error {
	s, err := p.readState()
	if err != nil {
		return err
	}
	if err := p.restore(); err != nil {
		return err
	}
	var slot string
	var slotErr error
	if p.exists("prev-slot") {
		slot, slotErr = p.revertSlot()
	} else {
		slot, slotErr = p.revertToSlotShipping()
	}
	if s.shipped != "" {
		if err := p.markBad(s.shipped); err != nil {
			return err
		}
	} else if _, sum, ok, err := p.shipped(); err == nil && ok {
		if err := p.markBad(sum); err != nil {
			return err
		}
	}
	if err := p.writeState(state{}); err != nil {
		return err
	}
	// By hand, a slot that could not be made active stops the restore before its reboot: the slot this
	// unit runs can have the same release and build, and the init would boot it again with the older
	// kernel image.
	if slotErr != nil {
		return fmt.Errorf("the previous kernel is back, but slot %s, the one it belongs to, could not be made active (%w); "+
			"make it active (slotctl switch %s) before restarting", slot, slotErr, slot)
	}
	return nil
}

// Clear drops the trial state (state, noroute, retry, prev-slot; writing over a known image) without touching the partition: for a unit
// that is back on its old kernel (4.9 on a cronos or a Spot, after a rescue or an install that failed
// after the trial was seeded) where a leftover "trial" blocks every slot update (OnTrial). The caller must
// be running that old kernel; the files kept for a restore (prev.img, bad) stay.
func Clear(p Paths) error {
	// A way back to 6.18 left part done (restore --to-6.18, prev-slot a or b) was the owner leaving 4.9
	// chosen until then: clearing it keeps 4.9, so the mark that holds updates off 6.18 comes back.
	if back, err := os.ReadFile(p.file("prev-slot")); err == nil {
		if s := strings.TrimSpace(string(back)); s == "a" || s == "b" {
			if err := writeFile(p.file(chose49), []byte("cleared a way back to 6.18 left part done\n")); err != nil {
				return err
			}
		}
	}
	for _, n := range []string{"state", "noroute", "retry", "prev-slot"} {
		if err := os.Remove(p.file(n)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	// The writing mark goes only when the partition holds a known image again (a rescue wrote one, or
	// the way back did): over a partition that is still half written it is the way back's only way
	// past the guard, and a partition that holds something unknown after a rescue can only ever get a
	// checked image from it.
	if p.exists("writing") {
		if part, err := p.readBoot(); err == nil && p.mayOverwrite(part) == nil {
			if err := os.Remove(p.file("writing")); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		} else {
			Log("the boot partition does not hold a known kernel; the mark of an unfinished write stays, so Restore can still write a checked one over it")
		}
	}
	syncDir(p.Dir)
	return nil
}

// restore writes the kept previous image back, after checking it is the one kept.
func (p Paths) restore() error {
	prev, err := os.ReadFile(p.file("prev.img"))
	if err != nil {
		return fmt.Errorf("the previous kernel: %w", err)
	}
	want, _ := os.ReadFile(p.file("prev.sha256"))
	if f := strings.Fields(string(want)); len(f) == 0 || f[0] != sha(prev) {
		return errors.New("the kept previous kernel does not match its sum; not writing it")
	}
	im, err := parseImage(prev)
	if err != nil {
		return errors.New("the kept previous kernel is not a whole boot image; not writing it")
	}
	// The 4.9 image on the 6.18 pair's boards has a header id that does not verify (its builder's
	// own); it is accepted by its sha256 over its own length, when that is one pinned for the board.
	pinned := p.Board.pair618() && p.valid49(prev)
	if !pinned && !im.idOK() {
		return errors.New("the kept previous kernel is not a whole boot image; not writing it")
	}
	if p.Board.pair618() && !pinned && !p.Board.is618(im) {
		return fmt.Errorf("the kept previous kernel is neither a pinned 4.9 image nor TECHO5's 6.18 kernel for %s; not writing it", p.Board.spec().what)
	}
	return p.writeBoot(prev)
}

// toWrite is what goes into the board's partition for the slot's kernel img (checked by
// checkShipped), given the image there now (parsed, its id right): nil when that is up to date, and
// a few words for the log on what was done to it.
func (b Board) toWrite(cur *image, img []byte) (out []byte, what string, err error) {
	if b.pair618() {
		return nil, "", fmt.Errorf("the 6.18 kernel of %s is not written from the root filesystem", b.spec().what)
	}
	if b == Skylight {
		// Only over TECHO5's own Skylight kernel: anything else there (Android's recovery, the
		// installer image) means the unit is not as an install left it.
		if !skylightBoot(cur) {
			return nil, "", errors.New("the recovery partition does not hold TECHO5's Skylight kernel; not touching it")
		}
		if bytes.Equal(cur.data[:cur.extent], img) {
			return nil, "", nil
		}
		return img, "", nil
	}
	table, err := cur.table()
	if err != nil {
		return nil, "", fmt.Errorf("the boot partition's amp tuning: %w", err)
	}
	if table == nil {
		return nil, "", errors.New("the boot partition's amp tuning slot is empty; run the installer")
	}
	name, known := knownTables[sha(table)]
	if !known {
		return nil, "", fmt.Errorf("the boot partition's amp tuning (%s) is not one the installer knows", sha(table))
	}
	if same, err := cur.withTable(nil); err == nil && bytes.Equal(same, img) {
		return nil, "", nil
	}
	ship, _ := parseImage(img)
	filled, err := ship.withTable(table)
	if err != nil {
		return nil, "", err
	}
	return filled, fmt.Sprintf(" with this unit's amp tuning (%s)", name), nil
}

// BootedSlotFile names the booted root slot (the init writes it), and RevertSlot makes the slot the
// kernel update left behind the active one again: slotctl rollback marks the booted slot bad and names
// the other, good, one active. It is boot-class and runs without withLock: it must not run under
// update.LockStore (it would wait on its own parent). Variables, so a test can use its own.
var (
	BootedSlotFile = "/run/techo5/slot"
	SlotStore      = "/store/slots"
	RevertSlot     = func() error {
		out, err := exec.Command("/usr/local/sbin/slotctl", "rollback").CombinedOutput()
		if err != nil {
			return fmt.Errorf("slotctl rollback: %w: %s", err, strings.TrimSpace(string(out)))
		}
		return nil
	}
)

// revertSlot, after the previous kernel is back: when this kernel came with a slot (Prepare names the
// slot it replaced in prev-slot), that slot goes back too, since the kernel that is back boots no
// other. Only on a board of the 6.18 pair running one of its slots, and only when that is not the slot named.
// It returns the slot and the error when that fails: a failed trial (Boot) reboots anyway, since the
// kernel on trial did not work; a restore by hand (Restore) stops before its reboot, since with the
// same release and build the init would boot the newer slot again with the older kernel image.
func (p Paths) revertSlot() (string, error) {
	b, err := os.ReadFile(p.file("prev-slot"))
	if err != nil || !p.Board.pair618() {
		return "", nil
	}
	prev := strings.TrimSpace(string(b))
	p.removeFile("prev-slot")
	if err := p.revertTo(prev); err != nil {
		Log("slot %s could not be made active with the kernel (%v)", prev, err)
		return prev, err
	}
	return prev, nil
}

// revertToSlotShipping is Restore's way back to the slot when the kernel had settled (Settled drops
// prev-slot): the other slot of the 6.18 pair goes back when it ships exactly the image just put
// back. Both slots can carry the same release and build id (the id leaves out the device trees), so
// the init alone would keep booting the newer slot with the older kernel image.
func (p Paths) revertToSlotShipping() (string, error) {
	if !p.Board.pair618() {
		return "", nil
	}
	cur, _ := os.ReadFile(BootedSlotFile)
	var other string
	switch strings.TrimSpace(string(cur)) {
	case "618":
		other = "618b"
	case "618b":
		other = "618"
	default:
		return "", nil
	}
	want, _ := os.ReadFile(p.file("prev.sha256"))
	got, _ := os.ReadFile(filepath.Join(SlotStore, other, p.Board.slotImage()+".sha256"))
	w, g := strings.Fields(string(want)), strings.Fields(string(got))
	if len(w) == 0 || len(g) == 0 || !isSum(w[0]) || !strings.EqualFold(w[0], g[0]) {
		return "", nil
	}
	if err := p.revertTo(other); err != nil {
		Log("slot %s could not be made active with the kernel (%v)", other, err)
		return other, err
	}
	return other, nil
}

// revertTo makes slot prev the active one again (slotctl rollback), unless the unit is not on the
// 6.18 pair or already runs prev.
func (p Paths) revertTo(prev string) error {
	cur, _ := os.ReadFile(BootedSlotFile)
	if prev == "a" || prev == "b" {
		// The 4.9 pair: a trial begun by RestoreTo618 goes back to the slot it came from. slotctl on 6.18
		// never touches a, b or their active file, and RestoreTo618 left them as they were, so the 4.9
		// init boots that slot again once the 4.9 kernel is back. Checked, not changed: the store is the
		// 4.9 kernel's to write.
		if c := strings.TrimSpace(string(cur)); c != "618" && c != "618b" {
			return nil
		}
		act, err := os.ReadFile(filepath.Join(filepath.Dir(SlotStore), "active"))
		if err == nil && strings.TrimSpace(string(act)) != prev {
			return fmt.Errorf("slot %s is the active 4.9 slot, not %s", strings.TrimSpace(string(act)), prev)
		}
		Log("slot %s is the active 4.9 slot", prev)
		return nil
	}
	if c := strings.TrimSpace(string(cur)); (c != "618" && c != "618b") || c == prev {
		return nil
	}
	if err := RevertSlot(); err != nil {
		return err
	}
	Log("slot %s is the active one again", prev)
	return nil
}

// Prepare, on a Show 5 or an Echo Spot running 6.18, makes the kernel that the slot at slotDir
// carries (the rootfs's usr/share/techo5/kernel/boot-cronos.img, boot-checkers.img or boot-rook.img) the one the next
// boot starts, on trial, with the slot it replaces named in prev-slot so that a failed trial puts back
// both (revertSlot). It is for the update of the 6.18 pair, called after the new slot is installed and active, before the reboot:
// the new slot's modules fit only its own kernel, so the kernel is written with the switch, not after
// the slot has committed. The previous image kept for the way back is the 6.18 image on the
// partition now, at its own length; a pinned 4.9 image there is also kept apart (way-back-4.9.img), as
// that is the unit's way back to 4.9 until 6.18 is released.
//
// written false, with no error: the slot carries no kernel, or the very one on the partition; nothing
// changed and the slot alone is on trial. An error leaves the partition as it was.
func Prepare(p Paths, slotDir, prevSlot string) (written bool, err error) {
	if !p.Board.pair618() {
		return false, errors.New("only the kernel of a Show 5 or an Echo Spot on 6.18 is prepared with its slot")
	}
	if prevSlot != "618" && prevSlot != "618b" {
		return false, fmt.Errorf("the slot to go back to is %q, not 618 or 618b", prevSlot)
	}
	if p.Chose49() {
		Log("4.9 was chosen by the owner (chose-4.9); no 6.18 kernel is written")
		return false, fmt.Errorf("%w; no 6.18 kernel is written until %s", errChose49, p.Board.To618())
	}
	s, err := p.readState()
	if err != nil {
		return false, err
	}
	if s.kind == "trial" || s.kind == "failed" {
		return false, fmt.Errorf("the kernel is %s; nothing is written over it", s.kind)
	}
	q := p
	q.Shipped = filepath.Join(slotDir, p.Board.slotImage())
	q.ShippedSum = q.Shipped + ".sha256"
	img, sum, ok, err := q.shipped()
	if err != nil || !ok {
		return false, err
	}
	if p.bad()[sum] {
		return false, fmt.Errorf("the slot's kernel %s failed its trial before; not written again", sum)
	}
	part, err := p.readBoot()
	if err != nil {
		return false, err
	}
	cur, err := parseImage(part)
	if err != nil {
		return false, fmt.Errorf("the %s partition: %w", p.Board.Partition(), err)
	}
	if bytes.Equal(part[:cur.extent], img) {
		return false, nil
	}
	if err := p.mayOverwrite(part); err != nil {
		return false, fmt.Errorf("the %s partition: %w; not touching it", p.Board.Partition(), err)
	}
	prev := part[:cur.extent]
	if err := p.keep49Before(prev); err != nil {
		return false, err
	}
	if err := writeFile(p.file("prev.img"), prev); err != nil {
		return false, fmt.Errorf("keeping the previous kernel: %w", err)
	}
	if err := writeFile(p.file("prev.sha256"), []byte(sha(prev)+"\n")); err != nil {
		return false, err
	}
	if err := writeFile(p.file("prev-slot"), []byte(prevSlot+"\n")); err != nil {
		return false, err
	}
	if err := p.writeState(state{kind: "trial", tries: Tries, written: sha(img), length: len(img), shipped: sum}); err != nil {
		p.removeFile("prev-slot")
		return false, err
	}
	p.removeFile("noroute")
	p.removeFile("retry")
	syncAll()
	Log("writing the slot's kernel %s into %s, with its slot on trial", sum, p.Board.Partition())
	if err := p.writeBoot(img); err != nil {
		Log("the write failed (%v); putting the previous kernel back", err)
		if rerr := p.restore(); rerr != nil {
			Log("THE PREVIOUS KERNEL COULD NOT BE PUT BACK: %v", rerr)
			return false, errors.Join(fmt.Errorf("writing the kernel: %w", err),
				fmt.Errorf("putting the previous one back: %w", rerr),
				p.writeState(state{kind: "failed", shipped: sum}))
		}
		p.removeFile("prev-slot")
		return false, errors.Join(fmt.Errorf("writing the kernel: %w", err), p.writeState(s))
	}
	return true, nil
}

// errChose49 is what Prepare says while the owner's choice of 4.9 stands, with the board's way to 6.18 after it.
var errChose49 = errors.New("4.9 was chosen by the owner (techo5 tools kernel restore --to-4.9)")

const chose49 = "chose-4.9"

// Chose49 is whether the owner chose 4.9 (RestoreTo49 left its mark): nothing writes a 6.18 kernel then.
func (p Paths) Chose49() bool { return p.exists(chose49) }

// Chose49 says it of the unit's kernel state, for callers outside this package (the update's pre-check).
func Chose49(p Paths) bool { return p.Chose49() }

// readKept reads the kept file name: exists false (and no error) when it is not there; any other
// failure to read it is an error.
func (p Paths) readKept(name string) (b []byte, exists bool, err error) {
	b, err = os.ReadFile(p.file(name))
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, true, fmt.Errorf("reading %s: %w", name, err)
	}
	return b, true, nil
}

// keep49Before makes sure, before Prepare replaces prev.img with the image now in the partition (prev),
// that the unit's 4.9 kernel is not lost with it. A way-back-4.9.img is trusted only when it passes
// RestoreTo49's own check (valid49). When it does not (missing, damaged, unpinned) and a verified 4.9
// image is at hand (the partition's, or the one the install seeded in prev.img), that image is written
// to way-back-4.9.img and read back before anything else changes. With neither, prev.img must hold
// something this code can tell (Paths.knownPrev): anything else may be the unit's own 4.9 image with
// no pin for it (the Spot's is built per unit), its only copy on the unit, and nothing is written.
// A kept file that cannot be read (other than missing) refuses.
func (p Paths) keep49Before(prev []byte) error {
	way, wayThere, err := p.readKept("way-back-4.9.img")
	if err != nil {
		return fmt.Errorf("%w; nothing is written until it can be read", err)
	}
	old, oldThere, err := p.readKept("prev.img")
	if err != nil {
		return fmt.Errorf("%w; nothing is written until it can be read", err)
	}
	if wayThere && p.valid49(way) {
		return nil
	}
	var seed []byte
	switch {
	case p.valid49(prev):
		seed = prev
	case oldThere && p.valid49(old):
		seed = old
	}
	if seed != nil {
		if wayThere {
			Log("way-back-4.9.img is not a pinned 4.9 image; writing the verified 4.9 image over it")
		}
		if err := writeFile(p.file("way-back-4.9.img"), seed); err != nil {
			return fmt.Errorf("keeping the 4.9 kernel: %w", err)
		}
		back, _, err := p.readKept("way-back-4.9.img")
		if err != nil || !bytes.Equal(back, seed) || !p.valid49(back) {
			return fmt.Errorf("keeping the 4.9 kernel: way-back-4.9.img does not read back as written (%v); nothing more is written", err)
		}
		return nil
	}
	if oldThere && !p.knownPrev(old) {
		return fmt.Errorf("prev.img (%s) is neither TECHO5's 6.18 kernel for %s nor a pinned 4.9 boot image, "+
			"and no pinned 4.9 image is kept apart (way-back-4.9.img): it may be this unit's only 4.9 kernel, so nothing is "+
			"written over it until its 4.9 image is pinned", sha(old), p.Board.spec().what)
	}
	if wayThere {
		// A damaged way back with nothing verified to repair it from: a new kernel now would only take the
		// unit further from 4.9 with no way back left to it. Nothing is written until a pinned 4.9 image is
		// in way-back-4.9.img again.
		return fmt.Errorf("way-back-4.9.img (%s) is not a pinned 4.9 boot image for %s, and no pinned 4.9 image is at hand "+
			"to repair it from: nothing is written until the way back to 4.9 is whole again", sha(way), p.Board.spec().what)
	}
	return nil
}

// RestoreTo49 writes the pinned 4.9 boot image back (way-back-4.9.img, or prev.img while that still is
// the 4.9 image) and leaves everything else: slots a and b are not touched, so the 4.9 kernel boots its
// own slot. The image must hash, over its own length, to a pinned one; the usual write guard applies
// (only over a 6.18 image or a pinned 4.9 one). The owner's choice is marked first (chose-4.9: no 6.18
// kernel is written until RestoreTo618, or the host's installer, clears it). A kernel on trial, if any,
// is marked bad and the trial dropped; one that had settled is not marked, as nothing is wrong with it.
// The caller reboots.
func RestoreTo49(p Paths) error {
	if !p.Board.pair618() {
		return errors.New("only a Show 5 or an Echo Spot on 6.18 goes back to 4.9")
	}
	var img []byte
	var why error = errors.New("there is no kept 4.9 image (way-back-4.9.img)")
	for _, n := range []string{"way-back-4.9.img", "prev.img"} {
		b, err := os.ReadFile(p.file(n))
		if err != nil {
			continue
		}
		if !p.valid49(b) {
			if n == "way-back-4.9.img" {
				why = errors.New("way-back-4.9.img is not a pinned 4.9 image; not writing it")
			}
			continue
		}
		img = b
		break
	}
	if img == nil {
		return why
	}
	s, err := p.readState()
	if err != nil {
		return err
	}
	// Order, for a power cut at any point: the choice first (a cut after it leaves the 6.18 kernel
	// running and nothing writing another: run again), then the state (a cut leaves the trial dropped
	// and the 6.18 image still there, never 4.9 on the partition with a "trial" state that would block
	// slot updates there, OnTrial), then the image.
	had := p.Chose49()
	if !had {
		if err := writeFile(p.file(chose49), []byte("the owner chose 4.9\n")); err != nil {
			return fmt.Errorf("marking the choice of 4.9: %w", err)
		}
	}
	if (s.kind == "trial" || s.kind == "failed") && s.shipped != "" {
		if err := p.markBad(s.shipped); err != nil {
			return err
		}
	}
	if err := p.writeState(state{}); err != nil {
		return err
	}
	if err := p.writeBoot(img); err != nil {
		p.writeState(s)
		if !had {
			p.removeFile(chose49)
		}
		return err
	}
	p.removeFile("prev-slot")
	return nil
}
