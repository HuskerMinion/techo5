//go:build linux

package update

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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
	// keeps the A/B install. The Echo Dot 3rd gen's build finds out as it starts: its 2019 refresh is one
	// (inplace_donut_linux.go).
	inPlaceBoard = archSuffix == "-cannoli" || archSuffix == "-brownie" || archSuffix == "-laser" ||
		archSuffix == "-churro"

	// inPlaceSuffix names which in-place board this binary was built for, as a variable so a test
	// can exercise each board's guide text without rebuilding.
	inPlaceSuffix = archSuffix

	// inPlaceFlag is written by a ramdisk that applies a pending in-place install at boot. A unit
	// whose boot_b is older than that has no way to finish one, and is told to update it instead.
	inPlaceFlag = "/run/techo5/inplace"

	// procMounts is the mount table checked before emptying a spare slot (a stand-in in tests).
	procMounts = "/proc/mounts"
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

	// newBootB is how this board gets a newer boot_b where tools/update-boot.py does not make one: it
	// takes only some of the boards. Empty where it does.
	newBootB string

	// oneCopy is set on a board with no TECHO5-only layout to offer: slots on volumes of their own.
	oneCopy bool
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
	// ganacheGuide: the Echo Dot 4th gen with clock runs the build and root filesystem of the one without,
	// but its boot_b comes from an installer of its own.
	ganacheGuide = boardGuide{
		doc:        "docs/install-ganache.md",
		inPlace:    "Updates",
		techo5Only: "TECHO5 only",
		newBootB: "run tools/install-ganache.py in techo5-dot again, with the USB wires connected " +
			"(docs/dot4-details.md, \"Update a Dot installed before in-place updates\")",
	}
	// laserGuide: the Echo 4th gen installs as the Echo Dot 4th gen does, Fire OS kept in slot A and the
	// store on userdata, under a guide of its own in techo5-dot.
	laserGuide = boardGuide{
		doc:        "docs/install-laser.md",
		inPlace:    "Updates with Fire OS kept (in place)",
		techo5Only: "TECHO5 only",
		newBootB: "run tools/install-laser.py in techo5-dot again, with the USB wires connected " +
			"(docs/install-laser.md, \"Updates with Fire OS kept (in place)\")",
		oneCopy: true,
	}
	// crumpetGuide: the Echo Dot 3rd gen's 2019 refresh keeps Fire OS in slot A and has its store on the
	// volume of Fire OS's other system slot, which holds one of ours whole.
	crumpetGuide = boardGuide{
		doc:        "docs/install-crumpet.md",
		inPlace:    "Updates",
		techo5Only: "Room for updates",
		newBootB: "run tools/install-crumpet.py in techo5-dot again, with the USB wires connected " +
			"(docs/install-crumpet.md). It installs the Dot afresh, so its settings and Wi-Fi are erased",
		oneCopy: true,
	}
	// doebriteGuide: the Echo Dot 3rd gen with clock is laid out as the 2019 refresh without one is.
	doebriteGuide = boardGuide{
		doc:        "docs/install-doebrite.md",
		inPlace:    "Updates",
		techo5Only: "Room for updates",
		newBootB: "run tools/install-doebrite.py in techo5-dot again, with the USB wires connected " +
			"(docs/install-doebrite.md). It installs the Dot afresh, so its settings and Wi-Fi are erased",
		oneCopy: true,
	}
	// churroGuide: the Echo Pop installs with its slots on volumes of their own (userdata and system_b),
	// so its updates go to the other slot. No ramdisk of its own finishes an in-place install yet
	// (slotctl inplace-apply on boot_b, /run/techo5/inplace), so one stops at the check for it, and there
	// is no newer boot_b to send anybody to (needsNewBootB).
	churroGuide = boardGuide{
		doc:        "docs/install-churro.md",
		inPlace:    "in place",
		techo5Only: "How the two boot slots are laid out",
	}
)

// inPlaceGuide returns the guide for the in-place board this binary was built for.
func inPlaceGuide() boardGuide {
	switch inPlaceSuffix {
	case "-brownie":
		if withClock {
			return ganacheGuide
		}
		return brownieGuide
	case "-churro":
		return churroGuide
	case "-crumpet":
		return crumpetGuide
	case "-doebrite":
		return doebriteGuide
	case "-laser":
		return laserGuide
	}
	return cannoliGuide
}

