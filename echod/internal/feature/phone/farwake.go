package phone

import (
	"sync/atomic"
	"time"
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
//	msgCaps 'C' [version]: sent once by each end as the call is answered; version 1 = understands msgWake.
//	msgWake 'W' [version]: this end's microphones just heard a wake word (any wake slot, not the stop,
//	                       hang-up or command words). No audio, no score.
//
// Nothing is sent to a peer that has not sent msgCaps, and nothing is trusted from one that has not.
const (
	msgCaps = 'C'
	msgWake = 'W'

	// wakeSignalVersion is the version of the signal this build sends and understands.
	wakeSignalVersion = 1

	// WakeBefore is how long before a word heard here a report from the far end still counts as the same
	// moment: the far end's word is played here a network trip and a speaker buffer later, up to about a
	// second at the worst, and its detector reports after the word ends.
	WakeBefore = 1500 * time.Millisecond
)

// encodeSignal is the payload of msgCaps and msgWake.
func encodeSignal() []byte { return []byte{wakeSignalVersion} }

// decodeSignal reports whether a payload is a version of the signal this build understands. A newer
// version is taken as understood: the first byte's meaning does not change.
func decodeSignal(b []byte) bool { return len(b) >= 1 && b[0] >= 1 }

// sort handles a message that is about the wake signal and reports whether it did.
func (l *link) sort(t byte, b []byte) bool {
	switch t {
	case msgCaps:
		l.peerWake.Store(decodeSignal(b))
	case msgWake:
		if l.peerWake.Load() && decodeSignal(b) {
			l.wakeAt.Store(time.Now().UnixNano())
		}
	default:
		return false
	}
	return true
}

// current is the intercom call that is up, for the wake signal to travel on.
var current atomic.Pointer[link]

// begin makes l the call that is up and tells the far end what this one understands.
func (l *link) begin() func() {
	current.Store(l)
	_ = writeMsg(l.c, msgCaps, encodeSignal())
	return func() { current.CompareAndSwap(l, nil) }
}

// NoteOwnWake tells the far end of an intercom call that a wake word was just heard here. It does
// nothing with no intercom call or a far end that does not take the signal.
func NoteOwnWake() {
	l := current.Load()
	if l == nil || !l.peerWake.Load() {
		return
	}
	_ = l.c.SetWriteDeadline(time.Now().Add(writeFor))
	_ = writeMsg(l.c, msgWake, encodeSignal())
}

// OwnWake decides a word heard here at ownAt that the far-end gate would block. proven is true only on
// an intercom call whose far end takes the signal and reported no wake word of its own in the WakeBefore
// before ownAt. supported false means nothing was learned and the gate stands as it was.
func OwnWake(ownAt time.Time) (proven, supported bool) {
	l := current.Load()
	if l == nil || !l.peerWake.Load() {
		return false, false
	}
	return WakeOnlyHere(ownAt, l.lastWake()), true
}

func (l *link) lastWake() time.Time {
	n := l.wakeAt.Load()
	if n == 0 {
		return time.Time{}
	}
	return time.Unix(0, n)
}

// WakeOnlyHere is whether a word heard here at ownAt was said in this room, given when the far end last
// reported one (the zero time for never): it was, unless that report came first, within WakeBefore.
func WakeOnlyHere(ownAt, farAt time.Time) bool {
	if farAt.IsZero() {
		return true
	}
	return farAt.Before(ownAt.Add(-WakeBefore)) || farAt.After(ownAt)
}
