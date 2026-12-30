package setup

import (
	"fmt"
	"log/slog"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
)

// procs tells the Go runtime how many processors there really are. The kernel hotplugs them, so the
// number online when the runtime started is whatever the governor happened to be running, and
// GOMAXPROCS is only read once.
func procs() error {
	have := Present()
	if have <= runtime.GOMAXPROCS(0) {
		return nil
	}

	was := runtime.GOMAXPROCS(have)
	slog.Info("processors", "was", was, "now", have, "online", runtime.NumCPU())
	return nil
}

// hps is MediaTek's hotplug governor. A mainline kernel (athena on TECHO5's own kernel) has none, and
// keeps every core online, so there is nothing to hold.
const hps = "/proc/hps"

// cores is the floor the governor is held to: the configured minimum, or every core while anything
// holds them (HoldAll). One floor, so the display giving its cores back does not take them from the
// camera stream.
var cores struct {
	mu      sync.Mutex
	base    int
	holders map[string]bool
}

// MinCores holds at least n cores online, more while something holds them all.
func MinCores(n int) error {
	if n < 1 || n > Present() {
		return fmt.Errorf("setup: %d cores is outside 1..%d", n, Present())
	}
	cores.mu.Lock()
	defer cores.mu.Unlock()
	cores.base = n
	return applyCores()
}

// HoldAll holds every core online for who while on, as long as something does: the display while a
// finger moves, the camera stream while it encodes. The governor wakes a parked core only once the
// others have been busy a while, and a picture that waits for it is late.
func HoldAll(who string, on bool) error {
	cores.mu.Lock()
	defer cores.mu.Unlock()
	if cores.holders == nil {
		cores.holders = map[string]bool{}
	}
	if cores.holders[who] == on {
		return nil
	}
	if on {
		cores.holders[who] = true
	} else {
		delete(cores.holders, who)
	}
	return applyCores()
}

// applyCores writes the floor; cores.mu is held.
func applyCores() error {
	n := cores.base
	if len(cores.holders) > 0 {
		n = Present()
	}
	if n < 1 {
		return nil // no minimum restored yet, and nothing holds them
	}
	if _, err := os.Stat(hps); os.IsNotExist(err) {
		return nil
	}
	return os.WriteFile(hps+"/num_base_perf_serv", []byte(strconv.Itoa(n)), 0o644)
}

// Present counts what /sys says exists, online or not. The format is a list of numbers and ranges.
func Present() int {
	data, err := os.ReadFile("/sys/devices/system/cpu/present")
	if err != nil {
		return 0
	}

	n := 0
	for part := range strings.SplitSeq(strings.TrimSpace(string(data)), ",") {
		lo, hi, ranged := strings.Cut(part, "-")
		first, err := strconv.Atoi(lo)
		if err != nil {
			return 0
		}
		if !ranged {
			n++
			continue
		}
		last, err := strconv.Atoi(hi)
		if err != nil {
			return 0
		}
		n += last - first + 1
	}
	return n
}
