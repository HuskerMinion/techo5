//go:build linux

package update

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/bootreason"
	"github.com/HuskerMinion/techo5/echod/internal/update/kernel"
)

// On the Linux image the daemon is not a file to swap but part of a root filesystem in one of
// two slots. An update there is a rootfs tarball handed to slotctl, which unpacks it into the
// other slot and marks it "trial"; the boot scripts commit it once the daemon has been up for a
// while, or fall back after three failed boots. So the daemon's own trial machinery is not
// involved: install, reboot, and the slots take it from there.

// The slot paths are variables so a test can point them at a store of its own and a stand-in slotctl.
var (
	// slotFile is left by the initramfs and names the booted slot; its presence is what makes this a
	// slot system.
	slotFile = "/run/techo5/slot"

	// slotctl is the slot tool on the rootfs.
	slotctl = "/usr/local/sbin/slotctl"

	// storeDir is the slot store, mounted read-only under a running slot.
	storeDir = "/store"

	// rollbackReboot restarts the device after a rollback (a stand-in in tests).
	rollbackReboot = rebootIntoSlot

	// fireOSDownloads is where Fire OS keeps an update it has downloaded and not installed. On the 2nd
	// gen Show 8 its userdata is TECHO5's /data too, so what is there is room a rootfs download lacks.
	fireOSDownloads = "/store/userdata/ota_package"

	// prevBootImage is the boot image update-boot.py (techo5-dot) keeps in the store of an Echo Dot 4th
	// or 5th gen before it writes boot_b, named from the store root. It stays until --forget-previous
	// removes it, and takes about 12 MB of a store that has room for one root filesystem only.
	prevBootImage = "boot_b-prev.img"
)

// roomHint adds to a refusal for room on /data what can be removed there to make it: the copy of the
// previous boot image update-boot.py left in the store, what Fire OS has left there to download, and Fire
// OS's voice prompts (fireosprompts_linux.go).
// The update card is where the owner reads why, and "bytes free" alone does not say what to remove.
//
// Nothing is named when the free space could not be read: nobody then knows that room is what is missing.
func roomHint(err error) error {
	if errors.Is(err, errSpaceUnread) {
		return err
	}
	if fi, ferr := os.Lstat(filepath.Join(storeRoot(), prevBootImage)); ferr == nil && fi.Mode().IsRegular() && fi.Size() >= 1<<20 {
		err = fmt.Errorf("%w. The store still holds %s (%d MB), the boot image update-boot.py kept before it "+
			"wrote boot_b: once the new boot_b has started TECHO5, python3 tools/update-boot.py --serial <serial> "+
			"--address <address> --forget-previous in techo5-dot removes it (the copy on the computer stays)",
			err, prevBootImage, (fi.Size()+1<<19)>>20)
	}
	var size int64
	filepath.WalkDir(fireOSDownloads, func(_ string, d os.DirEntry, werr error) error {
		if werr == nil && d.Type().IsRegular() {
			if fi, ierr := d.Info(); ierr == nil {
				size += fi.Size()
			}
		}
		return nil
	})
	if mb := size >> 20; mb >= 10 {
		err = fmt.Errorf("%w. Fire OS left a downloaded update of %d MB in %s, which can be deleted "+
			"(rm -rf %s/*); Fire OS downloads it again if it is ever needed", err, mb, fireOSDownloads, fireOSDownloads)
	}
	return promptsHint(err)
}

// rootfsDir is where tarballs land: the data partition survives slot changes.
var rootfsDir = "/data/techo5-linux"

// tarballDir is where the rootfs tarball is downloaded. On the Echo Dot 4th and 5th gen it is a folder
// inside the store itself, never rootfsDir: the store is a separate (bind) mount of the same userdata, a
// rename between the two mounts fails with EXDEV, and slotctl inplace would have to copy the whole
// tarball a second time, which the room check never counts. Inside the store, staging is a rename.
func tarballDir() string {
	if inPlaceBoard {
		if root := storeRoot(); root != storeDir {
			return filepath.Join(root, "incoming")
		}
	}
	return rootfsDir
}

// slotSystem reports whether this daemon runs from a rootfs slot.
func slotSystem() bool {
	_, err := os.Stat(slotFile)
	return err == nil
}

