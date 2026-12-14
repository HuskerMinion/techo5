package phone

import (
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
)

// Each end of an intercom call tells the other when its own microphones heard a wake word (#948). The
// gate that keeps the far end's word out of a turn here (FarEndBlocks) cannot tell a voice in this room
// from the far end's speaker while the echo canceller has not converged, as in two noisy rooms. The first
// end to hear a word is the room it was said in: the word reaches the other end's speaker a network trip,
// a jitter buffer and a speaker buffer later, while the report crosses the LAN in milliseconds. So a word
// heard here with no report from the far end just before it is this room's, and a report that comes after
// it is the far end hearing our word through its speaker, not counted.
//
// Two more message types ride the call's existing control channel. Both are handled inside the link's
// reader and never reach whoever waits on the call, so an older device, which files an unknown type with
// the rest and never reads it once the call is up, ignores them:
//
//	msgCaps 'C' [version][words]: sent by each end as the call is answered, and again when its loaded wake
//	                       words change; version 2 = understands msgWake. words is a comma-separated list
//	                       of the wake word ids this end listens for ("hey_jarvis,alexa"; may be empty).
//	                       Version 1 had no list: it is taken as not supported, as an older device is.
//	msgWake 'W' [version]: this end's microphones just heard a wake word (any wake slot, not the stop,
//	                       hang-up or command words). No audio, no score.
//
// Nothing is sent to a peer that has not sent msgCaps, and nothing is trusted from one that has not.
const (
	msgCaps = 'C'
	msgWake = 'W'

	// wakeSignalVersion is the version of the signal this build sends and understands.
	wakeSignalVersion = 2

	// WakeBefore is how long before a word heard here a report from the far end still counts as the same
	// moment: the far end's word is played here a network trip and a speaker buffer later, up to about a
	// second at the worst, and its detector reports after the word ends.
	WakeBefore = 1500 * time.Millisecond
)

const (
	maxWords  = 8  // most word ids taken from one 'C'
	maxWordID = 40 // longest word id
)

// encodeSignal is the payload of msgWake.
func encodeSignal() []byte { return []byte{wakeSignalVersion} }

// decodeSignal reports whether a payload is a version of the signal this build understands. A newer
// version is taken as understood: the first byte's meaning does not change.
func decodeSignal(b []byte) bool { return len(b) >= 1 && b[0] >= wakeSignalVersion }

// encodeCaps is the payload of msgCaps: the version, then the word ids.
func encodeCaps(words []string) []byte {
	ok := make([]string, 0, len(words))
	for _, w := range words {
		if validWordID(w) && len(ok) < maxWords {
			ok = append(ok, w)
		}
	}
	return append([]byte{wakeSignalVersion}, strings.Join(ok, ",")...)
}

// decodeCaps reports the word ids a msgCaps carries, and whether it is a version that takes the signal
// (a version 1 payload has no list, so it is not).
func decodeCaps(b []byte) (words []string, ok bool) {
	if !decodeSignal(b) {
		return nil, false
	}
	for _, w := range strings.Split(string(b[1:]), ",") {
		if validWordID(w) && len(words) < maxWords {
			words = append(words, w)
		}
	}
	return words, true
}

// validWordID is [a-z0-9_]{1,40}.
func validWordID(w string) bool {
	if w == "" || len(w) > maxWordID {
		return false
	}
	for _, r := range w {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_') {
			return false
		}
	}
	return true
}

// wakeTimes keeps the last few times the far end reported a wake word, so a second report landing
// before the decision cannot hide one that was in the window.
type wakeTimes struct {
	mu sync.Mutex
	t  [4]time.Time
	n  int
}

func (w *wakeTimes) add(t time.Time) {
	w.mu.Lock()
	w.t[w.n%len(w.t)] = t
	w.n++
	w.mu.Unlock()
}

func (w *wakeTimes) all() []time.Time {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]time.Time(nil), w.t[:]...)
}

// last is the most recent report, the zero time for never.
func (w *wakeTimes) last() time.Time {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.n == 0 {
		return time.Time{}
	}
	return w.t[(w.n-1)%len(w.t)]
}

