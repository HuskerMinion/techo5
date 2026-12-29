package speaker

import "time"

// dryEvery is the least time between two lines about underruns. A skip every few minutes gets a line each,
// so that it can be told from the log what it came with (#1362); a storm of them does not fill the log.
const dryEvery = time.Minute

// dryRecent is how long before an underrun a slow render still belongs to it: well past the ring of any
// board. One from hours ago says nothing about this one.
const dryRecent = 5 * time.Second

// dryLog is what the log says of the card running dry: when, how often since it last said so, and the
// longest a Source took to give a period just before it, which is what a skip in a room's stream is held
// up by when it is the Source that is late. Only the write loop uses it.
type dryLog struct {
	last    time.Time // the last line
	since   int       // underruns since it, this one with them
	longest time.Duration
	at      time.Time // when longest was
}

// rendered notes how long a Source took over the period it gave at now.
func (l *dryLog) rendered(now time.Time, took time.Duration) {
	if took >= l.longest || now.Sub(l.at) > dryRecent {
		l.longest, l.at = took, now
	}
}

// underrun counts one at now. ok is whether it is to be logged, with the count
// since the last that was and the longest render of late, zero for none.
func (l *dryLog) underrun(now time.Time) (since int, longest time.Duration, ok bool) {
	l.since++
	if !l.last.IsZero() && now.Sub(l.last) < dryEvery {
		return 0, 0, false
	}
	if now.Sub(l.at) <= dryRecent {
		longest = l.longest
	}
	since = l.since
	l.last, l.since = now, 0
	return since, longest, true
}