// installRootfs fetches the rootfs the manifest offers for this device (rootfsArch) and hands it to
// slotctl, which unpacks it into the other slot and marks it "trial". It does not reboot: the caller
// runs the countdown and then asks for the reboot (rebootIntoSlot), so the countdown is actually
// seen. The install lock stays held across both, since they are one install. On the 2nd gen Show 8
// slotctl checks the rootfs is athena's too (T5_BOARD in its device.conf against the store's board)
// before it empties the other slot.
func installRootfs(ctx context.Context, m Manifest, progress func(float32), phase func(string)) error {
	defer beginEstimates()()
	// Wake files an earlier try could not put back: nothing that ends in a reboot begins before they are.
	if w := TheWakeFiles; wakeAsideBoard && w != nil && !w.home() {
		return errWakeAside
	}
	// The 2nd gen Show 5 and the Echo Spot on their 6.18 kernel run from the pair 618/618b, which only
	// their own init boots (slotctl works on that pair when it is the booted root; slots a and b are the
	// 4.9 kernel's way back and are never touched). Any other root outside a and b is nobody's: nothing
	// is fetched or written.
	if imageMode() {
		return errors.New("update: this unit keeps its system as SquashFS images; a root filesystem tree is never installed over it")
	}
	booted := bootedSlot()
	pair := pairSlot(booted)
	if booted != "" && booted != "a" && booted != "b" && !pair {
		return fmt.Errorf("update: this system runs from slot %s, not a or b; %s is not installed over another kernel's slots", booted, m.Version)
	}
	key := rootfsArch()
	if pair {
		if err := pairInstallOK(booted, key); err != nil {
			return err
		}
	}
	b, ok := m.Rootfs[key]
	if !ok {
		return fmt.Errorf("update: %s carries no rootfs for %s; this device updates by slot", m.Version, key)
	}
	if err := b.valid(m.Version, key); err != nil {
		return err
	}
	// A kernel on trial (athena, update/kernel) has its tries to use first: a new slot on trial with it
	// would share its boots, and a bad kernel would take the slot down with it.
	if !pair && movedByInstaller(layout.Board) && kernel.OnTrial(kernel.Default) {
		// A Spot, a 1st gen Show 5 or a 1st gen Show 8 on 4.9 has a kernel trial only from the 6.18 installer, cut off after it seeded one. The trial
		// never settles here, and the 2nd gen Show 5's restore --to-6.18 below is no command of theirs.
		return fmt.Errorf("update: a move to 6.18 was begun and not finished; run the Linux 6.18 installer from a computer with --abort to stay on 4.9, and then once more without it if you want 6.18; %s waits until then", m.Version)
	}
	if kernel.BackTo618Unfinished(kernel.Default) {
		// On 6.18 this is the trial 'restore --to-6.18' started, running as it should: both commands below refuse
		// there, and the update only has to wait for the trial to settle.
		if pair {
			return fmt.Errorf("update: 6.18 is on trial after 'techo5 tools kernel restore --to-6.18'; %s waits until it settles (five healthy minutes after it starts), or 'techo5 tools kernel restore --to-4.9' goes back to 4.9", m.Version)
		}
		return fmt.Errorf("update: going back to 6.18 did not finish; run 'techo5 tools kernel restore --to-6.18' again, or 'techo5 tools kernel clear' to stay on 4.9; %s waits until then", m.Version)
	}
	if kernel.OnTrial(kernel.Default) {
		return fmt.Errorf("update: a new kernel is on trial; %s waits until it is over", m.Version)
	}
	// Built from the release's pack where the unit and the manifest allow it (delta_linux.go): only the
	// changed files are downloaded, and no tarball is stored. A failure leaves no state file on the other
	// slot (which keeps the previous release unless the build had to give it up), and the tarball path
	// below runs as it always has. unpacked is the tarball's tree size as the delta's index tells it.
	var unpacked int64
	if !pair && b.Delta != nil && deltaBoard {
		err := installDeltaHint(ctx, m, key, b, progress, phase, &unpacked)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil || errors.Is(err, errSwitchFailed) || errors.Is(err, errOtherBoard) || errors.Is(err, errWakeAside) {
			// After the switch was asked for, slotctl's state is what it is: no tarball over it. And the
			// tarball of a release that is not for this device is not for it either.
			return err
		}
		if errors.Is(err, errNoDelta) {
			slog.Info("update: not building from the delta", "why", err)
		} else {
			slog.Warn("update: the delta build failed; fetching the whole rootfs", "version", m.Version, "err", err)
		}
	}
	dir := tarballDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	to := filepath.Join(dir, "techo5-rootfs-"+m.Version+".tar.gz")
	if dir != rootfsDir {
		// An earlier build downloaded here; its leftovers only take the room the store needs.
		if old, _ := filepath.Glob(filepath.Join(rootfsDir, "techo5-rootfs-*")); len(old) > 0 {
			for _, f := range old {
				os.Remove(f)
			}
		}
	}
	sweepRootfs(to, b)
	if inPlaceBoard {
		sweepStaleInPlace()
	}
	// Before the fetch, not after it: a tarball this size arriving on a full data partition is how the
	// device ends up with no room for its own state either. On a one-store board (cannoli, brownie), a
	// store holding two full slots may only lack room because the other slot has not been emptied yet:
	// empty that spare slot first when doing so makes enough room for the download.
	needBytes := b.Size - partial(to, b)
	// On UBIFS the download is held to a tenth more and the margin: room for data not yet written is
	// reserved before it is, and the store also holds the unit's own state (the Dot 5 bench saw a download
	// that fit by the bytes take the store to nothing free for a second).
	dlNeed := needBytes
	if fsRatio(dir) < 1 {
		dlNeed += needBytes/10 + slotMargin
	}
	// An install that will be refused once the tarball is here is refused now, before the download
	// writes it (delta_linux.go, inPlaceWouldRefuse), when the delta's index has said how large it unpacks.
	if inPlaceBoard && unpacked > 0 {
		if err := inPlaceWouldRefuse(b.Size, partial(to, b), unpacked); err != nil {
			return roomHint(err)
		}
	}
	flashTo := to
	ramDir := ""
	if err := room(dir, dlNeed); err != nil {
		if ramRootfsLayoutOK() {
			// A TECHO5-only Brownie has a second slot on its own volume. Downloading
			// onto userdata need not be a prerequisite for installing to that slot.
			var ramErr error
			ramDir, ramErr = prepareRAMRootfs(b.Size)
			if ramErr != nil {
				return roomHint(fmt.Errorf("%w; RAM staging unavailable: %v", err, ramErr))
			}
			defer func() {
				if err := os.RemoveAll(ramDir); err != nil {
					slog.Warn("update: cleaning RAM staging", "dir", ramDir, "err", err)
				}
			}()
			to = filepath.Join(ramDir, filepath.Base(to))
			slog.Info("update: downloading rootfs into RAM", "file", to, "size", b.Size)
		} else {
			if !inPlaceBoard || !makeRoomFromOtherSlot(ctx, dir, dlNeed) {
				return roomHint(err)
			}
			// Measured again, and with the margin: what UBIFS gives back can be less than the slot's size,
			// and a store whose free space cannot be read is not assumed to have room.
			free, want := freeAt(dir), max(dlNeed, needBytes+slotMargin)
			if free < 0 {
				return errSpaceUnread
			}
			if free < want {
				return roomHint(fmt.Errorf("update: %d bytes free on %s after emptying the other slot, need %d", free, dir, want))
			}
		}
	}
	if err := download(ctx, b, to, progress); err != nil {
		return err
	}
	// One build can serve several boards, and an older release of it not this one (boardfit_linux.go).
	if err := tarballServes(to, m.Version); err != nil {
		os.Remove(to)
		return err
	}
	// A store with room for one slot only (the Echo Dot 4th or 5th gen with Fire OS kept) cannot take a
	// second: found out here, before slotctl unpacks anything, and the running slot is replaced at the reboot.
	plan, unpacked, _ := installPlan(to)
	// RAM does not survive the reboot that applies an in-place install. Recheck
	// the layout too, in case the active slot or its mounts changed during the fetch.
	if ramDir != "" && (plan != planOtherSlot || !ramRootfsLayoutOK()) {
		return errors.New("update: RAM-staged rootfs requires separate A/B slots with no switch pending")
	}
	if plan == planInPlace {
		err := installInPlace(ctx, to, unpacked, phase)
		if err != nil {
			os.Remove(to)
		}
		return err
	}
	// The other slot's tree is about to be replaced: a record of what the old one took no longer applies.
	if other := otherSlotIn(storeRoot(), bootedSlot()).Name; other != "" {
		os.Remove(filepath.Join(storeRoot(), "slots", other+flashSuffix))
	}
	slog.Info("update: installing the rootfs into the other slot", "version", m.Version, "file", to)
	// A bar stuck at the end of the download is not what is happening now, and the unpack is the step
	// the device must not lose power in: the display is told so, and told again while it runs, since
	// slotctl says nothing at all until it returns.
	report(phase, installStep)
	stop := stillInstalling(phase)
	cmd := withLock(exec.CommandContext(ctx, slotctl, "install", to))
	out, err := cmd.CombinedOutput()
	stop()
	os.Remove(to)
	if err != nil {
		if bytes.Contains(out, []byte("No space left on device")) {
			// Said where Home Assistant's update card and the screen show it, not only in a log: the
			// usual reason is a store that never grew past the size it was installed at (#192).
			return fmt.Errorf("update: the store has no room for the new slot (%w). If it never grew after "+
				"the install (STORE=/store slotctl status, /data/techo5-linux/grow.log), grow it as your device's "+
				"install guide says (%s)", err, noRoomGuide())
		}
		return fmt.Errorf("update: slotctl install: %w: %s", err, out)
	}
	if ramDir != "" {
		// The successful RAM download supersedes any flash partial we kept for retry.
		os.Remove(partPath(flashTo, b))
	}
	if pair {
		// The new slot's modules fit only the kernel it carries: that kernel goes to the boot partition
		// with the switch, on trial with the slot, and a failed trial puts both back. A failure here
		// leaves the old kernel and puts the old slot active again (it is good, the unit runs it).
		next := pairOther(booted)
		written, perr := prepareKernel(filepath.Join(storeRoot(), "slots", next), booted)
		if perr != nil {
			if back, serr := withLock(exec.CommandContext(ctx, slotctl, "switch", booted)).CombinedOutput(); serr != nil {
				return fmt.Errorf("update: the new slot's kernel could not be written (%w) and slot %s could not be made active again (%v: %s); "+
					"the init boots slot %s, the one that fits the kernel", perr, booted, serr, bytes.TrimSpace(back), booted)
			}
			return fmt.Errorf("update: the new slot's kernel could not be written: %w; slot %s stays active", perr, booted)
		}
		slog.Warn("update: 6.18 slot installed", "version", m.Version, "slot", next, "kernel written", written)
	}
	slog.Warn("update: rootfs installed, ready to reboot into it", "version", m.Version, "slotctl", string(out))
	return nil
}

