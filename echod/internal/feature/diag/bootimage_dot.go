//go:build dot

package diag

import (
	"bytes"
	"os"
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// The boot image of an Echo Dot 2nd and 3rd gen, an Echo 2nd gen and an Echo Input (the kernel and the
// rescue environment in the recovery partition) is not part of an update from Home Assistant: it is built
// per unit and written with tools/update-boot.py. A unit installed before dot-v1.0.59 still has a boot
// image that writes the bootloader message back several steps into the boot. The bootloader clears that
// message at every boot, so a boot cut short in those seconds (a power cut, a crash, a reset) leaves the
// next power-on in Fire OS (techo5-dot #37, #57, #69). Since dot-v1.0.59 the image writes it back first
// thing, and says so in its first breadcrumb in misc: "bootloader message at boot: …". An older image's
// first breadcrumb is "init started", so the breadcrumb tells the two apart on every boot.
//
// Since 2026-11-29 the image also writes boot-fastboot rather than boot-recovery where the unlock's
// loader (kaeru, in expdb) keeps that message across boots, which closes the window altogether. An image
// that hasn't, on a unit whose kaeru would keep it, is out of date too.
//
// The Echo Dot 5th gen boots from slot B through its own U-Boot and never writes misc, so it has nothing
// to report here.

// miscPath and crumbOffset are where the first breadcrumb of this boot is: misc, the 512-byte block 17
// (the initramfs writes breadcrumb n to block 16 + n). expdbPath is where kaeru runs from. Variables, for
// tests.
var (
	miscPath    = "/dev/mmcblk0p8"
	crumbOffset = int64(17 * 512)
	expdbPath   = "/dev/mmcblk0p7"
)

// kaeruLooked is how much of expdb is searched: the loader and kaeru sit in its first 300 KiB.
const kaeruLooked = 2 << 20

// bootImageOld reports whether this unit's boot image predates the bootloader-message fix. known is
// false when the breadcrumb can't be read or isn't one of ours, so no sensor is put up on a guess.
func bootImageOld() (known, old bool) {
	if layout.Cannoli() || layout.Lidar() {
		return false, false
	}
	f, err := os.Open(miscPath)
	if err != nil {
		return false, false
	}
	defer f.Close()
	b := make([]byte, 512)
	n, _ := f.ReadAt(b, crumbOffset) // a short read at the end of misc still holds the breadcrumb
	if n == 0 {
		return false, false
	}
	if known, old = crumbSaysOld(b[:n]); !known || old {
		return known, old
	}
	msg := make([]byte, 32)
	if n, _ := f.ReadAt(msg, 0); n < len(msg) {
		return true, false
	}
	return true, !messageKept(msg) && kaeruKeeps()
}

// messageKept reports whether the bootloader message is boot-fastboot, the one kaeru keeps.
func messageKept(msg []byte) bool {
	return string(bytes.TrimRight(msg, "\x00")) == "boot-fastboot"
}

// kaeruKeepsBuilds are the kaeru builds seen keeping boot-fastboot, by their version string, as the boot
// image's init lists them (techo5-dot tools/linux/init, KAERU_KEEPS). The string boot-fastboot in expdb
// says nothing: some 2.0.0 builds carry it and stop in fastboot for it on every boot (techo5-dot#101),
// and the fixed boot image writes boot-recovery there, which must not read as an old boot image.
var kaeruKeepsBuilds = [][]byte{[]byte("2.0.0-g7673aa2")}

// kaeruKeeps reports whether the loader in expdb is a kaeru build seen keeping boot-fastboot. It is read
// once, at start-up; a partition that can't be read says no, so no update is asked for on a guess.
func kaeruKeeps() bool {
	f, err := os.Open(expdbPath)
	if err != nil {
		return false
	}
	defer f.Close()
	b := make([]byte, kaeruLooked)
	n, _ := f.ReadAt(b, 0)
	for _, build := range kaeruKeepsBuilds {
		if bytes.Contains(b[:n], build) {
			return true
		}
	}
	return false
}

// crumbSaysOld reads one breadcrumb block: "TECHO5-DOT 01 …" (the Dot 2nd gen and the Echo 2nd gen) or
// "TECHO5-DONUT 01 …" (the Dot 3rd gen and the Echo Input).
func crumbSaysOld(b []byte) (known, old bool) {
	line := string(bytes.TrimRight(bytes.SplitN(b, []byte{'\n'}, 2)[0], "\x00"))
	if !strings.HasPrefix(line, "TECHO5-DOT 01 ") && !strings.HasPrefix(line, "TECHO5-DONUT 01 ") {
		return false, false
	}
	return true, !strings.Contains(line, " bootloader message at boot: ")
}
