package mic

import (
	"sync/atomic"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/aec"
)

// chimeLearnMax is the most of one wake sound the canceller learns through: a sound of the user's own can
// run for seconds, and somebody may be talking over most of it.
const chimeLearnMax = time.Second

const (
	// knowsDB on knowsFrames of broadband playback (2 s of words or music) says the filter knows the room
	// (chimeLearn). The wake sound's own frames don't count, nor chimeTail after its loud part: it fades for
	// most of a second, broadband enough to pass, and a filter takes it out without learning the room.
	knowsDB     = 10.0
	knowsFrames = 100
	chimeTail   = 1500 * time.Millisecond
)

// chimeLearn lets a canceller that doesn't know the room yet learn from a wake sound, though the turn it
// opens has learning off (SetAdapting). After a restart the filter knows nothing, and wake sounds alone
// never taught it anything: each played with learning off, so each went to speech-to-text whole
// (techo5-dot#182).
//
// Once words or music have shown the filter knows the room, wake sounds teach it no more: it takes them out
// as it is, and a voice over the sound is then nothing it could fit itself to.
type chimeLearn struct {
	// window is when the sound is heard, set by LearnChime from the conversation's goroutine: one value, so
	// no frame sees the start of one sound with the end of another. nil until the first sound.
	window atomic.Pointer[chimeWindow]

	// The rest is the capture loop's.
	band  aec.BandCheck
	run   int
	knows bool
}

// chimeWindow is the time a wake sound is heard, in monoNS.
type chimeWindow struct{ from, to int64 }

func (l *chimeLearn) set(from, to time.Time) {
	l.window.Store(&chimeWindow{from: monoNS(from), to: monoNS(to)})
}

// now reports whether a wake sound is there to learn from at t.
func (l *chimeLearn) now(t int64) bool {
	w := l.window.Load()
	return !l.knows && w != nil && t >= w.from && t < w.to
}

// note takes a frame of playback at t and how much of its echo the filter takes off.
func (l *chimeLearn) note(t int64, ref []int16, erleDB float64) {
	if l.knows {
		return
	}
	words := l.band.Frame(ref)
	w := l.window.Load()
	switch {
	case !words || w != nil && t >= w.from && t < w.to+int64(chimeTail):
	case erleDB < knowsDB:
		l.run = 0
	default:
		l.run++
		l.knows = l.run >= knowsFrames
	}
}

// forget is for a new filter, which knows nothing.
func (l *chimeLearn) forget() { l.run, l.knows = 0, false }

// LearnChime says a wake sound is heard from from to to, for a canceller still new to the room to learn from
// while a turn has learning off (chimeLearn).
func (s *Source) LearnChime(from, to time.Time) {
	if s == nil || !to.After(from) {
		return
	}
	if limit := from.Add(chimeLearnMax); to.After(limit) {
		to = limit
	}
	if s.cancel != nil {
		s.cancel.chime.set(from, to)
	}
	if s.command != nil {
		s.command.cancel.chime.set(from, to)
	}
}
