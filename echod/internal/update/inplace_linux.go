//go:build linux

package update

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

// A unit whose store holds one root filesystem slot only (the Echo Dot 4th and 5th gen installed the
// default way: Fire OS stays in slot A and TECHO5's store shares userdata with it) has no other
// slot to unpack a new rootfs into. There the update is done in place, and the running slot is not
// touched while it runs: slotctl inplace hands the verified tarball to the store with a marker, and
// the ramdisk, at the next boot, with no slot mounted, marks the slot "installing", unpacks the
// tarball over it and puts it on trial (slotctl inplace-apply). The reboot is what switches. A cut
// in the power leaves the marker, the tarball and a slot whose state is "installing", which no boot
// path takes: the ramdisk applies the tarball again, or at worst stays in its rescue environment.

var (
	// inPlaceBoard is true on the boards whose store may hold one slot only. Every other board
	// keeps the A/B install.
	inPlaceBoard = archSuffix == "-cannoli" || archSuffix == "-brownie"

	// inPlaceSuffix names which in-place board this binary was built for, as a variable so a test
	// can exercise each board's guide text without rebuilding.
	inPlaceSuffix = archSuffix

	// inPlaceFlag is written by a ramdisk that applies a pending in-place install at boot. A unit
	// whose boot_b is older than that has no way to finish one, and is told to update it instead.
	inPlaceFlag = "/run/techo5/inplace"

	// slotMargin is what stays free on the partition after an install: the logs, the state and
	// UBIFS's own bookkeeping.
	slotMargin int64 = 8 << 20
)

type slotPlan int

const (
	planOtherSlot slotPlan = iota // slotctl install into the other slot, as ever
	planInPlace                   // replace the running slot at the next boot
)

// need is what an unpacked tree of the given size takes on the volume: the bytes plus UBIFS's
// overhead (about a tenth) plus the margin.
func need(unpacked int64) int64 { return unpacked + unpacked/10 + slotMargin }

// chooseSlotPlan picks the install. otherAvail is what the other slot's directory or volume could
// take once emptied (its free space plus what it holds now); unpacked is the new tree's size.
// Boards that may not install in place always get the A/B path, whatever the room, so that an
// ENOSPC there is still reported as before.
func chooseSlotPlan(inPlace bool, otherAvail, unpacked int64) slotPlan {
	if !inPlace || unpacked <= 0 || otherAvail >= need(unpacked) {
		return planOtherSlot
	}
	return planInPlace
}

// inPlaceRoom checks the in-place install fits. free is the store partition's free space before the
// download, running the bytes the running slot holds (freed when the ramdisk empties it), tarball the
// file that stays on the partition until the unpack is over. The tarball is downloaded into the store
// (tarballDir) and staged by a rename, so it is the only copy: nothing else needs room.
func inPlaceRoom(free, running, tarball, unpacked int64) error {
	if free < tarball+slotMargin {
		return fmt.Errorf("update: %d bytes free for the download of %d bytes (and %d to spare)", free, tarball, slotMargin)
	}
	if left := free + running - tarball; left < need(unpacked) {
		return fmt.Errorf("update: the new root filesystem needs %d bytes once unpacked and the store has %d "+
			"for it with the running slot emptied (%s)", need(unpacked), left, inPlaceGuide().volumes())
	}
	return nil
}

// boardGuide points at a one-slot board's own guide and sections in techo5-dot, in the error text
// Home Assistant's update card shows.
type boardGuide struct {
	doc        string
	inPlace    string
	techo5Only string
}

func (g boardGuide) volumes() string {
	return fmt.Sprintf("%s in techo5-dot, %q", g.doc, g.techo5Only)
}

var (
	cannoliGuide = boardGuide{
		doc:        "docs/install-cannoli.md",
		inPlace:    "Updates with Fire OS kept",
		techo5Only: "TECHO5 only: no Fire OS, and the slots on its volumes",
	}
	brownieGuide = boardGuide{
		doc:        "docs/install-brownie.md",
		inPlace:    "Updates with Fire OS kept (in place)",
		techo5Only: "TECHO5 only",
	}
)

// inPlaceGuide returns the guide for the in-place board this binary was built for.
func inPlaceGuide() boardGuide {
	if inPlaceSuffix == "-brownie" {
		return brownieGuide
	}
	return cannoliGuide
}

// storeRoot is the directory with the store's slots: /store/techo5 where the ramdisk binds the
// store, else storeDir itself.
func storeRoot() string {
	if _, err := os.Stat(filepath.Join(storeDir, "techo5", ".techo5-store")); err == nil {
		return filepath.Join(storeDir, "techo5")
	}
	return storeDir
}

// gzipUnpackedSize is the size a gzip file says it unpacks to (its last four bytes, modulo 4 GiB,
// plenty for a rootfs), or 0 when it cannot say.
func gzipUnpackedSize(path string) int64 {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()
	var magic [2]byte
	if _, err := io.ReadFull(f, magic[:]); err != nil || magic != [2]byte{0x1f, 0x8b} {
		return 0
	}
	st, err := f.Stat()
	if err != nil || st.Size() < 18 {
		return 0
	}
	var tail [4]byte
	if _, err := f.ReadAt(tail[:], st.Size()-4); err != nil {
		return 0
	}
	return int64(binary.LittleEndian.Uint32(tail[:]))
}