// pairOther is the other slot of the 6.18 pair.
func pairOther(s string) string {
	if s == "618" {
		return "618b"
	}
	return "618"
}

// runningKernel is the kernel release this system runs (a stand-in in tests).
var runningKernel = func() string {
	b, _ := os.ReadFile("/proc/sys/kernel/osrelease")
	return string(bytes.TrimSpace(b))
}

// runningBuild is the running kernel's `uname -v` ("#N SMP PREEMPT ..."), whose N is its build id (a
// stand-in in tests).
var runningBuild = func() string {
	b, _ := os.ReadFile("/proc/sys/kernel/version")
	return string(bytes.TrimSpace(b))
}

// movedByInstaller is whether only the installer on a computer moves this board from 4.9 to 6.18: every
// board of the 6.18 pair but the 2nd gen Show 5, which has restore --to-6.18 of its own.
func movedByInstaller(board string) bool {
	return board == rookBoard || board == "checkers" || board == "crown"
}

// rookBoard is the Echo Spot's name in layout.Board.
const rookBoard = "rook"

// pair618Board is a board that runs TECHO5's 6.18 kernel from the slot pair 618/618b: its kernel's
// paths, and the rootfs key its pair takes.
type pair618Board struct {
	kernel kernel.Paths
	key    string
}