// withClock is whether an Echo Dot 4th gen's build runs on the one with a clock (inplace_brownie_linux.go).
var withClock bool

// bootBRefusal marks needsNewBootB's refusal where one for room can come from the same place: its owner
// needs a newer boot_b, and what the prompts take would not make room for two slots (promptsHint).
type bootBRefusal struct{ error }

func (e bootBRefusal) Unwrap() error { return e.error }

// needsNewBootB is the refusal of an in-place update on a device whose boot_b cannot finish one. It names
// what this board's owner can do about it.
func needsNewBootB() error {
	g := inPlaceGuide()
	if inPlaceSuffix == "-churro" {
		return errors.New("update: there is no room for this update beside the running TECHO5, and an Echo Pop " +
			"cannot replace the running one yet. Please open an issue in techo5-dot with this message")
	}
	how := g.newBootB
	if how == "" {
		how = fmt.Sprintf("run python3 tools/update-boot.py --serial <serial> --address <address> in techo5-dot "+
			"(%s, %q)", g.doc, g.inPlace)
	}
	if !g.oneCopy {
		how += fmt.Sprintf(". Or give the slots volumes of their own (%s)", g.volumes())
	}
	return fmt.Errorf("update: the rescue system in this device's boot_b is too old to finish this update. "+
		"To update it, %s", how)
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
//
// A file with several names counts once: the Echo Dots' root filesystems carry btbridge and ubiblock as
// hard links to echod (TECHO5's cmd/internal/multicall), and counting each name would credit an emptied
// slot with echod's size three times over, room that is not there. And a file counts only when every one
// of its names is inside dir: a slot built by a delta update (delta.go) shares the inodes of its files
// under /usr, /lib, /bin and /sbin with the slot it was built beside, and emptying one of the two frees
// none of them.
func dirSize(dir string) int64 { return dirSizeWithout(dir, "") }

// dirSizeWithout is dirSize(dir) as it would be with gone emptied first: a file whose other names are all
// in gone is dir's alone then. gone "" is dir as it is.
func dirSizeWithout(dir, gone string) int64 {
	var n int64
	type inode struct{ dev, ino uint64 }
	type names struct {
		size        int64
		nlink, seen uint64
	}
	shared := map[inode]*names{}
	filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if fi, e := d.Info(); e == nil {
				if st, ok := fi.Sys().(*syscall.Stat_t); ok && st.Nlink > 1 {
					id := inode{uint64(st.Dev), uint64(st.Ino)}
					if shared[id] == nil {
						shared[id] = &names{size: fi.Size(), nlink: uint64(st.Nlink)}
					}
					shared[id].seen++
					return nil
				}
				n += fi.Size()
			}
		}
		return nil
	})
	if gone != "" && len(shared) > 0 {
		filepath.WalkDir(gone, func(_ string, d fs.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() {
				if fi, e := d.Info(); e == nil {
					if st, ok := fi.Sys().(*syscall.Stat_t); ok {
						if f := shared[inode{uint64(st.Dev), uint64(st.Ino)}]; f != nil {
							f.seen++
						}
					}
				}
			}
			return nil
		})
	}
	for _, f := range shared {
		if f.seen >= f.nlink {
			n += f.size
		}
	}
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
	// What emptying the other slot gives back: its bytes, or for a slot a delta update built, the
	// conservative bound of what its tree took (spareFreed).
	// Only asked for when the free space alone does not take the tree (it can take a while).
	var credit int64
	if free < need(unpacked) {
		credit = dirSize(dir)
		if sp, ok := findSpare(context.Background(), root); ok && sp.name == other {
			credit = spareFreed(sp)
		}
	}
	plan := chooseSlotPlan(true, free+credit, unpacked)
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
		return needsNewBootB()
	}
	root := storeRoot()
	// The ramdisk measures what emptying the running slot frees by its names (slotctl slot_bytes), which
	// over-credits files the running slot shares with the other one (a slot built by a delta update). So
	// the other slot is emptied first: with it empty, nothing is shared.
	if !otherSlotEmpty(root) {
		if _, ok := emptySpareSlot(ctx, root, func(int64, func() int64) bool { return true }, "before an in-place update"); !ok || !otherSlotEmpty(root) {
			return fmt.Errorf("update: an in-place update needs the other slot empty, and slot %s could not be emptied; "+
				"nothing was changed", otherSlotIn(root, bootedSlot()).Name)
		}
	}
	st, err := os.Stat(tar)
	if err != nil {
		return err
	}
	free := freeAt(root)
	if free < 0 {
		return errSpaceUnread
	}
	if err := inPlaceRoom(free+st.Size(), dirSize(filepath.Join(root, "slots", bootedSlot())), st.Size(), unpacked); err != nil {
		return roomHint(err)
	}
	// The running slot is replaced at the next boot: a record of what its tree took no longer applies.
	os.Remove(filepath.Join(root, "slots", bootedSlot()+flashSuffix))
	slog.Warn("update: no room for a second slot; the running slot is replaced at the next boot",
		"file", tar, "unpacked", unpacked)
	report(phase, installStep)
	out, err := withLock(exec.CommandContext(ctx, slotctl, "-s", root, "inplace", tar)).CombinedOutput()
	if err != nil {
		return fmt.Errorf("update: slotctl inplace: %w: %s", err, bytes.TrimSpace(out))
	}
	slog.Warn("update: in-place install staged, ready to reboot", "slotctl", string(bytes.TrimSpace(out)))
	return nil
}

