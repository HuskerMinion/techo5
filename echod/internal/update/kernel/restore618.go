package kernel

import (
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// The mic FPGA program the first switch-over to 6.18 stored (tools/linux/mt8163/kernel/install-fpga-fw.sh):
// its name, length and sha256 are pinned there; the 6.18 init re-hashes it at every boot.
var (
	fpgaName = "i2s_to_spi_4ch_v208.bin"
	fpgaLen  = 30962
	fpgaSum  = "0c07cb13b0656a326edc8023511903c7a7111ca013c94e9594057081afd6408b"
)

// LockFile is the store's update lock while a restore command holds it; slotctl gets it as descriptor 3.
var LockFile *os.File

// Make618Next makes slot (618 or 618b) the one the 6.18 init boots next, from the 4.9 side (slotctl
// use618: it writes active618 only, never a, b or active). A variable, so a test can use its own.
var Make618Next = func(slot string) error {
	cmd := exec.Command("/bin/sh", slotctlFor(slot), "use618", slot)
	if LockFile != nil {
		cmd.ExtraFiles = []*os.File{LockFile}
		cmd.Env = append(os.Environ(), "T5_LOCK_FD=3")
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("slotctl use618 %s: %w: %s", slot, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// systemSlotctl is the running 4.9 system's own slotctl.
var systemSlotctl = "/usr/local/sbin/slotctl"

// slotctlFor is the slotctl that makes slot next: the 6.18 slot's own copy when it knows use618, else the 4.9
// system's. The 4.9 system is whatever release the unit had when it moved to 6.18, and one older than use618
// (before v1.6.85) has a slotctl without it; the 6.18 slot the unit goes back to is newer and carries one that
// has it. slotctl is the same shell script on both kernels, run with /bin/sh (a store mounted noexec, a lost
// mode bit), and use618 needs nothing beside it. Only a regular file is taken, not a link out of the slot.
func slotctlFor(slot string) string {
	own := filepath.Join(SlotStore, slot, "usr/local/sbin/slotctl")
	if fi, err := os.Lstat(own); err == nil && fi.Mode().IsRegular() {
		if b, err := os.ReadFile(own); err == nil && bytes.Contains(b, []byte("cmd_use618")) {
			return own
		}
	}
	return systemSlotctl
}

// fpgaThere checks the FPGA program is in place and whole.
func (p Paths) fpgaThere() error {
	b, err := os.ReadFile(filepath.Join(p.Fw, fpgaName))
	if err != nil {
		return fmt.Errorf("the mic FPGA program (%s) is not stored on this unit; run the 6.18 installer first (it runs install-fpga-fw.sh)", filepath.Join(p.Fw, fpgaName))
	}
	if len(b) != fpgaLen || sha(b) != fpgaSum {
		return fmt.Errorf("the stored mic FPGA program (%s) does not match its pinned length and sha256; run the 6.18 installer to store it again", filepath.Join(p.Fw, fpgaName))
	}
	return nil
}

// bannerRe is the "Linux version <release> ... #<build> " banner a kernel carries (the same one
// tools/linux/mt8163/kernel/kernel-build-id.py reads).
var bannerRe = regexp.MustCompile(`Linux version (\S+)[^\n\x00]*?#([0-9]+) `)

// kernelBanner is the release (uname -r) and build id (the "#N" of uname -v) of the kernel inside a
// boot image: what the 6.18 init compares the slot's root with after that kernel boots.
func kernelBanner(im *image) (release, build string, err error) {
	if im.kernelSize == 0 || im.kernelAt+int(im.kernelSize) > len(im.data) {
		return "", "", errors.New("the image holds no kernel")
	}
	k := im.data[im.kernelAt : im.kernelAt+int(im.kernelSize)]
	if len(k) > 2 && k[0] == 0x1f && k[1] == 0x8b {
		zr, e := gzip.NewReader(bytes.NewReader(k))
		if e != nil {
			return "", "", e
		}
		zr.Multistream(false) // the device tree behind the Image.gz is ignored
		b, e := io.ReadAll(io.LimitReader(zr, 128<<20))
		if e != nil {
			return "", "", e
		}
		k = b
	}
	m := bannerRe.FindSubmatch(k)
	if m == nil {
		return "", "", errors.New("the kernel has no Linux version banner")
	}
	return string(m[1]), string(m[2]), nil
}

// rootFor checks a slot's root the way sl_slot_check (tools/linux/mt8163/kernel/sysinit/sysinit-lib.sh)
// does once the 6.18 kernel runs: the 6.18 init rejects a slot that fails it before userspace is there
// to roll back, which leaves only the USB rescue. Every test here is that function's, in its order.
func rootFor(root, release, build, key string) error {
	if release == "" || strings.ContainsAny(release, "/\x00") || release == ".." {
		return fmt.Errorf("the kernel's release %q is not usable", release)
	}
	if fi, err := os.Lstat(filepath.Join(root, "sbin/init")); err != nil || (fi.Mode()&os.ModeSymlink == 0 && (!fi.Mode().IsRegular() || fi.Mode()&0o111 == 0)) {
		return errors.New("slot has no /sbin/init")
	}
	got, _ := os.ReadFile(filepath.Join(root, "etc/techo5/kernel-release"))
	if strings.TrimRight(string(got), "\n") != release {
		return fmt.Errorf("slot is not for kernel %s (kernel-release: %s)", release, strings.TrimRight(string(got), "\n"))
	}
	ok := false
	conf, _ := os.ReadFile(filepath.Join(root, "etc/techo5/device.conf"))
	for _, l := range strings.Split(string(conf), "\n") {
		if key != "" && l == "T5_ROOTFS_KEY="+key {
			ok = true
		}
	}
	if !ok {
		return fmt.Errorf("slot is not an %s root", key)
	}
	if b, err := os.ReadFile(filepath.Join(root, "etc/techo5/kernel-build")); err == nil {
		first, _, _ := strings.Cut(string(b), "\n")
		if strings.NewReplacer(" ", "", "\r", "", "\t", "").Replace(first) != build {
			return fmt.Errorf("slot is for kernel build #%s and this kernel is #%s", strings.TrimSpace(first), build)
		}
	} else if build != "" && build != "1" {
		return fmt.Errorf("slot predates kernel build ids and this kernel is build #%s", build)
	}
	mods := filepath.Join(root, "lib/modules", release)
	for _, f := range []string{"extra/mt76x8_wlan.ko", "modules.dep"} {
		if fi, err := os.Stat(filepath.Join(mods, f)); err != nil || !fi.Mode().IsRegular() {
			return fmt.Errorf("slot has no %s for %s", filepath.Base(f), release)
		}
	}
	return nil
}

// slot618 checks one 6.18 slot on the store: committed good before (slotctl's state file says good),
// carrying the board's boot image with a matching sha256 that is TECHO5's 6.18 image, and a root the 6.18
// init will accept with that kernel (rootFor). It returns the image and its sum.
func (p Paths) slot618(slot string) (img []byte, sum string, err error) {
	st, _ := os.ReadFile(filepath.Join(SlotStore, slot+".state"))
	if _, e := os.Stat(filepath.Join(SlotStore, slot)); e != nil {
		return nil, "", fmt.Errorf("slot %s is not on the store", slot)
	}
	if k := shWord(st); k != "good" {
		if k == "" {
			k = "unknown"
		}
		return nil, "", fmt.Errorf("slot %s is %s, not good: it has not committed on 6.18", slot, k)
	}
	q := p
	q.Shipped = filepath.Join(SlotStore, slot, p.Board.slotImage())
	q.ShippedSum = q.Shipped + ".sha256"
	img, sum, ok, err := q.shipped()
	if err != nil {
		return nil, "", fmt.Errorf("slot %s: %w", slot, err)
	}
	if !ok {
		return nil, "", fmt.Errorf("slot %s carries no %s", slot, p.Board.spec().image)
	}
	f, err := parseImage(img)
	if err != nil || !f.idOK() || !p.Board.is618(f) {
		return nil, "", fmt.Errorf("slot %s's kernel is not TECHO5's 6.18 image; not writing it", slot)
	}
	rel, build, err := kernelBanner(f)
	if err != nil {
		return nil, "", fmt.Errorf("slot %s's kernel: %w", slot, err)
	}
	if err := rootFor(filepath.Join(SlotStore, slot), rel, build, p.Board.spec().rootKey); err != nil {
		return nil, "", fmt.Errorf("slot %s would not boot on its own kernel (the 6.18 init rejects it): %w", slot, err)
	}
	return img, sum, nil
}

// RestoreTo618 is the way from 4.9 to 6.18 for a 2nd gen Show 5 that went back to 4.9 (or never left a
// kept 6.18 slot): the 6.18 slot already on the store, its kernel on trial for Tries boots, with the
// 4.9 slot it came from to go back to. It refuses (touching nothing) unless: this is a cronos running
// 4.9 from slot a or b, with no switch pending; the kernel state is none or good (a trial or failed
// state refuses, except the leftover of an interrupted run of this command, which the partition shows
// by not holding the trial's image); the store's active file is readable and names the running slot,
// whose state is good (the slot a failed trial returns to); the boot partition holds a pinned 4.9
// image; a 6.18 slot (618 or 618b, the other one when the first does not qualify) is whole on the
// store, committed good before, carries boot-cronos.img with a matching sha256, and has a root the
// 6.18 init accepts with that kernel (slot618: /sbin/init, device.conf, kernel-release and build id,
// modules; the init rejects anything less before userspace can roll back); and the mic FPGA program
// is stored. All of it is checked before the first write. The caller reboots.
//
// Order, so that a power cut at any point leaves something bootable and a state this can run again on:
//  1. the 4.9 image on the partition is kept as prev.img (and as way-back-4.9.img when none is yet);
//     the slot to go back to goes in prev-slot. Harmless alone: with no trial nothing reads them.
//  2. the state becomes the trial, before the image (as RestoreTo49 does): a cut leaves 4.9 on the
//     partition with a trial that does not match it; Boot drops that, and this runs again.
//  3. the 6.18 slot is made next (slotctl use618; active618 only), and active618 is read back. A cut
//     or failure here leaves 4.9 booting.
//  4. chose-4.9 and that kernel's bad entry go (the owner now chooses 6.18); a choice that cannot be
//     removed stops here, with the earlier steps undone.
//  5. the 6.18 image is written, with writeBoot's guard and read-back. A failure puts the 4.9 image
//     back, the state and the marks as they were.
//
// A cut after 5 boots the 6.18 kernel on trial; if it does not settle, Boot puts the 4.9 image back,
// marks that kernel bad, and the 4.9 slot (its active file was never touched) boots again.
func RestoreTo618(p Paths) error {
	if p.Board != Cronos {
		return errors.New("only a 2nd gen Show 5 goes to 6.18")
	}
	cur, _ := os.ReadFile(BootedSlotFile)
	from := strings.TrimSpace(string(cur))
	if from != "a" && from != "b" {
		return fmt.Errorf("this unit is not running 4.9 from slot a or b (it runs %q); --to-6.18 starts from 4.9", from)
	}
	storeDir := filepath.Dir(SlotStore)
	// The running slot must be the active one, readably, and committed good: it is the slot a failed
	// trial returns to (slotctl next marks a slot that is not good bad on the way back).
	act, err := os.ReadFile(filepath.Join(storeDir, "active"))
	if err != nil {
		return fmt.Errorf("the store's active slot cannot be read (%w); not going to 6.18 without knowing which slot a failed trial returns to", err)
	}
	if a := shWord(act); a != from {
		return fmt.Errorf("slot %s is active next boot, not the running %s; a switch is pending", a, from)
	}
	if st, _ := os.ReadFile(filepath.Join(SlotStore, from+".state")); shWord(st) != "good" {
		return fmt.Errorf("the running slot %s is %q, not good: a failed 6.18 trial could not return to it", from, shWord(st))
	}
	s, err := p.readState()
	if err != nil {
		return fmt.Errorf("the kernel state is unreadable: %w; run `techo5 tools kernel clear` first", err)
	}
	part, err := p.readBoot()
	if err != nil {
		return err
	}
	switch s.kind {
	case "failed":
		return errors.New("the kernel state is failed: a previous kernel could not be put back; nothing is written (run `techo5 tools kernel clear` once the partition is checked)")
	case "trial":
		if len(part) >= s.length && sha(part[:s.length]) == s.written {
			return errors.New("a kernel is on trial and the boot partition holds it; nothing is written over it")
		}
		Log("a trial left by an interrupted --to-6.18 (the partition does not hold its kernel); going on")
	}
	cp, err := parseImage(part)
	if err != nil {
		return fmt.Errorf("the boot partition: %w", err)
	}
	prev := part[:cp.extent]
	if pinnedCronos49[sha(prev)] == "" {
		return errors.New("the boot partition does not hold a pinned 4.9 image; not writing 6.18 over it")
	}
	if err := p.fpgaThere(); err != nil {
		return err
	}
	// The slot: the one active618 names first, then the other.
	order := []string{"618", "618b"}
	if b, err := os.ReadFile(filepath.Join(storeDir, "active618")); err == nil && shWord(b) == "618b" {
		order = []string{"618b", "618"}
	}
	var slot, sum string
	var img []byte
	var why []string
	for _, c := range order {
		i, sm, err := p.slot618(c)
		if err != nil {
			why = append(why, err.Error())
			continue
		}
		slot, sum, img = c, sm, i
		break
	}
	if slot == "" {
		return fmt.Errorf("no whole 6.18 slot is left on the store (%s); run the 6.18 installer", strings.Join(why, "; "))
	}

	// Whether the owner's choice is there, from a checked Lstat, before anything is written: anything but
	// "not there" stops here, with nothing staged ([review]), and removeFileErr below then has a path it can
	// really remove.
	var had bool
	switch _, err := os.Lstat(p.file(chose49)); {
	case err == nil:
		had = true
	case !errors.Is(err, os.ErrNotExist):
		return fmt.Errorf("the 4.9 choice (%s) cannot be read: %w", chose49, err)
	}

	// prev-slot as it is now, put back as it was if a later step fails: a retry over a trial an interrupted run
	// left has one, and that trial needs it (BackTo618Unfinished, Clear) until it is settled or dropped.
	// A prev-slot that is there and cannot be read stops here, before anything is written: putting it back
	// as it was needs to know what it was.
	oldPrev, oldPrevErr := os.ReadFile(p.file("prev-slot"))
	if oldPrevErr != nil && !errors.Is(oldPrevErr, os.ErrNotExist) {
		return fmt.Errorf("the slot to go back to (prev-slot) cannot be read: %w; nothing is written", oldPrevErr)
	}
	putPrevBack := func() {
		if oldPrevErr == nil {
			if err := writeFile(p.file("prev-slot"), oldPrev); err != nil {
				Log("prev-slot could not be put back as it was: %v", err)
			}
			return
		}
		p.removeFile("prev-slot")
	}

	// 1. keep the 4.9 image and the slot to go back to.
	if _, err := os.Stat(p.file("way-back-4.9.img")); err != nil {
		if err := writeFile(p.file("way-back-4.9.img"), prev); err != nil {
			return fmt.Errorf("keeping the 4.9 kernel: %w", err)
		}
	}
	if err := writeFile(p.file("prev.img"), prev); err != nil {
		return fmt.Errorf("keeping the previous kernel: %w", err)
	}
	if err := writeFile(p.file("prev.sha256"), []byte(sha(prev)+"\n")); err != nil {
		return err
	}
	if err := writeFile(p.file("prev-slot"), []byte(from+"\n")); err != nil {
		return err
	}
	// 2. the trial, before the image.
	if err := p.writeState(state{kind: "trial", tries: Tries, written: sha(img), length: len(img), shipped: sum}); err != nil {
		putPrevBack()
		return err
	}
	p.removeFile("noroute")
	p.removeFile("retry")
	undo := func() {
		p.writeState(s)
		putPrevBack()
	}
	// 3. the slot next.
	if err := Make618Next(slot); err != nil {
		undo()
		return fmt.Errorf("slot %s could not be made the next 6.18 slot: %w", slot, err)
	}
	if b, err := os.ReadFile(filepath.Join(storeDir, "active618")); err != nil || shWord(b) != slot {
		undo()
		return fmt.Errorf("slot %s was not made the next 6.18 slot: active618 reads %q (%v)", slot, shWord(b), err)
	}
	// 4. the owner's choice.
	wasBad := p.bad()[sum]
	if wasBad {
		if err := p.clearBad(sum); err != nil {
			undo()
			return err
		}
	}
	back := func() {
		undo()
		if had {
			writeFile(p.file(chose49), []byte("the owner chose 4.9\n"))
		}
		if wasBad {
			p.markBad(sum)
		}
	}
	if had {
		// The choice must really be gone before the write: a 6.18 image beside a standing choice is
		// the state RestoreTo618 exists to end.
		if err := p.removeFileErr(chose49); err != nil {
			back()
			return fmt.Errorf("the choice of 4.9 (%s) could not be removed: %w", p.file(chose49), err)
		}
	}
	syncAll()
	// 5. the image.
	Log("writing slot %s's kernel %s into %s, on trial; slot %s is where a failed trial goes back to", slot, sum, p.Board.Partition(), from)
	if err := p.writeBoot(img); err != nil {
		Log("the write failed (%v); putting the 4.9 kernel back", err)
		if rerr := p.restore(); rerr != nil {
			Log("THE PREVIOUS KERNEL COULD NOT BE PUT BACK: %v", rerr)
			return errors.Join(fmt.Errorf("writing the kernel: %w", err), fmt.Errorf("putting the 4.9 kernel back: %w", rerr),
				p.writeState(state{kind: "failed", shipped: sum}))
		}
		back()
		return fmt.Errorf("writing the kernel: %w", err)
	}
	return nil
}

// clearBad drops one kernel's entry from the bad list and keeps the others.
func (p Paths) clearBad(shipped string) error {
	var keep bytes.Buffer
	b, _ := os.ReadFile(p.file("bad"))
	for _, l := range strings.Fields(string(b)) {
		if l != shipped {
			keep.WriteString(l + "\n")
		}
	}
	return writeFile(p.file("bad"), keep.Bytes())
}

// shWord is a store file's word as slotctl reads it: its state() and active() take the file through a
// shell command substitution, which drops trailing newlines and nothing else, so "good " or "good\r" is
// not good to slotctl and must not be here either.
func shWord(b []byte) string { return strings.TrimRight(string(b), "\n") }