var (
	cronosPair = pair618Board{kernel.CronosDefault, "arm-cronos618"}
	rookPair   = pair618Board{kernel.RookDefault, "arm-rook618"}
	// The key is written out whole: tools/install-checkers618.py looks for it in the daemon.
	checkersPair = pair618Board{kernel.CheckersDefault, "arm-checkers618"}
	crownPair    = pair618Board{kernel.CrownDefault, "arm-crown618"}
)

// onPair618 is the 6.18 pair board this unit is (a Show 5, the 1st gen Show 8 or the Echo Spot on 6.18), ok
// false on any other kernel or board (a stand-in in tests).
var onPair618 = func() (pair618Board, bool) {
	switch {
	case layout.CronosMainline():
		return cronosPair, true
	case layout.SpotMainline():
		return rookPair, true
	case layout.CheckersMainline():
		return checkersPair, true
	case layout.CrownMainline():
		return crownPair, true
	}
	return pair618Board{}, false
}

// pairKernel is the kernel paths of this unit's 6.18 pair board; off the pair, cronos's (only the
// state directory, which every board shares, is read then).
func pairKernel() kernel.Paths {
	if b, ok := onPair618(); ok {
		return b.kernel
	}
	return kernel.CronosDefault
}

// runningShipped is the sha256 of the shipped kernel image the kernel state says is in the boot
// partition ("" when it does not say; a stand-in in tests).
var runningShipped = func() string { return kernel.ShippedNow(pairKernel()) }