// otherSlotEmpty is whether the slot that is not booted has no directory or an empty one.
func otherSlotEmpty(root string) bool {
	other := otherSlotIn(root, bootedSlot()).Name
	if other == "" {
		return true
	}
	names, err := os.ReadDir(filepath.Join(root, "slots", other))
	return errors.Is(err, fs.ErrNotExist) || (err == nil && len(names) == 0)
}

// sweepStaleInPlace removes a staged tarball no marker asks for (the power went between slotctl's
// two writes): it only takes up the room the next download needs.
func sweepStaleInPlace() {
	root := storeRoot()
	if !absent(filepath.Join(root, "inplace.pending")) {
		return
	}
	os.Remove(filepath.Join(root, "inplace.tar.gz"))
}

// absent reports whether nothing at all is at path: only a "no such file" answer counts. Any other
// error (a loop of links, an I/O error) is a marker that may be there, so what it guards stays.
func absent(path string) bool {
	_, err := os.Lstat(path)
	return errors.Is(err, fs.ErrNotExist)
}

// slotState reads slots/<name>.state in store root. A missing or empty file means "none"
// (never installed); any other read error fails closed.
func slotState(root, name string) (string, error) {
	b, err := os.ReadFile(filepath.Join(root, "slots", name+".state"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "none", nil
		}
		return "", err
	}
	st := strings.TrimSpace(string(b))
	if st == "" {
		return "none", nil
	}
	return st, nil
}

// unescapeMountPath decodes /proc/mounts octal escapes (\040, \011, \012, \134, ...) in one
// left-to-right pass, mirroring techo5-dot's update_boot_ubi.py mount-table guard. A NUL escape
// (\000) is rejected.
func unescapeMountPath(raw string) (string, bool) {
	var b strings.Builder
	b.Grow(len(raw))
	for i := 0; i < len(raw); {
		if raw[i] == '\\' && i+3 < len(raw) &&
			raw[i+1] >= '0' && raw[i+1] <= '3' &&
			raw[i+2] >= '0' && raw[i+2] <= '7' &&
			raw[i+3] >= '0' && raw[i+3] <= '7' {
			v := (raw[i+1]-'0')*64 + (raw[i+2]-'0')*8 + (raw[i+3] - '0')
			if v == 0 {
				return "", false
			}
			b.WriteByte(v)
			i += 4
			continue
		}
		b.WriteByte(raw[i])
		i++
	}
	return b.String(), true
}

