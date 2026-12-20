package kernel

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// The mic FPGA program the first switch-over to 6.18 stored (tools/linux/mt8163/kernel/install-fpga-fw.sh):
// its name, length and sha256 are pinned there; the 6.18 init re-hashes it at every boot.
var (
	fpgaName = "i2s_to_spi_4ch_v208.bin"
	fpgaLen  = 30962
	fpgaSum  = "0c07cb13b0656a326edc8023511903c7a7111ca013c94e9594057081afd6408b"
)

// Make618Next makes slot (618 or 618b) the one the 6.18 init boots next, from the 4.9 side (slotctl
// use618: it writes active618 only, never a, b or active). A variable, so a test can use its own.
var Make618Next = func(slot string) error {
	out, err := exec.Command("/usr/local/sbin/slotctl", "use618", slot).CombinedOutput()
	if err != nil {
		return fmt.Errorf("slotctl use618 %s: %w: %s", slot, err, strings.TrimSpace(string(out)))
	}
	return nil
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

// slot618 checks one 6.18 slot on the store: committed good before (slotctl's state file says good),
// and carrying its boot-cronos.img with a matching sha256. It returns the image and its sum.
func (p Paths) slot618(slot string) (img []byte, sum string, err error) {
	st, _ := os.ReadFile(filepath.Join(SlotStore, slot+".state"))
	if _, e := os.Stat(filepath.Join(SlotStore, slot)); e != nil {
		return nil, "", fmt.Errorf("slot %s is not on the store", slot)
	}
	if k := strings.TrimSpace(string(st)); k != "good" {
		if k == "" {
			k = "unknown"
		}
		return nil, "", fmt.Errorf("slot %s is %s, not good: it has not committed on 6.18", slot, k)
	}
	q := p
	q.Shipped = filepath.Join(SlotStore, slot, "usr/share/techo5/kernel/boot-cronos.img")
	q.ShippedSum = q.Shipped + ".sha256"
	img, sum, ok, err := q.shipped()
	if err != nil {
		return nil, "", fmt.Errorf("slot %s: %w", slot, err)
	}
	if !ok {
		return nil, "", fmt.Errorf("slot %s carries no boot-cronos.img", slot)
	}
	return img, sum, nil
}

// RestoreTo618 is the way from 4.9 to 6.18 for a 2nd gen Show 5 that went back to 4.9 (or never left a
// kept 6.18 slot): the 6.18 slot already on the store, its kernel on trial for Tries boots, with the
// 4.9 slot it came from to go back to. It refuses (touching nothing) unless: this is a cronos running
// 4.9 from slot a or b, with no switch pending; the kernel state is none or good (a trial or failed
// state refuses, except the leftover of an interrupted run of this command, which the partition shows
// by not holding the trial's image); the boot partition holds a pinned 4.9 image; a 6.18 slot (618 or
// 618b) is whole on the store, committed good before (slotctl's state file says good) and carries
// boot-cronos.img with a matching sha256; and the mic FPGA program is stored. The caller reboots.
//
// Order, so that a power cut at any point leaves something bootable and a state this can run again on:
//  1. the 4.9 image on the partition is kept as prev.img (and as way-back-4.9.img when none is yet);
//     the slot to go back to goes in prev-slot. Harmless alone: with no trial nothing reads them.
//  2. the state becomes the trial, before the image (as RestoreTo49 does): a cut leaves 4.9 on the
//     partition with a trial that does not match it; Boot drops that, and this runs again.
//  3. the 6.18 slot is made next (slotctl use618; active618 only). A cut here leaves 4.9 booting.
//  4. chose-4.9 and that kernel's bad entry go (the owner now chooses 6.18).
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
	if act, err := os.ReadFile(filepath.Join(storeDir, "active")); err == nil && strings.TrimSpace(string(act)) != from {
		return fmt.Errorf("slot %s is active next boot, not the running %s; a switch is pending", strings.TrimSpace(string(act)), from)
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
	if b, err := os.ReadFile(filepath.Join(storeDir, "active618")); err == nil && strings.TrimSpace(string(b)) == "618b" {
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
	if f, err := parseImage(img); err != nil || !f.idOK() || !cronosBoot(f) {
		return fmt.Errorf("slot %s's kernel is not TECHO5's 6.18 image; not writing it", slot)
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
		p.removeFile("prev-slot")
		return err
	}
	p.removeFile("noroute")
	p.removeFile("retry")
	undo := func() {
		p.writeState(s)
		p.removeFile("prev-slot")
	}
	// 3. the slot next.
	if err := Make618Next(slot); err != nil {
		undo()
		return fmt.Errorf("slot %s could not be made the next 6.18 slot: %w", slot, err)
	}
	// 4. the owner's choice.
	had, wasBad := p.Chose49(), p.bad()[sum]
	if wasBad {
		if err := p.clearBad(sum); err != nil {
			undo()
			return err
		}
	}
	if had {
		p.removeFile(chose49)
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
