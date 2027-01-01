package wifi

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
)

// JoinStage is how far a join that failed had come, for words a person can act on (#894).
type JoinStage int

const (
	// JoinUnknown: the supplicant never said anything about the network asked for.
	JoinUnknown JoinStage = iota
	// JoinNoAnswer: it was looked for and asked, and the access point never took the device on.
	JoinNoAnswer
	// JoinDropped: the access point took the device on, and the link went before any key was exchanged.
	JoinDropped
	// JoinKeys: the key exchange started and did not finish, which is what a wrong passphrase looks like
	// and also what a link too weak for it looks like.
	JoinKeys
)

// JoinError is a join that never completed in the time it is given: the network the supplicant was
// told to join, its state at the end, and the furthest state it was seen in on the way.
type JoinError struct {
	SSID    string
	State   string // the supplicant's state when the wait ended
	Reached string // the furthest state seen for this network, empty when none was
	Freq    int    // MHz the link was tried on, or the network was heard on; 0 when neither is known
	Secured bool   // the network was asked for with a passphrase or a sign-in, not open
}

// The text is what it was before the error had a type: the screen and Improv show it as it is.
func (e *JoinError) Error() string {
	return fmt.Sprintf("wifi: could not join %q (%s)", e.SSID, e.State)
}

// Stage is how far the join came.
func (e *JoinError) Stage() JoinStage {
	switch r := stateRank[e.Reached]; {
	case r == stateRank["completed"]:
		// The keys were right and the link came up, then went before the wait ended: not a passphrase.
		return JoinDropped
	case r >= stateRank["4way_handshake"]:
		return JoinKeys
	case r == stateRank["associated"] && e.State != "associated":
		return JoinDropped
	case r == stateRank["associated"]:
		// Taken on and still there when the wait ended: on a network with a passphrase or a sign-in that
		// is the key exchange or the sign-in never finishing, which is what a wrong one looks like; on an
		// open network, which has no keys to wait for, the link never came to anything.
		if e.Secured {
			return JoinKeys
		}
		return JoinDropped
	case r > 0 && r < stateRank["associated"]:
		return JoinNoAnswer
	}
	return JoinUnknown
}

// stateRank orders the supplicant's states by how far along a join they are. A state not here (no
// supplicant, an empty reply) is 0 and is never the furthest.
var stateRank = map[string]int{
	"interface_disabled": 1,
	"inactive":           1,
	"disconnected":       1,
	"scanning":           2,
	"authenticating":     3,
	"associating":        4,
	"associated":         5,
	"4way_handshake":     6,
	"group_handshake":    7,
	"completed":          8,
}

// joinProgress is what the wait in join has seen of the network asked for.
type joinProgress struct {
	ssid    string
	reached string
	freq    int
	secured bool // asked for with a passphrase or a sign-in (JoinError.Secured)
}

// see takes one reading of the supplicant. A reading that names another network is the link being
// left, or gone back to, and says nothing of this one.
func (p *joinProgress) see(st Status) {
	if st.SSID != "" && st.SSID != p.ssid {
		return
	}
	if stateRank[st.State] > stateRank[p.reached] {
		p.reached = st.State
	}
	if st.Freq != 0 {
		p.freq = st.Freq
	}
}

// failed is the join's error, and puts what is known of the failure in the log first: until this,
// a join that failed from the setup page left nothing behind it (#894). It is called before the old
// configuration is put back, so the evidence is of the network that was tried. The passphrase is in
// none of it. ctx may be over already, so the supplicant is asked on a context of its own.
func (p *joinProgress) failed(st Status, cause error) *JoinError {
	ctx := context.Background()
	e := &JoinError{SSID: p.ssid, State: st.State, Reached: p.reached, Freq: p.freq, Secured: p.secured}
	var heard []int
	if out, err := cli(ctx, "scan_results"); err == nil {
		heard = heardOn(out, p.ssid)
	}
	if e.Freq == 0 && len(heard) > 0 {
		e.Freq = heard[0]
	}
	args := []any{"ssid", p.ssid, "state", st.State, "reached", p.reached,
		"freq", e.Freq, "band", Band(e.Freq), "heard_on", mhz(heard), "evidence", strings.Join(Evidence(ctx), "; ")}
	if cause != nil {
		args = append(args, "err", cause)
	}
	slog.Warn("wifi: the join did not complete, going back to the configuration before it", args...)
	return e
}

// heardOn is the frequencies a network name is heard on in wpa_cli scan_results, strongest first:
// a tab separated table of bssid, frequency, signal, flags, ssid.
func heardOn(scan, ssid string) []int {
	type bss struct{ freq, signal int }
	var all []bss
	for i, line := range strings.Split(scan, "\n") {
		f := strings.Split(strings.TrimRight(line, "\r"), "\t")
		if i == 0 || len(f) < 5 || decodeName(f[4]) != ssid {
			continue
		}
		freq, err := strconv.Atoi(f[1])
		if err != nil || freq == 0 {
			continue
		}
		sig, _ := strconv.Atoi(f[2])
		all = append(all, bss{freq, sig})
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].signal > all[j].signal })
	var out []int
	seen := map[int]bool{}
	for _, b := range all {
		if !seen[b.freq] {
			seen[b.freq] = true
			out = append(out, b.freq)
		}
	}
	return out
}

func mhz(freqs []int) string {
	s := make([]string, len(freqs))
	for i, f := range freqs {
		s[i] = strconv.Itoa(f)
	}
	return strings.Join(s, " ")
}

// Band is the band a frequency in MHz is in, as it is said: "2.4 GHz", "5 GHz", "6 GHz"; empty for
// one that is not known.
func Band(freq int) string {
	switch {
	case freq >= 2400 && freq < 2500:
		return "2.4 GHz"
	case freq >= 4900 && freq < 5925:
		return "5 GHz"
	case freq >= 5925 && freq <= 7125:
		return "6 GHz"
	}
	return ""
}
