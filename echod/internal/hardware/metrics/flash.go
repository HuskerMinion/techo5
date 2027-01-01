package metrics

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// Flash is the eMMC the device boots from, by its name under /sys/block ("mmcblk0"), or empty where
// none is found. It is the mmcblk device whose card says it is an MMC: an SD card in a slot says SD,
// and the boot and rpmb areas of the eMMC have block devices of their own (mmcblk0boot0, mmcblk0rpmb)
// that are left out by name, since their counts are not the user area's. Looked for once, at start-up.
func (r Reader) Flash() string {
	devs, _ := filepath.Glob(r.path("sys/block/mmcblk*"))
	for _, dev := range devs {
		name := filepath.Base(dev)
		if _, err := strconv.Atoi(strings.TrimPrefix(name, "mmcblk")); err != nil {
			continue
		}
		if kind, err := text(dev + "/device/type"); err == nil && kind == "MMC" {
			return name
		}
	}
	return ""
}

// FlashLifeUsed is the chip's own estimate of how much of its rated life is used, in percent, from
// EXT_CSD DEVICE_LIFE_TIME_EST_TYP_A and _B, which the kernel prints in life_time as two hex values.
// Each counts in tenths of the rated life: 0x01 is 0 to 10 percent used, 0x0A is 90 to 100, and 0x0B
// is past it. The figure is the top of the range of the more worn of the two, so 0x03 reads 30 and
// 0x0B reads 110: one number Home Assistant can graph and alert on, where a range as text could only
// be shown. 0x00 is a chip older than eMMC 5.0, which keeps no estimate, and reads as nothing, as does
// a value past 0x0B, which the standard leaves undefined.
//
// The kernel reads EXT_CSD once, when it finds the card, so the file does not move while the device
// runs and once at start-up is all the reading it needs.
func (r Reader) FlashLifeUsed(dev string) Reading {
	if dev == "" {
		return Reading{}
	}
	body, err := text(r.path("sys/block/" + dev + "/device/life_time"))
	if err != nil {
		return Reading{}
	}
	fields := strings.Fields(body)
	if len(fields) != 2 {
		return Reading{}
	}
	var worst uint64
	for _, f := range fields {
		v, ok := hexByte(f)
		if !ok || v > 0x0B {
			return Reading{}
		}
		worst = max(worst, v)
	}
	if worst == 0 {
		return Reading{}
	}
	return known(float64(10 * worst))
}

// FlashSpareBlocks is the chip's pre-end-of-life status, EXT_CSD PRE_EOL_INFO, as the kernel prints
// it in pre_eol_info: 1 is normal, 2 is a warning (80 percent of the spare blocks used) and 3 is
// urgent (90 percent). 0 is a chip that does not say, or no file. The 6.18 kernel prints "0x01" and the
// 3.18, 4.4 and 4.9 kernels "01", so the prefix is optional. Read once, as life_time is.
func (r Reader) FlashSpareBlocks(dev string) int {
	if dev == "" {
		return 0
	}
	body, err := text(r.path("sys/block/" + dev + "/device/pre_eol_info"))
	if err != nil {
		return 0
	}
	v, ok := hexByte(body)
	if !ok || v > 3 {
		return 0
	}
	return int(v)
}

// statFieldsWithDiscards is the field count of /sys/block/<dev>/stat starting with Linux 4.18,
// when discards gained columns of their own (fields 12-15; Linux 5.5 added flush columns for 17).
// Earlier kernels add discarded sectors to field 7 (sectors written), so a trim would look like
// gigabytes written to the chip unless its bytes are subtracted.
const statFieldsWithDiscards = 15

// flashTrimPath keeps the bytes trimmed since boot under /run (a tmpfs cleared at reboot, matching
// the kernel's block stat counter), keyed by the kernel boot ID from flashBootIDPath. Both are
// variables so tests can point them at temporary files.
var (
	flashTrimPath   = "/run/techo5/flash-trimmed"
	flashBootIDPath = "/proc/sys/kernel/random/boot_id"
)

// flashTrimmed is the bytes trimmed since boot, loaded lazily from flashTrimPath and updated there
// after each trim so restarting echod without a reboot does not lose the offset and make
// FlashWritten jump by gigabytes. flashFloor is the highest adjusted reading returned for each stat
// path in this process so a trim whose reported length slightly exceeds the sectors added to field 7
// never makes Home Assistant's total_increasing sensor dip backwards.
var (
	flashTrimMu     sync.Mutex
	flashTrimLoaded bool
	flashTrimming   int // trims running (WithFlashTrim), whose bytes are not in flashTrimmed yet
	flashTrimmed    uint64
	flashFloor      = map[string]uint64{}
)

