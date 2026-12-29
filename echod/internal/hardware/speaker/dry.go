package speaker

import "time"

// dryEvery is the least time between two lines about underruns. A skip every few minutes gets a line each,
// so that it can be told from the log what it came with (#1362); a storm of them does not fill the log.
const dryEvery = time.Minute

// dryLog is what the log says of the card running dry: when, how often since it last said so, and the
// longest a Source took to give a period since then, which is what a skip in a room's stream is held up
// by when it is the Source that is late. Only the write loop uses it.
type dryLog struct {
	last    time.Time // the last line
	since   int       // underruns since it, this one with them
	longest time.Duration
}

// rendered notes how long a Source took over one period.
func (l *dryLog) rendered(took time.Duration) { l.longest = max(l.longest, took) }

// underrun counts one at now. ok is whether it is to be logged, with the count and the longest render
// since the last that was.
func (l *dryLog) underrun(now time.Time) (since int, longest time.Duration, ok bool) {
	l.since++
	if !l.last.IsZero() && now.Sub(l.last) < dryEvery {
		return 0, 0, false
	}
	since, longest = l.since, l.longest
	l.last, l.since, l.longest = now, 0, 0
	return since, longest, true
}
