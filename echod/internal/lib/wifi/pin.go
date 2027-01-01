package wifi

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Some Wi-Fi drivers pick the access point themselves, whichever one the supplicant chose. The Echo 2nd
// gen's goes to the strongest every time, also when that one never answers: it was seen asking one 58
// times in a row, with another of the same network answering at once. Neither a new supplicant nor
// turning the radio off and on changes its mind. It does keep to an access point the network is pinned to.
//
// The pin is the supplicant's alone (set_network bssid): nothing is saved, and a new supplicant has none.
// A network the configuration file itself keeps to one access point is left as it is.

// ourPin is the network pinned here and the access point it is pinned to, empty without one.
var ourPin struct {
	sync.Mutex
	network, bssid string
}

// AP is an access point a pin was put on, as it may be said: without its address.
type AP struct {
	Freq, Signal int
}

// ErrNoOther is PinNext with no access point left to try.
var ErrNoOther = errors.New("wifi: no other access point to try")

// heardAP is one access point of a saved network in the supplicant's last scan.
type heardAP struct {
	AP
	bssid, network string
}

// PinNext pins its network to the next access point heard that is not in tried, adds that to tried, and
// asks the supplicant to join it. first, the one last joined, goes ahead of the others, which go by
// signal. It returns ErrNoOther when there is none left, and ErrHeld as Rejoin does.
func PinNext(ctx context.Context, first string, tried map[string]bool) (AP, error) {
	b, err := beginBringBack("pin")
	if err != nil {
		return AP{}, err
	}
	defer b.end()

	nets, err := cli(ctx, "list_networks")
	if err != nil {
		return AP{}, err
	}
	scan, err := cli(ctx, "scan_results")
	if err != nil {
		return AP{}, err
	}
	heard := heardAPs(nets, scan, first)
	i := slices.IndexFunc(heard, func(a heardAP) bool { return !tried[a.bssid] })
	if i < 0 {
		return AP{}, ErrNoOther
	}
	ap := heard[i]
	ourPin.Lock()
	defer ourPin.Unlock()
	if b.gaveWay() {
		return AP{}, errGaveWay
	}
	tried[ap.bssid] = true
	releasePinLocked(ctx)
	if ourPin.network != "" && ourPin.network != ap.network {
		return AP{}, errors.New("wifi: the last network is still kept to one access point")
	}
	if _, err := cli(ctx, "set_network", ap.network, "bssid", ap.bssid); err != nil {
		return AP{}, err
	}
	ourPin.network, ourPin.bssid = ap.network, ap.bssid
	// The supplicant blames the one it chose for what the driver's choice did, and shuns it for a while.
	_, _ = cli(ctx, "bssid_ignore", "clear")
	if err := reassociate(ctx); err != nil {
		// With a time of its own: ctx may be what ended.
		undo, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		releasePinLocked(undo)
		return AP{}, err
	}
	return ap.AP, nil
}

// Unpin lets the network pinned here use any access point again, and asks the supplicant to join.
func Unpin(ctx context.Context) error {
	b, err := beginBringBack("unpin")
	if err != nil {
		return err
	}
	defer b.end()
	return Reassociate(ctx)
}

// releasePin takes the pin off again, if it is still there: a new supplicant has none, and may have given
// the network's number to another.
func releasePin(ctx context.Context) {
	ourPin.Lock()
	defer ourPin.Unlock()
	releasePinLocked(ctx)
}

func releasePinLocked(ctx context.Context) {
	if ourPin.network == "" {
		return
	}
	nets, err := cli(ctx, "list_networks")
	if err != nil {
		return // no supplicant, so no pin; or one that is busy, and this is asked again
	}
	for _, f := range table(nets, 3) {
		if f[0] != ourPin.network || strings.ToLower(f[2]) != ourPin.bssid {
			continue
		}
		if _, err := cli(ctx, "set_network", f[0], "bssid", "any"); err != nil {
			slog.Warn("wifi: letting the network use any access point again failed", "err", err)
			return
		}
	}
	ourPin.network, ourPin.bssid = "", ""
}

// heardAPs is the access points in scan_results of the saved networks heard on more than one: a network with
// one alone has nothing else to try. first is ahead, then they go by network, the supplicant's order of
// preference (conf), and by signal within one.
func heardAPs(nets, scan, first string) []heardAP {
	ids := map[string]string{}
	for _, f := range table(nets, 3) {
		if len(f) > 3 && strings.Contains(f[3], "[DISABLED]") {
			continue
		}
		if f[2] != "any" && !isOurPin(f[0], f[2]) {
			continue // kept to one by the configuration file
		}
		if name := decodeName(f[1]); name != "" && ids[name] == "" {
			ids[name] = f[0]
		}
	}
	first = strings.ToLower(first)
	var out []heardAP
	count := map[string]int{}
	for _, f := range table(scan, 5) {
		id, bssid := ids[decodeName(f[4])], strings.ToLower(f[0])
		if id == "" || slices.ContainsFunc(out, func(a heardAP) bool { return a.bssid == bssid }) {
			continue
		}
		freq, err := strconv.Atoi(f[1])
		if err != nil {
			continue
		}
		signal, _ := strconv.Atoi(f[2])
		out = append(out, heardAP{AP{freq, signal}, bssid, id})
		count[id]++
	}
	out = slices.DeleteFunc(out, func(a heardAP) bool { return count[a.network] < 2 })
	number := func(a heardAP) int { n, _ := strconv.Atoi(a.network); return n }
	sort.SliceStable(out, func(i, j int) bool {
		if a, b := out[i].bssid == first, out[j].bssid == first; a != b {
			return a
		}
		if a, b := number(out[i]), number(out[j]); a != b {
			return a < b
		}
		return out[i].Signal > out[j].Signal
	})
	return out
}

// reconfigure has the supplicant read its configuration again, which ends any pin.
func reconfigure(ctx context.Context) error {
	_, err := cli(ctx, "reconfigure")
	if err == nil {
		forgetPin()
	}
	return err
}

// forgetPin is for when the supplicant that had the pin has lost it.
func forgetPin() {
	ourPin.Lock()
	defer ourPin.Unlock()
	ourPin.network, ourPin.bssid = "", ""
}

// Pinned is whether the network is kept to one access point by PinNext now.
func Pinned() bool {
	ourPin.Lock()
	defer ourPin.Unlock()
	return ourPin.network != ""
}

func isOurPin(network, bssid string) bool {
	ourPin.Lock()
	defer ourPin.Unlock()
	return network == ourPin.network && strings.ToLower(bssid) == ourPin.bssid
}

// table is the rows of a wpa_cli table with at least n columns, without its heading.
func table(out string, n int) [][]string {
	var rows [][]string
	for i, line := range strings.Split(out, "\n") {
		if f := strings.Split(strings.TrimRight(line, "\r"), "\t"); i > 0 && len(f) >= n {
			rows = append(rows, f)
		}
	}
	return rows
}