// imageFits is whether slot name carries the kernel image in the partition now. Unknown on either side
// (a slot from before it carried one, no kernel state) fits, as before.
func imageFits(name string) bool {
	cur := runningShipped()
	b, err := os.ReadFile(filepath.Join(storeDir, "slots", name, strings.TrimPrefix(pairKernel().ShippedSum, "/")))
	if cur == "" || err != nil {
		return true
	}
	f := strings.Fields(string(b))
	return len(f) == 0 || strings.EqualFold(f[0], cur)
}

// prepareKernel writes the kernel the slot at slotDir carries to the boot partition, on trial, with the
// slot the unit runs now to go back to (a stand-in in tests).
var prepareKernel = func(slotDir, prev string) (bool, error) {
	b, ok := onPair618()
	if !ok {
		return false, errors.New("update: this unit is not on TECHO5's 6.18 kernel; no kernel goes with the slot")
	}
	p := b.kernel
	dev, err := kernel.PartitionDevice(p.Board.Partition())
	if err != nil {
		return false, err
	}
	p.Boot = dev
	return kernel.Prepare(p, slotDir, prev)
}

// pairInstallOK says why an install into the other slot of the 6.18 pair is refused, or nil. It is
// refused unless this is a Show 5, the 1st gen Show 8 or the Echo Spot on 6.18 offered its own rootfs
// (arm-cronos618, arm-checkers618, arm-crown618, arm-rook618), and the booted slot is the good, active one (it is what the unit falls
// back on while the new slot is on trial). A kernel trial that is running, failed or unreadable refuses
// too (it is also refused by installRootfs, kernel.OnTrial). slotctl checks the rest again.
func pairInstallOK(booted, key string) error {
	b, ok := onPair618()
	if !ok {
		return fmt.Errorf("update: slot %s is a 6.18 slot, and this is not a Show 5, a 1st gen Show 8 or an Echo Spot on TECHO5's 6.18 kernel; nothing is installed", booted)
	}
	if key != b.key {
		return fmt.Errorf("update: the 6.18 pair takes the %s rootfs, not %s", b.key, key)
	}
	if kernel.Chose49(kernel.Default) {
		// Seen on 6.18 only when 'restore --to-4.9' was cut off after its mark and before the 4.9 image went back
		// (it writes the mark first): running it again finishes going to 4.9.
		return fmt.Errorf("update: 4.9 was chosen by the owner (chose-4.9); no 6.18 slot is installed until %s, or run `techo5 tools kernel restore --to-4.9` again to finish going to 4.9", b.kernel.Board.To618())
	}
	// Before slotctl install empties the other slot: that slot holds the kernel the previous image (prev.img)
	// belongs to, which a kernel rollback needs, and a failed or unreadable kernel state is not one to build on.
	if k := kernel.StateKind(kernel.Default); k == "trial" || k == "failed" || k == "unreadable" {
		return fmt.Errorf("update: the kernel state is %s; no new slot is installed over the other one until it is settled or cleared (techo5 tools kernel restore or clear)", k)
	}
	st := otherSlotIn(storeDir, pairOther(booted)) // the booted slot, seen as the other one's other
	if st.State != "good" {
		return fmt.Errorf("update: the running slot %s is %s, not good: it is the fall-back, so no new slot is installed over the other one yet", booted, st.State)
	}
	if b, err := os.ReadFile(filepath.Join(storeDir, "active618")); err == nil && strings.TrimSpace(string(b)) != booted {
		return fmt.Errorf("update: slot %s is active next boot, not the running %s; a switch is pending", bytes.TrimSpace(b), booted)
	}
	return nil
}

