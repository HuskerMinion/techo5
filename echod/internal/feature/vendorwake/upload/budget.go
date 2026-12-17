package upload

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/extractproto"
	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/rangefeed"
	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/sandbox"
)

const (
	// smallRAMThreshold separates 512 MiB Echo Dots from >=1 GiB units.
	smallRAMThreshold uint64 = 1 << 30 // 1 GiB

	// Small-RAM (<1 GiB total RAM) job budgets.
	smallCacheBytes           int64 = 16 << 20  // 16 MiB
	smallMaxOutstanding             = 4         // 4 concurrent range requests
	smallMaxRangeRequestBytes       = 1 << 20   // 1 MiB per range request
	smallChildMemoryBytes     int64 = 192 << 20 // 192 MiB child memory cap (see ChildMemoryBytes)

	// Minimum headroom above staged tmpfs files, block cache, and child memory
	// cap required in MemAvailable when a job starts (and above staged tmpfs
	// files in the staging filesystem, typically /run tmpfs). While the job runs,
	// it is ended if MemAvailable falls under half of this (memwatch.go).
	resourceHeadroomBytes int64 = 64 << 20
)

// ErrLowResources is returned when the device does not have enough available
// memory or staging filesystem free space to run an adoption job safely.
var ErrLowResources = errors.New("upload: insufficient free memory or staging space")

// MemoryBudget holds the per-job memory and range-channel limits selected for
// the device's total RAM.
type MemoryBudget struct {
	CacheBytes           int64
	MaxOutstanding       int
	MaxRangeRequestBytes int
	// ChildMemoryBytes is the extractor child's memory cap: enforced by a memory
	// cgroup where one is mounted, else by echod ending the job when the child's
	// resident size passes it (memwatch.go). RLIMIT_AS, the fallback in the child,
	// caps only address space (sandbox.ExtractAddressSpaceFactor times this).
	ChildMemoryBytes    int64
	MinFreeBytes        int64 // required MemAvailable at the start: staging (tmpfs) + cache + child cap + headroom
	MinStagingFreeBytes int64 // required free space on stagingRoot: staging cap + headroom
}

// Package hooks overridden in tests.
var (
	readMemInfo    = readProcMemInfo
	statfsFreeFunc = statfsFreeBytes
)

// BudgetForRAM returns the per-job memory budget for a device with totalBytes
// of physical RAM and availBytes of available RAM.
//
// Units with under 1 GiB total RAM (such as 512 MiB Echo Dots), or when total
// RAM is unknown (0), use the conservative small-RAM budget: 16 MiB cache, at
// most 4 x 1 MiB in-flight range requests, and a 192 MiB child memory cap.
// Larger units keep the default budgets. MinFreeBytes includes ChildMemoryBytes
// alongside the unreclaimable tmpfs staging cap, block cache, and headroom; it is
// checked once, when the job starts (CheckResources), and memwatch.go keeps the
// child to its cap and the unit above half the headroom while the job runs.
func BudgetForRAM(totalBytes, availBytes uint64) MemoryBudget {
	stagingFree := extractproto.MaxTotalBytes + resourceHeadroomBytes
	if totalBytes == 0 || totalBytes < smallRAMThreshold {
		return MemoryBudget{
			CacheBytes:           smallCacheBytes,
			MaxOutstanding:       smallMaxOutstanding,
			MaxRangeRequestBytes: smallMaxRangeRequestBytes,
			ChildMemoryBytes:     smallChildMemoryBytes,
			MinFreeBytes:         extractproto.MaxTotalBytes + smallCacheBytes + smallChildMemoryBytes + resourceHeadroomBytes,
			MinStagingFreeBytes:  stagingFree,
		}
	}
	cacheBytes := rangefeed.DefaultCacheLow
	if availBytes >= uint64(rangefeed.LowMemoryThreshold) {
		cacheBytes = rangefeed.DefaultCacheHigh
	}
	childMem := int64(sandbox.ExtractMemoryLimitBytes)
	return MemoryBudget{
		CacheBytes:           cacheBytes,
		MaxOutstanding:       extractproto.MaxOutstanding,
		MaxRangeRequestBytes: extractproto.MaxRangeRequestBytes,
		ChildMemoryBytes:     childMem,
		MinFreeBytes:         extractproto.MaxTotalBytes + cacheBytes + childMem + resourceHeadroomBytes,
		MinStagingFreeBytes:  stagingFree,
	}
}

// DeviceBudget selects the memory budget for the running unit from /proc/meminfo.
func DeviceBudget() MemoryBudget {
	total, avail, ok := readMemInfo()
	if !ok {
		return BudgetForRAM(0, 0)
	}
	return BudgetForRAM(total, avail)
}

// SourceOptions returns rangefeed.Options sized to this unit's memory budget.
func SourceOptions() rangefeed.Options {
	b := DeviceBudget()
	return rangefeed.Options{
		CacheBytes:  b.CacheBytes,
		MaxCoalesce: int64(b.MaxRangeRequestBytes),
	}
}

