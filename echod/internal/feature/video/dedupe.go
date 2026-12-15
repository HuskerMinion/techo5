package video

import "time"

// An add-on's stream can carry the same pictures twice: YouTube re-appends a fragment that overlaps
// one it already gave, and the add-on passes on everything past the last fragment's start. Fed to
// the decoder again, those access units decode against references that have moved on and show as a
// broken picture where the fragments join. They carry the times of the first copies, so an access
// unit at a time already fed goes; times are compared, not order, as B-frames come out of order.
//
// So within one stream a time comes once: an add-on starts a new stream for a seek, a new init or a
// change of timeline (the browser's tap does, and the clock action expects it), and a new stream
// starts with nothing remembered.

// ptsSeenKeep is how many recent times are remembered: 30 seconds even at 60 frames a second, well
// past any overlap (a YouTube fragment is about 5 seconds, over 300 frames at 60).
const ptsSeenKeep = 1800

// ptsSeen remembers the last ptsSeenKeep presentation times fed to the decoder.
type ptsSeen struct {
	ring [ptsSeenKeep]time.Duration
	n    int // how many of ring are in use
	next int // where the next time goes
	set  map[time.Duration]int
}

func newPTSSeen() *ptsSeen { return &ptsSeen{set: make(map[time.Duration]int, ptsSeenKeep)} }

// repeat reports whether pts was fed lately; if not, it is remembered.
func (p *ptsSeen) repeat(pts time.Duration) bool {
	if p.set[pts] > 0 {
		return true
	}
	if p.n == ptsSeenKeep {
		old := p.ring[p.next]
		if p.set[old]--; p.set[old] <= 0 {
			delete(p.set, old)
		}
	} else {
		p.n++
	}
	p.ring[p.next] = pts
	p.next = (p.next + 1) % ptsSeenKeep
	p.set[pts]++
	return false
}