// noRoomGuide names the guide of this device for the store's room: the Echo Dot 4th or 5th gen's on an
// in-place board, else the Show 8 2nd gen's.
func noRoomGuide() string {
	if inPlaceBoard {
		return inPlaceGuide().volumes()
	}
	return "the Show 8 2nd gen's from TWRP: docs/install-athena.md, \"The store did not grow\""
}

// rebootIntoSlot restarts the device into the slot that was just installed. It is called with the
// install lock still held, after the countdown, so the reboot is not lost to a deferred call that
// dies with the process (seen on the first over-the-air install, 2026-09-16 — the slot was ready,
// the device sat on the old one until someone rebooted it).
func rebootIntoSlot() error {
	if err := bootreason.Reboot(bootreason.Update); err != nil {
		return fmt.Errorf("update: rootfs installed but the reboot failed: %w", err)
	}
	return nil
}

// bootedSlot is the slot the initramfs booted, a or b, or "" off a slot.
func bootedSlot() string {
	b, err := os.ReadFile(slotFile)
	if err != nil {
		return ""
	}
	return string(bytes.TrimSpace(b))
}

// OtherSlot is the slot a rollback would go back to; false on a device that does not boot from slots.
func OtherSlot() (Slot, bool) {
	if !slotSystem() {
		return Slot{}, false
	}
	return otherSlotIn(storeRoot(), bootedSlot()), true
}

// RollBack boots the other slot's release in place of this one: slotctl marks the booted slot bad and
// the other active (and tells the boot layer, where there is one), and the device reboots into it. It
// refuses, before anything is written, unless the other slot is good, and while an install is running,
// which is about to replace the other slot. rolled, when not nil, is called once slotctl has switched
// and before the reboot, for what has to be saved first.
func RollBack(rolled func()) error {
	if !installing.TryLock() {
		return ErrInstalling
	}
	defer installing.Unlock()

	if !slotSystem() {
		return errors.New("update: this device does not boot from slots, so there is nothing to roll back to")
	}
	if imageMode() {
		// It takes the update lock itself, and a second one here would wait on this one.
		return rollBackImage(context.Background(), rolled)
	}
	release, err := lockStore()
	if err != nil {
		return err
	}
	defer release()
	booted := bootedSlot()
	other := otherSlotIn(storeRoot(), booted)
	if err := canRollBack(booted, other); err != nil {
		return err
	}
	if err := otherSlotIntact(other.Name); err != nil {
		return err
	}
	// On the 6.18 pair the other slot boots only on the kernel its modules are for. When the last update
	// changed the kernel too, a slot rollback would leave a slot the kernel cannot start: the kernel goes
	// back first (techo5 tools kernel restore), which also makes the slot that fits it active.
	// The build id leaves out the device trees (they change only the DTB), so a kernel image that differs
	// only there has the same release and build: the slot's own image is compared with the one in the
	// partition too, or a rollback would keep the newer DTB.
	if pairSlot(booted) && (other.Kernel != runningKernel() || !buildFits(other.Build, runningBuild()) || !imageFits(other.Name)) {
		return fmt.Errorf("update: slot %s is for kernel %q build %q and this one runs %q build %q; put the previous kernel back first "+
			"(techo5 tools kernel restore), which boots slot %s with it", other.Name, other.Kernel, other.Build,
			runningKernel(), runningBuild(), other.Name)
	}
	slog.Warn("update: rolling back to the other slot", "from", booted, "to", other.Name, "version", other.Version)
	out, err := withLock(exec.Command(slotctl, "rollback")).CombinedOutput()
	if err != nil {
		return fmt.Errorf("update: slotctl rollback: %w: %s", err, bytes.TrimSpace(out))
	}
	slog.Warn("update: rolled back, rebooting", "slotctl", string(bytes.TrimSpace(out)))
	if rolled != nil {
		rolled()
	}
	if err := rollbackReboot(); err != nil {
		return fmt.Errorf("%w (%v)", ErrRebootAfterRollback, err)
	}
	return nil
}