// checkNoMountUnder fails closed unless procMounts can be read and parsed cleanly and has no mount
// at or under dir (or its symlink-resolved path). Mirrors techo5-dot's update_boot_ubi.py
// --drop-spare-slot guard.
func checkNoMountUnder(dir string) error {
	clean := filepath.Clean(dir)
	if !filepath.IsAbs(clean) || clean == "/" {
		return fmt.Errorf("update: refusing mount check on %q", dir)
	}
	targets := []string{clean}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return fmt.Errorf("update: resolving %s: %w", dir, err)
	}
	real = filepath.Clean(real)
	if !filepath.IsAbs(real) || real == "/" {
		return fmt.Errorf("update: refusing mount check on resolved %q", real)
	}
	if real != clean {
		targets = append(targets, real)
	}

	data, err := os.ReadFile(procMounts)
	if err != nil {
		return fmt.Errorf("update: reading %s: %w", procMounts, err)
	}
	if len(data) == 0 {
		return fmt.Errorf("update: %s is empty", procMounts)
	}
	lines := bytes.Split(bytes.TrimSuffix(data, []byte("\n")), []byte("\n"))
	for _, line := range lines {
		fields := strings.Split(string(line), " ")
		if len(fields) < 2 || fields[0] == "" || fields[1] == "" {
			return fmt.Errorf("update: malformed line in %s", procMounts)
		}
		mp, ok := unescapeMountPath(fields[1])
		if !ok {
			return fmt.Errorf("update: invalid mount path in %s", procMounts)
		}
		mp = filepath.Clean(mp)
		for _, target := range targets {
			if mp == target || strings.HasPrefix(mp, target+"/") {
				return fmt.Errorf("update: %s is mounted at or under %s", mp, target)
			}
		}
	}
	return nil
}

// removeOneFS removes the directory tree rooted at root without crossing onto another filesystem or
// following symlinks.
func removeOneFS(root string) error {
	fi, err := os.Lstat(root)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("update: %s is not a directory", root)
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("update: cannot read device for %s", root)
	}
	return removeOneFSRec(root, uint64(st.Dev))
}

func removeOneFSRec(path string, wantDev uint64) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("update: cannot read device for %s", path)
	}
	if uint64(st.Dev) != wantDev {
		return fmt.Errorf("update: %s is on another filesystem", path)
	}
	if !fi.IsDir() {
		return os.Remove(path)
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	ffi, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	fst, ok := ffi.Sys().(*syscall.Stat_t)
	if !ok || uint64(fst.Dev) != wantDev {
		f.Close()
		return fmt.Errorf("update: %s is on another filesystem", path)
	}
	names, err := f.Readdirnames(-1)
	f.Close()
	if err != nil {
		return err
	}
	for _, name := range names {
		if err := removeOneFSRec(filepath.Join(path, name), wantDev); err != nil {
			return err
		}
	}
	return os.Remove(path)
}

// syncDir flushes directory metadata (such as unlinks) to flash.
func syncDir(dir string) {
	if f, err := os.Open(dir); err == nil {
		_ = f.Sync()
		_ = f.Close()
	}
}

// makeRoomFromOtherSlot empties the non-active, non-booted, non-trial other slot on a one-store
// board (cannoli, brownie) when doing so makes enough room for a rootfs download of needBytes
// (plus slotMargin) that did not otherwise fit. It returns true only when the other slot was
// emptied; on any refusal or error it returns false so the caller reports the original room error.
func makeRoomFromOtherSlot(ctx context.Context, dir string, needBytes int64) bool {
	if needBytes <= 0 {
		return false
	}
	_, ok := emptySpareSlot(ctx, dir, func(free int64, credit func() int64) bool {
		c := credit()
		return c > 0 && free+c >= needBytes+slotMargin
	}, "to make room for the download")
	return ok
}

// spareSlot is the other slot of a one-store board as findSpare found it: one that may be emptied.
type spareSlot struct {
	root, name, dir string
	missing         bool  // no directory at all: empty already
	size            int64 // what emptying it frees (dirSize)
	state, version  string
}