// sort handles a message that is about the wake signal and reports whether it did.
func (l *link) sort(t byte, b []byte) bool {
	switch t {
	case msgCaps:
		words, ok := decodeCaps(b)
		l.peerWords.Store(&words)
		l.peerWake.Store(ok)
	case msgWake:
		if l.peerWake.Load() && decodeSignal(b) {
			now := time.Now()
			// A report after our own latest detection is the far end hearing our word: worth measuring.
			if own := lastOwn.Load(); own != 0 {
				if gap := now.Sub(time.Unix(0, own)); gap >= 0 && gap <= WakeBefore {
					slog.Info("intercom: far end heard a wake word after ours", "gap_ms", gap.Milliseconds())
				}
			}
			l.wakes.add(now)
		}
	default:
		return false
	}
	return true
}

// lastOwn is when this end last heard a wake word during a call, in Unix nanoseconds.
var lastOwn atomic.Int64

// current is the intercom call that is up, for the wake signal to travel on.
var current atomic.Pointer[link]

// ownWords are the wake word ids this end listens for, as the far end should compare them (the detect
// package normalizes them, see SetWakeWords).
var ownWords atomic.Pointer[[]string]

// SetWakeWords tells phone which wake words this end listens for, in a form where the same spoken word has
// the same id on every device (an Amazon-engine "alexa" and our own are one word). During an intercom
// call whose far end takes the signal, the far end is told again.
func SetWakeWords(ids []string) {
	ownWords.Store(&ids)
	if l := current.Load(); l != nil {
		safe.Go("intercom caps", func() { l.sendCaps() })
	}
}

func (l *link) sendCaps() {
	var w []string
	if p := ownWords.Load(); p != nil {
		w = *p
	}
	_ = l.c.SetWriteDeadline(time.Now().Add(writeFor))
	_ = writeMsg(l.c, msgCaps, encodeCaps(w))
}

// begin makes l the call that is up and tells the far end what this one understands.
func (l *link) begin() func() {
	current.Store(l)
	l.sendCaps()
	return func() { current.CompareAndSwap(l, nil) }
}

// NoteOwnWake tells the far end of an intercom call that a wake word was just heard here, without
// making the caller wait on the link. It does nothing with no intercom call or a far end that does not
// take the signal.
func NoteOwnWake() {
	lastOwn.Store(time.Now().UnixNano())
	l := current.Load()
	if l == nil || !l.peerWake.Load() {
		return
	}
	safe.Go("intercom wake report", func() {
		_ = l.c.SetWriteDeadline(time.Now().Add(writeFor))
		_ = writeMsg(l.c, msgWake, encodeSignal())
	})
}

// OwnWake decides a word heard here at ownAt that the far-end gate would block. word is its id as given to
// SetWakeWords. proven is true only on an intercom call whose far end takes the signal, listens for that
// same word and reported no wake word of its own in the WakeBefore before ownAt (a far end that does not
// listen for it never reports it, so its silence proves nothing). supported false means nothing was
// learned and the gate stands as it was.
func OwnWake(ownAt time.Time, word string) (proven, supported bool) {
	l := current.Load()
	if l == nil || !l.peerWake.Load() {
		return false, false
	}
	var far time.Time
	gap := "none"
	for _, t := range l.wakes.all() {
		if !t.IsZero() && !WakeOnlyHere(ownAt, t) {
			far = t
		}
	}
	if !far.IsZero() {
		gap = ownAt.Sub(far).Round(time.Millisecond).String()
	}
	listens := false
	if p := l.peerWords.Load(); p != nil {
		for _, w := range *p {
			listens = listens || w == word
		}
	}
	proven = listens && far.IsZero()
	slog.Info("intercom: own wake decision", "word", word, "far_listens", listens, "own_minus_far", gap, "proven", proven)
	return proven, true
}

// WakeOnlyHere is whether a word heard here at ownAt was said in this room, given when the far end last
// reported one (the zero time for never): it was, unless that report came first, within WakeBefore.
func WakeOnlyHere(ownAt, farAt time.Time) bool {
	if farAt.IsZero() {
		return true
	}
	return farAt.Before(ownAt.Add(-WakeBefore)) || farAt.After(ownAt)
}
