package metrics

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// fakeSys writes the files given under a fresh root, as the kernel would have them.
func fakeSys(t *testing.T, files map[string]string) Reader {
	t.Helper()
	root := t.TempDir()
	for path, body := range files {
		full := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return Reader{Root: root}
}

// An SD card comes first by name and the eMMC's own boot area reads MMC too, and neither is the eMMC.
func TestFlashIsTheMMCAndNotACardOrABootArea(t *testing.T) {
	r := fakeSys(t, map[string]string{
		"sys/block/mmcblk0/device/type":      "SD\n",
		"sys/block/mmcblk1boot0/device/type": "MMC\n",
		"sys/block/mmcblk1rpmb/device/type":  "MMC\n",
		"sys/block/mmcblk1/device/type":      "MMC\n",
	})
	if got := r.Flash(); got != "mmcblk1" {
		t.Errorf("Flash() = %q, want mmcblk1", got)
	}
}

func TestNoFlashWithoutAnMMC(t *testing.T) {
	if got := fakeSys(t, map[string]string{"sys/block/sda/stat": "0\n"}).Flash(); got != "" {
		t.Errorf("Flash() = %q, want none", got)
	}
}

// The values the devices in #771 printed, from the 6.18 kernel with 0x and the older ones without.
func TestFlashReadingsAsTheKernelsPrintThem(t *testing.T) {
	resetFlashTrim(t)
	r := fakeSys(t, map[string]string{
		"sys/block/mmcblk0/device/type":         "MMC\n",
		"sys/block/mmcblk0/device/life_time":    "0x03 0x05\n",
		"sys/block/mmcblk0/device/pre_eol_info": "01\n",
		"sys/block/mmcblk0/stat":                "   12345     6789   987654    43210    22000     5000  46923776   123456        0    54321   166666\n",
	})
	dev := r.Flash()
	if got := r.FlashLifeUsed(dev); got != known(50) {
		t.Errorf("life used = %+v, want 50 (the more worn of the two)", got)
	}
	if got := r.FlashSpareBlocks(dev); got != 1 {
		t.Errorf("spare blocks = %d, want 1", got)
	}
	if got := r.FlashWritten(dev); got != known(46923776*512) {
		t.Errorf("written = %+v, want %v bytes", got, 46923776.0*512)
	}
}

func TestFlashLifeUsed(t *testing.T) {
	for body, want := range map[string]Reading{
		"0x01 0x01": known(10),
		"0x0B 0x02": known(110),
		"0x00 0x00": {}, // older than eMMC 5.0: no estimate
		"0x0C 0x01": {}, // undefined
		"0x01":      {},
		"":          {},
		"junk 0x01": {},
	} {
		r := fakeSys(t, map[string]string{"sys/block/mmcblk0/device/life_time": body + "\n"})
		if got := r.FlashLifeUsed("mmcblk0"); got != want {
			t.Errorf("life_time %q = %+v, want %+v", body, got, want)
		}
	}
}

func TestFlashSpareBlocks(t *testing.T) {
	for body, want := range map[string]int{
		"0x01": 1, "02": 2, "0x03": 3, "0x00": 0, "0x04": 0, "": 0,
	} {
		r := fakeSys(t, map[string]string{"sys/block/mmcblk0/device/pre_eol_info": body + "\n"})
		if got := r.FlashSpareBlocks("mmcblk0"); got != want {
			t.Errorf("pre_eol_info %q = %d, want %d", body, got, want)
		}
	}
}

// A device without the files, or without an eMMC found, has no readings and does not fail.
func TestFlashReadingsWithNothingToRead(t *testing.T) {
	r := fakeSys(t, map[string]string{"sys/block/mmcblk0/device/type": "MMC\n"})
	for _, dev := range []string{"mmcblk0", ""} {
		if got := r.FlashLifeUsed(dev); got.Known {
			t.Errorf("%q: life used = %+v, want none", dev, got)
		}
		if got := r.FlashSpareBlocks(dev); got != 0 {
			t.Errorf("%q: spare blocks = %d, want none", dev, got)
		}
		if got := r.FlashWritten(dev); got.Known {
			t.Errorf("%q: written = %+v, want none", dev, got)
		}
	}
	short := fakeSys(t, map[string]string{"sys/block/mmcblk0/stat": "1 2 3\n"})
	if got := short.FlashWritten("mmcblk0"); got.Known {
		t.Errorf("short stat: written = %+v, want none", got)
	}
}

// resetFlashTrim clears the process-wide trim offset, floor and state file for a test and restores
// them after.
func resetFlashTrim(t *testing.T) {
	t.Helper()
	flashTrimMu.Lock()
	oldLoaded, oldTrimming := flashTrimLoaded, flashTrimming
	oldTrimmed := flashTrimmed
	oldFloor := flashFloor
	oldPath := flashTrimPath
	oldBootID := flashBootIDPath
	flashTrimLoaded, flashTrimming = false, 0
	flashTrimmed = 0
	flashFloor = map[string]uint64{}
	flashTrimPath = filepath.Join(t.TempDir(), "flash-trimmed")
	flashTrimMu.Unlock()
	t.Cleanup(func() {
		flashTrimMu.Lock()
		flashTrimLoaded, flashTrimming = oldLoaded, oldTrimming
		flashTrimmed = oldTrimmed
		flashFloor = oldFloor
		flashTrimPath = oldPath
		flashBootIDPath = oldBootID
		flashTrimMu.Unlock()
	})
}

func recordFlashTrim(t *testing.T, bytes uint64) {
	t.Helper()
	if _, err := WithFlashTrim(func() (uint64, error) { return bytes, nil }); err != nil {
		t.Fatal(err)
	}
}

func statLine(fields int, sectors uint64) string {
	switch fields {
	case 11:
		return fmt.Sprintf("1 0 2 3 4 0 %d 5 0 6 7\n", sectors)
	case 15:
		return fmt.Sprintf("1 0 2 3 4 0 %d 5 0 6 7 8 9 10 11\n", sectors)
	case 17:
		return fmt.Sprintf("1 0 2 3 4 0 %d 5 0 6 7 8 9 10 11 12 13\n", sectors)
	default:
		panic(fmt.Sprintf("unexpected field count %d", fields))
	}
}

// On pre-4.18 kernels (11 stat fields) discarded sectors are added to field 7 and must be
// subtracted; on 4.18+ (15 or 17 fields) discards have their own columns and nothing is subtracted.
func TestFlashWrittenSubtractsTrimOnlyBefore418(t *testing.T) {
	resetFlashTrim(t)

	// Exact figures measured on a Show 5 (kernel 4.9): a 3,100,348,416-byte trim added 6,055,368 sectors.
	const (
		beforeSectors uint64 = 10_000_000
		trimBytes     uint64 = 3_100_348_416
		trimSectors   uint64 = 6_055_368
	)

	r11 := fakeSys(t, map[string]string{"sys/block/mmcblk0/stat": statLine(11, beforeSectors)})
	if got := r11.FlashWritten("mmcblk0"); got != known(float64(beforeSectors*512)) {
		t.Fatalf("11-field before trim = %+v, want %v", got, float64(beforeSectors*512))
	}

	recordFlashTrim(t, trimBytes)
	if err := os.WriteFile(filepath.Join(r11.Root, "sys/block/mmcblk0/stat"), []byte(statLine(11, beforeSectors+trimSectors)), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := r11.FlashWritten("mmcblk0"); got != known(float64(beforeSectors*512)) {
		t.Errorf("11-field after trim = %+v, want %v (discards subtracted)", got, float64(beforeSectors*512))
	}

	// 15-field (4.18+) and 17-field (5.5+) kernels count discards separately, so field 7 is untouched.
	for _, n := range []int{15, 17} {
		r := fakeSys(t, map[string]string{"sys/block/mmcblk0/stat": statLine(n, beforeSectors)})
		if got := r.FlashWritten("mmcblk0"); got != known(float64(beforeSectors*512)) {
			t.Errorf("%d-field with trim recorded = %+v, want %v (nothing subtracted)", n, got, float64(beforeSectors*512))
		}
	}
}

// Subtracting trimmed bytes must never produce a negative value or let the reported total go
// backwards on a total_increasing sensor.
func TestFlashWrittenNeverNegativeOrDecreasing(t *testing.T) {
	resetFlashTrim(t)

	// Trimmed bytes larger than field 7 before any reading was taken clamps at zero.
	recordFlashTrim(t, 10*1024*1024)
	rSmall := fakeSys(t, map[string]string{"sys/block/mmcblk0/stat": statLine(11, 2048)}) // 1 MiB
	if got := rSmall.FlashWritten("mmcblk0"); got != known(0) {
		t.Errorf("trimmed > raw = %+v, want 0", got)
	}

	// If a trim reports more bytes than the kernel added to field 7, the reading holds steady at the
	// previous value and resumes rising once real writes catch up.
	resetFlashTrim(t)
	r := fakeSys(t, map[string]string{"sys/block/mmcblk0/stat": statLine(11, 4096)}) // 2 MiB
	if got := r.FlashWritten("mmcblk0"); got != known(2<<20) {
		t.Fatalf("before trim = %+v, want 2 MiB", got)
	}
	recordFlashTrim(t, 5<<20)
	// Field 7 only rose by 4 MiB (to 6 MiB), so raw - trimmed is 1 MiB < 2 MiB.
	if err := os.WriteFile(filepath.Join(r.Root, "sys/block/mmcblk0/stat"), []byte(statLine(11, 12288)), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := r.FlashWritten("mmcblk0"); got != known(2<<20) {
		t.Errorf("after over-subtracted trim = %+v, want held at 2 MiB", got)
	}
	// Another 2 MiB of real writes brings field 7 to 8 MiB (raw - trimmed = 3 MiB > 2 MiB).
	if err := os.WriteFile(filepath.Join(r.Root, "sys/block/mmcblk0/stat"), []byte(statLine(11, 16384)), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := r.FlashWritten("mmcblk0"); got != known(3<<20) {
		t.Errorf("after writes catch up = %+v, want 3 MiB", got)
	}
}

// WithFlashTrim records trimmed bytes only when the trim succeeds.
func TestWithFlashTrim(t *testing.T) {
	resetFlashTrim(t)

	if _, err := WithFlashTrim(func() (uint64, error) { return 4 << 20, errors.New("unsupported") }); err == nil {
		t.Fatal("failed trim returned nil error")
	}
	r := fakeSys(t, map[string]string{"sys/block/mmcblk0/stat": statLine(11, 16384)}) // 8 MiB
	if got := r.FlashWritten("mmcblk0"); got != known(8<<20) {
		t.Errorf("after failed trim = %+v, want 8 MiB (nothing subtracted)", got)
	}

	n, err := WithFlashTrim(func() (uint64, error) { return 4 << 20, nil })
	if err != nil || n != 4<<20 {
		t.Fatalf("WithFlashTrim = %d, %v; want 4 MiB, nil", n, err)
	}
	if err := os.WriteFile(filepath.Join(r.Root, "sys/block/mmcblk0/stat"), []byte(statLine(11, 24576)), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := r.FlashWritten("mmcblk0"); got != known(8<<20) {
		t.Errorf("after succeeded trim = %+v, want 8 MiB", got)
	}
}

// Trimmed bytes survive a daemon restart within the same boot (so FlashWritten does not jump by
// gigabytes), accumulate across subsequent trims, and are ignored when the boot ID changes.
func TestFlashTrimPersistsAcrossRestartsAndIgnoresOtherBoots(t *testing.T) {
	resetFlashTrim(t)

	bootFile := filepath.Join(t.TempDir(), "boot_id")
	if err := os.WriteFile(bootFile, []byte("boot-1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	flashTrimMu.Lock()
	flashBootIDPath = bootFile
	flashTrimMu.Unlock()

	clearRAM := func() {
		flashTrimMu.Lock()
		flashTrimLoaded, flashTrimming = false, 0
		flashTrimmed = 0
		flashFloor = map[string]uint64{}
		flashTrimMu.Unlock()
	}

	recordFlashTrim(t, 4<<20)

	// Daemon restarts without a reboot: FlashWritten lazily reloads the saved offset.
	clearRAM()
	r := fakeSys(t, map[string]string{"sys/block/mmcblk0/stat": statLine(11, 24576)}) // 12 MiB raw (8 MiB real + 4 MiB trimmed)
	if got := r.FlashWritten("mmcblk0"); got != known(8<<20) {
		t.Fatalf("after restart = %+v, want 8 MiB (4 MiB offset reloaded)", got)
	}

	// Daemon restarts again and trims before any FlashWritten read: the second trim adds to the first.
	clearRAM()
	recordFlashTrim(t, 2<<20)
	if err := os.WriteFile(filepath.Join(r.Root, "sys/block/mmcblk0/stat"), []byte(statLine(11, 28672)), 0o644); err != nil { // 14 MiB raw
		t.Fatal(err)
	}
	if got := r.FlashWritten("mmcblk0"); got != known(8<<20) {
		t.Fatalf("after second trim following restart = %+v, want 8 MiB (6 MiB total offset)", got)
	}

	// Different boot ID: the file from the previous boot is ignored.
	if err := os.WriteFile(bootFile, []byte("boot-2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	clearRAM()
	if got := r.FlashWritten("mmcblk0"); got != known(14<<20) {
		t.Errorf("after boot ID changed = %+v, want 14 MiB (stale file ignored)", got)
	}
}

// A reading taken while a trim runs neither waits for it nor counts the sectors it discards: it is
// the last reading, until the trim's bytes are in the offset.
func TestFlashWrittenDuringATrim(t *testing.T) {
	resetFlashTrim(t)
	const before, trimSectors uint64 = 1_000_000, 200_000
	r := fakeSys(t, map[string]string{"sys/block/mmcblk0/stat": statLine(11, before)})
	if got := r.FlashWritten("mmcblk0"); got != known(float64(before*512)) {
		t.Fatalf("before the trim = %+v", got)
	}
	stat := filepath.Join(r.Root, "sys/block/mmcblk0/stat")
	_, err := WithFlashTrim(func() (uint64, error) {
		// The kernel has counted the discards; the offset does not have them yet.
		if err := os.WriteFile(stat, []byte(statLine(11, before+trimSectors)), 0o644); err != nil {
			return 0, err
		}
		done := make(chan Reading, 1)
		go func() { done <- r.FlashWritten("mmcblk0") }()
		select {
		case got := <-done:
			if got != known(float64(before*512)) {
				t.Errorf("during the trim = %+v, want the last reading %v", got, float64(before*512))
			}
		case <-time.After(5 * time.Second):
			t.Error("a reading during the trim waited for it")
		}
		return trimSectors * 512, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := r.FlashWritten("mmcblk0"); got != known(float64(before*512)) {
		t.Errorf("after the trim = %+v, want %v", got, float64(before*512))
	}
}