// dirSize is the apparent size of the regular files under dir. It is not the space that emptying a slot
// frees: no per-file on-flash size can be read (UBIFS reports st_blocks as the size rounded up to 4 KiB,
// uncompressed, which would credit more than the apparent size), so the apparent size is what there is
// and the 10% and the margin in need() cover the rest.
func dirSize(dir string) int64 {
	var n int64
	filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if fi, e := d.Info(); e == nil {
				n += fi.Size()
			}
		}
		return nil
	})
	return n
}

// mountedAt reports whether dir is a mount point, from the mount table. A hook for tests.
var mountedAt = func(dir string) bool {
	b, err := os.ReadFile("/proc/mounts")
	if err != nil {
		return false
	}
	return bytes.Contains(b, []byte(" "+dir+" "))
}

// deviceOf is the device number of the filesystem holding path, or of its nearest existing parent.
// A hook, as freeAt is not, so a test can put the slots on different filesystems.
var deviceOf = func(path string) (uint64, bool) {
	for p := path; ; p = filepath.Dir(p) {
		var s syscall.Stat_t
		if err := syscall.Stat(p, &s); err == nil {
			return uint64(s.Dev), true
		}
		if p == "/" || p == "." {
			return 0, false
		}
	}
}

// oneVolume reports whether every path is on one filesystem. A slot on a volume of its own (system_a,
// system_b, mounted over slots/<x>) has another device number than the store: replacing it in place
// would empty a volume that the new tree may not fit, with the store's room no help.
func oneVolume(paths ...string) bool {
	var first uint64
	for i, p := range paths {
		if mountedAt(p) && i > 0 {
			return false
		}
		d, ok := deviceOf(p)
		if !ok || (i > 0 && d != first) {
			return false
		}
		first = d
	}
	return true
}

// freeAt is the bytes a user may still write on the filesystem holding path, or -1 when unknown.
var freeAt = func(path string) int64 {
	var s syscall.Statfs_t
	for p := path; ; p = filepath.Dir(p) {
		if err := syscall.Statfs(p, &s); err == nil {
			return int64(s.Bavail) * int64(s.Bsize)
		}
		if p == "/" || p == "." {
			return -1
		}
	}
}

// installPlan measures what is there and chooses. The tarball at tar has been downloaded and
// verified already.
func installPlan(tar string) (slotPlan, int64, error) {
	unpacked := gzipUnpackedSize(tar)
	if !inPlaceBoard || unpacked == 0 {
		return planOtherSlot, 0, nil
	}
	root := storeRoot()
	other := otherSlotIn(root, bootedSlot()).Name
	if other == "" {
		return planOtherSlot, unpacked, nil
	}
	dir := filepath.Join(root, "slots", other)
	free := freeAt(dir)
	if free < 0 {
		return planOtherSlot, unpacked, nil
	}
	plan := chooseSlotPlan(true, free+dirSize(dir), unpacked)
	if plan == planInPlace && !oneVolume(root, filepath.Join(root, "slots", bootedSlot()), dir) {
		// The slots have volumes of their own: no in-place update (it could empty the only slot for a
		// tree that does not fit); the A/B install reports its own ENOSPC cleanly.
		return planOtherSlot, unpacked, nil
	}
	return plan, unpacked, nil
}

// installInPlace hands the verified tarball to slotctl inplace, which stores it with the marker.
// Nothing of the running slot is touched; the reboot is what replaces it.
func installInPlace(ctx context.Context, tar string, unpacked int64, phase func(string)) error {
	if _, err := os.Stat(inPlaceFlag); err != nil {
		g := inPlaceGuide()
		return fmt.Errorf("update: this device's boot_b ramdisk cannot finish an in-place update yet; "+
			"update it first (python3 tools/update-boot.py --serial <serial> --address <address> in techo5-dot; "+
			"%s, %q), or give the slots volumes of their own (%s)", g.doc, g.inPlace, g.volumes())
	}
	root := storeRoot()
	st, err := os.Stat(tar)
	if err != nil {
		return err
	}
	if err := inPlaceRoom(freeAt(root)+st.Size(), dirSize(filepath.Join(root, "slots", bootedSlot())), st.Size(), unpacked); err != nil {
		return roomHint(err)
	}
	slog.Warn("update: no room for a second slot; the running slot is replaced at the next boot",
		"file", tar, "unpacked", unpacked)
	report(phase, installStep)
	out, err := exec.CommandContext(ctx, slotctl, "-s", root, "inplace", tar).CombinedOutput()
	if err != nil {
		return fmt.Errorf("update: slotctl inplace: %w: %s", err, bytes.TrimSpace(out))
	}
	slog.Warn("update: in-place install staged, ready to reboot", "slotctl", string(bytes.TrimSpace(out)))
	return nil
}

// sweepStaleInPlace removes a staged tarball no marker asks for (the power went between slotctl's
// two writes): it only takes up the room the next download needs.
func sweepStaleInPlace() {
	root := storeRoot()
	if _, err := os.Stat(filepath.Join(root, "inplace.pending")); err == nil {
		return
	}
	os.Remove(filepath.Join(root, "inplace.tar.gz"))
}