// findSpare checks, without changing anything, that the other slot of a one-store board may be emptied:
// a store with no in-place install staged and no slot volumes; a good booted slot that is also the active
// one (no switch pending); the other slot good, bad or never installed, a directory or nothing, on the
// store's filesystem (and dir's), with nothing mounted in it.
func findSpare(ctx context.Context, dir string) (spareSlot, bool) {
	var no spareSlot
	if !inPlaceBoard || ctx.Err() != nil {
		return no, false
	}
	root := storeRoot()
	if _, err := os.Stat(filepath.Join(root, ".techo5-store")); err != nil {
		return no, false
	}
	if !absent(filepath.Join(root, "inplace.pending")) || !absent(filepath.Join(root, "slot-volumes")) {
		return no, false
	}

	booted := bootedSlot()
	if booted != "a" && booted != "b" {
		return no, false
	}
	activeBytes, err := os.ReadFile(filepath.Join(root, "active"))
	if err != nil {
		return no, false
	}
	active := strings.TrimSpace(string(activeBytes))
	if active != "a" && active != "b" {
		return no, false
	}
	// Never touch a slot when a switch is pending (active != booted): the other slot is active,
	// and the inactive slot is the running root.
	if active != booted {
		return no, false
	}
	bootedState, err := slotState(root, booted)
	if err != nil || bootedState != "good" {
		return no, false
	}

	other := otherSlotIn(root, booted)
	if (other.Name != "a" && other.Name != "b") || other.Name == booted || other.Name == active {
		return no, false
	}
	otherState, err := slotState(root, other.Name)
	if err != nil {
		return no, false
	}
	// Refuse if the other slot is on trial or in any unexpected state.
	if otherState != "good" && otherState != "bad" && otherState != "none" {
		return no, false
	}

	bootedDir := filepath.Join(root, "slots", booted)
	otherDir := filepath.Join(root, "slots", other.Name)
	fi, err := os.Lstat(otherDir)
	missing := errors.Is(err, fs.ErrNotExist)
	if !missing && (err != nil || !fi.IsDir()) {
		return no, false
	}
	// Emptying the other slot only frees room for dir when root, dir, and both slots share one
	// filesystem (not separate slot volumes).
	if !oneVolume(root, dir, bootedDir, otherDir) {
		return no, false
	}
	if !missing {
		if err := checkNoMountUnder(otherDir); err != nil {
			return no, false
		}
	}
	sp := spareSlot{root: root, name: other.Name, dir: otherDir, missing: missing, state: otherState, version: other.Version}
	if !missing {
		sp.size = dirSize(otherDir)
	}
	return sp, true
}

// empty empties the spare slot: its state file goes first, synced, so nothing ever boots it half
// emptied, then its tree. why is said in the log.
func (sp spareSlot) empty(ctx context.Context, why string) bool {
	// An update canceled while the slot was being sized leaves it where it is.
	if ctx.Err() != nil {
		return false
	}
	slotsDir := filepath.Join(sp.root, "slots")
	statePath := filepath.Join(slotsDir, sp.name+".state")
	if err := os.Remove(statePath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return false
	}
	os.Remove(filepath.Join(slotsDir, sp.name+flashSuffix)) // what its tree took no longer applies
	syncDir(slotsDir)
	if sp.missing {
		return true
	}
	if err := removeOneFS(sp.dir); err != nil {
		syncDir(slotsDir)
		slog.Warn("update: could not finish emptying the other slot", "slot", sp.name, "err", err)
		return false
	}
	syncDir(slotsDir)
	rel := sp.version
	if rel == "" {
		rel = "unknown"
	}
	slog.Info("update: emptied the other slot "+why, "slot", sp.name, "release", rel, "freed", sp.size)
	return true
}

// emptySpareSlot empties the other slot of a one-store board when findSpare allows it and enough
// (given the free bytes at dir and what the other slot holds) says to. It returns the slot's name and
// true once it is empty; a slot with no directory is empty already. why is said in the log.
func emptySpareSlot(ctx context.Context, dir string, enough func(free int64, credit func() int64) bool, why string) (string, bool) {
	sp, ok := findSpare(ctx, dir)
	if !ok {
		return "", false
	}
	free := freeAt(dir)
	// What emptying it gives back is worked out only if enough asks (it can take a while).
	if free < 0 || !enough(free, func() int64 { return spareFreed(sp) }) {
		return "", false
	}
	if !sp.empty(ctx, why) {
		return "", false
	}
	return sp.name, true
}