// currentBootID returns the kernel's per-boot UUID from flashBootIDPath, or empty if unavailable.
func currentBootID() string {
	id, err := text(flashBootIDPath)
	if err != nil {
		return ""
	}
	return id
}

// loadFlashTrimLocked restores flashTrimmed from flashTrimPath on first use if the file's boot ID
// matches this boot. Caller holds flashTrimMu.
func loadFlashTrimLocked() {
	if flashTrimLoaded {
		return
	}
	flashTrimLoaded = true
	if flashTrimPath == "" {
		return
	}
	bootID := currentBootID()
	if bootID == "" {
		return
	}
	body, err := text(flashTrimPath)
	if err != nil {
		return
	}
	fields := strings.Fields(body)
	if len(fields) != 2 || fields[0] != bootID {
		return
	}
	if v, err := strconv.ParseUint(fields[1], 10, 64); err == nil {
		flashTrimmed = v
	}
}

// saveFlashTrimLocked writes the current boot ID and flashTrimmed to flashTrimPath so a daemon
// restart within the same boot keeps the offset. Errors are ignored because /run may be unavailable
// or read-only in tests and non-Linux environments. Caller holds flashTrimMu.
func saveFlashTrimLocked() {
	if flashTrimPath == "" {
		return
	}
	bootID := currentBootID()
	if bootID == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(flashTrimPath), 0o755); err != nil {
		return
	}
	tmp := flashTrimPath + ".tmp"
	body := []byte(bootID + " " + strconv.FormatUint(flashTrimmed, 10) + "\n")
	if err := os.WriteFile(tmp, body, 0o644); err != nil {
		return
	}
	if err := os.Rename(tmp, flashTrimPath); err != nil {
		_ = os.Remove(tmp)
	}
}

// WithFlashTrim runs fn, a trim, and adds the bytes it reports to the trimmed-since-boot offset.
// While it runs, FlashWritten answers the last reading it gave on a kernel that counts discards as
// writes, so a diagnostic sample that lands during a trim never sees the discarded sectors before
// the offset that cancels them. The lock is not held across fn: a first weekly trim can take
// minutes, and every diagnostic sample would wait behind it.
func WithFlashTrim(fn func() (uint64, error)) (uint64, error) {
	flashTrimMu.Lock()
	loadFlashTrimLocked()
	flashTrimming++
	flashTrimMu.Unlock()
	n, err := fn()
	flashTrimMu.Lock()
	defer flashTrimMu.Unlock()
	flashTrimming--
	if err == nil && n > 0 {
		flashTrimmed += n
		saveFlashTrimLocked()
	}
	return n, err
}

// FlashWritten is what has been written to the eMMC since boot, in bytes: field 7 of the device's
// stat, which counts 512-byte sectors whatever the chip's own sector size, written to any partition
// of its user area. The boot areas are devices of their own and are not in it, which leaves out only
// a kernel or bootloader update; everything the system writes as it runs goes to the user area.
//
// On kernels older than 4.18 (fewer than 15 stat fields) discards are counted in field 7, so the
// bytes trimmed since boot are subtracted, clamped so the reading never goes negative or backwards.
// On 4.18 and later discards have their own fields and nothing is subtracted.
func (r Reader) FlashWritten(dev string) Reading {
	if dev == "" {
		return Reading{}
	}
	statPath := r.path("sys/block/" + dev + "/stat")

	flashTrimMu.Lock()
	defer flashTrimMu.Unlock()

	body, err := text(statPath)
	if err != nil {
		return Reading{}
	}
	fields := strings.Fields(body)
	if len(fields) < 7 {
		return Reading{}
	}
	sectors, err := strconv.ParseUint(fields[6], 10, 64)
	if err != nil {
		return Reading{}
	}
	written := sectors * 512
	if len(fields) < statFieldsWithDiscards {
		if flashTrimming > 0 {
			// A trim is running and its bytes are not in the offset yet: the last reading stands.
			if prev, ok := flashFloor[statPath]; ok {
				return known(float64(prev))
			}
			return Reading{}
		}
		loadFlashTrimLocked()
		if written > flashTrimmed {
			written -= flashTrimmed
		} else {
			written = 0
		}
		if prev := flashFloor[statPath]; written < prev {
			written = prev
		} else {
			flashFloor[statPath] = written
		}
	}
	return known(float64(written))
}

// hexByte reads a value the mmc driver prints in hex, with or without its 0x.
func hexByte(s string) (uint64, bool) {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(strings.TrimPrefix(s, "0x"), "0X")
	v, err := strconv.ParseUint(s, 16, 8)
	return v, err == nil
}