// CheckResources refuses to start an adoption job when available RAM is below
// b.MinFreeBytes (staging tmpfs + cache + child cap + headroom), when
// /proc/meminfo cannot be read, or when free space on the filesystem backing
// stagingRoot is below b.MinStagingFreeBytes (staging cap + headroom).
func CheckResources(stagingRoot string, b MemoryBudget) error {
	if b.MinFreeBytes < 0 || b.MinStagingFreeBytes < 0 {
		return fmt.Errorf("%w: negative resource budget (min_free=%d, min_staging_free=%d)",
			ErrLowResources, b.MinFreeBytes, b.MinStagingFreeBytes)
	}
	if b.MinFreeBytes == 0 && b.MinStagingFreeBytes == 0 {
		return nil
	}

	if b.MinFreeBytes > 0 {
		needRAM := uint64(b.MinFreeBytes)
		_, avail, ok := readMemInfo()
		if !ok {
			return fmt.Errorf("%w: unable to read /proc/meminfo", ErrLowResources)
		}
		if avail < needRAM {
			return fmt.Errorf("%w: only %d MiB RAM available, need %d MiB",
				ErrLowResources, avail/(1<<20), needRAM/(1<<20))
		}
	}

	stagingNeed := b.MinStagingFreeBytes
	if stagingNeed == 0 {
		stagingNeed = b.MinFreeBytes
	}
	if stagingNeed > 0 {
		needFS := uint64(stagingNeed)
		checkPath, freeBytes, err := statfsFreeFunc(stagingRoot)
		if err != nil {
			return fmt.Errorf("upload: check free space for %s: %w", stagingRoot, err)
		}
		if freeBytes < needFS {
			return fmt.Errorf("%w: only %d MiB free in %s, need %d MiB",
				ErrLowResources, freeBytes/(1<<20), checkPath, needFS/(1<<20))
		}
	}
	return nil
}

func readProcMemInfo() (totalBytes, availBytes uint64, ok bool) {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0, 0, false
	}
	defer f.Close()
	return parseProcMemInfo(f)
}

func parseProcMemInfo(r io.Reader) (totalBytes, availBytes uint64, ok bool) {
	totalBytes, availBytes, hasTotal, hasAvail := parseMemInfoFields(r)
	if !hasTotal && !hasAvail {
		return 0, 0, false
	}
	return totalBytes, availBytes, true
}

// readProcMemAvailable is MemAvailable (or MemFree where the kernel has no
// MemAvailable) alone, for the watch during a job: a meminfo that says neither
// is no reading at all, never an available of zero.
func readProcMemAvailable() (uint64, bool) {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0, false
	}
	defer f.Close()
	return parseProcMemAvailable(f)
}

func parseProcMemAvailable(r io.Reader) (uint64, bool) {
	_, availBytes, _, hasAvail := parseMemInfoFields(r)
	return availBytes, hasAvail
}

// parseMemInfoFields reads MemTotal and MemAvailable from /proc/meminfo, with
// MemFree standing in for MemAvailable on kernels without it, and says which
// of the two it found.
func parseMemInfoFields(r io.Reader) (totalBytes, availBytes uint64, hasTotal, hasAvail bool) {
	var (
		memFree uint64
		hasFree bool
	)
	sc := bufio.NewScanner(io.LimitReader(r, 64<<10))
	for lines := 0; lines < 256 && sc.Scan(); lines++ {
		line := sc.Text()
		if rest, matched := strings.CutPrefix(line, "MemTotal:"); matched {
			if n, valid := parseMemInfoKB(rest); valid {
				totalBytes, hasTotal = n, true
			}
		} else if rest, matched := strings.CutPrefix(line, "MemAvailable:"); matched {
			if n, valid := parseMemInfoKB(rest); valid {
				availBytes, hasAvail = n, true
			}
		} else if rest, matched := strings.CutPrefix(line, "MemFree:"); matched {
			if n, valid := parseMemInfoKB(rest); valid {
				memFree, hasFree = n, true
			}
		}
		if hasTotal && hasAvail {
			break
		}
	}
	if !hasAvail && hasFree {
		availBytes, hasAvail = memFree, true
	}
	return totalBytes, availBytes, hasTotal, hasAvail
}

func parseMemInfoKB(s string) (uint64, bool) {
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return 0, false
	}
	kb, err := strconv.ParseUint(fields[0], 10, 64)
	if err != nil {
		return 0, false
	}
	return kb * 1024, true
}

func statfsFreeBytes(path string) (string, uint64, error) {
	cur := filepath.Clean(path)
	for {
		var st syscall.Statfs_t
		err := syscall.Statfs(cur, &st)
		if err == nil {
			return cur, uint64(st.Bavail) * uint64(st.Bsize), nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return cur, 0, err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return cur, 0, err
		}
		cur = parent
	}
}
