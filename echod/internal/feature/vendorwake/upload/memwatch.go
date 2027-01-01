package upload

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The extractor child's memory is watched from echod while it runs. Where a
// memory cgroup is mounted the kernel caps the child at the budget's
// ChildMemoryBytes. Where none is (the 4.9 Shows), only RLIMIT_AS stands in,
// and that caps address space, three times the budget (sandbox
// ExtractAddressSpaceFactor), not memory in use. Go's own limit inside the child
// (3/4 of the budget) is soft. And CheckResources looks at free memory once,
// before the job. So while the child runs, echod reads its resident size and
// the unit's MemAvailable once a second, and ends the job (the child killed,
// nothing kept, ErrLowResources, the page's "not enough free memory") when:
//
//   - the child's resident size passes the budget's ChildMemoryBytes, the cap a
//     memory cgroup would have put on it; or
//   - MemAvailable falls under memWatchFloorBytes. A job starts only with
//     MinFreeBytes available: staging + cache + the child's cap + 64 MiB of
//     headroom. The staging files, the cache and the child growing to its cap
//     can take all of that but the headroom. Falling under half the headroom
//     means memory went beyond what the job planned for, so it stops before the
//     kernel has to kill something to free memory.
//
// It is best effort where no memory cgroup is in use: a spike between two
// readings a second apart can come before the next one. The watch runs
// alongside the job on its own goroutine and ends with it. It does two small
// /proc reads a second. With a memory cgroup it changes
// nothing in practice: the kernel's cap is the same number.

const (
	memWatchFloorBytes = resourceHeadroomBytes / 2
	memWatchInterval   = time.Second
)

// Package hooks overridden in tests.
var (
	memWatchEvery      = memWatchInterval
	readChildRSS       = readProcRSS
	readAvailDuringJob = readProcMemAvailable
)

// memWatch watches one extractor child until stop is called or it trips.
type memWatch struct {
	mu   sync.Mutex
	err  error
	stop func()
}

// startMemWatch polls the child pid's resident size and MemAvailable every
// memWatchEvery until ctx ends or stop is called. On a trip it records an
// ErrLowResources error and calls onTrip (which kills the child) once.
func startMemWatch(ctx context.Context, pid int, childCap int64, onTrip func()) *memWatch {
	w := &memWatch{}
	wctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(memWatchEvery)
		defer t.Stop()
		for {
			select {
			case <-wctx.Done():
				return
			case <-t.C:
			}
			if err := checkJobMemory(pid, childCap); err != nil {
				w.mu.Lock()
				w.err = err
				w.mu.Unlock()
				if onTrip != nil {
					onTrip()
				}
				return
			}
		}
	}()
	var once sync.Once
	w.stop = func() {
		once.Do(func() {
			cancel()
			<-done
		})
	}
	return w
}

// Stop ends the watch and waits for its goroutine.
func (w *memWatch) Stop() {
	if w != nil && w.stop != nil {
		w.stop()
	}
}

// Err is the reason the watch ended the job, or nil.
func (w *memWatch) Err() error {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.err
}

// checkJobMemory returns an ErrLowResources error when the child is over its cap
// or the unit is under the floor. A reading that can't be taken (the child just
// exited, /proc not there) is skipped, not treated as a trip.
func checkJobMemory(pid int, childCap int64) error {
	if pid > 0 && childCap > 0 {
		if rss, ok := readChildRSS(pid); ok && rss > uint64(childCap) {
			return fmt.Errorf("%w: the extractor used %d MiB of memory, over its %d MiB cap",
				ErrLowResources, rss>>20, childCap>>20)
		}
	}
	if avail, ok := readAvailDuringJob(); ok && avail < uint64(memWatchFloorBytes) {
		return fmt.Errorf("%w: only %d MiB of memory left while reading the file, under %d MiB",
			ErrLowResources, avail>>20, memWatchFloorBytes>>20)
	}
	return nil
}

func readProcRSS(pid int) (uint64, bool) {
	f, err := os.Open("/proc/" + strconv.Itoa(pid) + "/status")
	if err != nil {
		return 0, false
	}
	defer f.Close()
	return parseVmRSS(f)
}

// parseVmRSS reads the VmRSS line of a /proc/<pid>/status in bytes.
func parseVmRSS(r io.Reader) (uint64, bool) {
	sc := bufio.NewScanner(io.LimitReader(r, 16<<10))
	for lines := 0; lines < 128 && sc.Scan(); lines++ {
		if rest, ok := strings.CutPrefix(sc.Text(), "VmRSS:"); ok {
			return parseMemInfoKB(rest)
		}
	}
	return 0, false
}
