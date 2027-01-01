package led

import (
	"log/slog"
	"slices"
	"sync"
	"time"
)

// Busy is the ring saying the device is working on something somebody is waiting on.
//
// A motion rather than a bar: the waits worth showing have no measurable progress, so a bar would
// have to invent a number. The color says which work.
//
// Several may run at once. The most recent shows, and the ring goes back to whatever was underneath
// when the last finishes.

// Work is a kind of thing the device does that is worth showing. The colors are what distinguishes
// them, and they are provisional: the only way to choose them is to look at the ring.
type Work int

const (
	// WorkWakeWord is a newly chosen wake word being fetched, loaded, and warmed up.
	WorkWakeWord Work = iota

	// WorkElsewhere is another device answering a wake word this one also heard.
	WorkElsewhere

	// WorkUpdate is echod replacing itself.
	WorkUpdate
)

// UpdateColor is what the ring is left showing while the process is gone: the same teal as the work
// that got it there, held still because nothing is running to animate it.
var UpdateColor = Color{R: 0x00, G: 0xB0, B: 0xC0}

// busyLimit is the longest any one piece of work may hold the ring without a word from it. Whatever
// ends a busy indication is a signal from elsewhere, and a signal that never arrives would otherwise
// animate the device for ever. Work that takes longer says it is still going (Still), and the limit
// is counted from when it last did. A variable for the tests.
var busyLimit = time.Minute

// appearance is the motion and color for a kind of work. One motion for all of them on purpose: it
// means "working", and it is the color that says at what.
func (w Work) appearance() (string, Color) {
	switch w {
	case WorkWakeWord:
		return EffectChase, Color{R: 0xFF, G: 0x9A, B: 0x00}
	case WorkElsewhere:
		return EffectChase, Color{R: 0x80, G: 0x40, B: 0xC0}
	case WorkUpdate:
		return EffectChase, UpdateColor
	}
	return EffectChase, Color{R: 0xFF, G: 0xFF, B: 0xFF}
}

func (w Work) String() string {
	switch w {
	case WorkWakeWord:
		return "wake word"
	case WorkElsewhere:
		return "answered elsewhere"
	case WorkUpdate:
		return "update"
	}
	return "work"
}

type Busy struct {
	claim *Claim

	mu    sync.Mutex
	tasks []*Task
}

// Task is one piece of work in progress, and the only way to end it.
type Task struct {
	busy  *Busy
	work  Work
	timer *time.Timer
	until time.Time // when it is given up on, moved on by Still; under busy.mu
}

// Start shows that work is under way. Whoever starts it owns ending it.
func (b *Busy) Start(w Work) *Task {
	b.mu.Lock()
	defer b.mu.Unlock()

	t := &Task{busy: b, work: w, until: time.Now().Add(busyLimit)}
	t.timer = time.AfterFunc(busyLimit, t.expire)

	b.tasks = append(b.tasks, t)
	b.show()
	return t
}

// Flash shows work that is already over, for as long as it takes to be noticed. Same appearance and
// same priority as work in progress, because to whoever is looking it is the same kind of thing: the
// device saying what it is doing about what they just said.
func (b *Busy) Flash(w Work, d time.Duration) {
	t := b.Start(w)
	time.AfterFunc(d, t.Done)
}

// expire gives up on work nothing finished. Still can have been called as the timer fired, with this
// waiting for it: the work is going then, and the timer comes again.
func (t *Task) expire() {
	t.busy.mu.Lock()
	defer t.busy.mu.Unlock()

	if slices.Index(t.busy.tasks, t) < 0 || time.Now().Before(t.until) {
		return
	}
	slog.Warn("giving up a busy indication nothing finished", "work", t.work, "after", busyLimit)
	t.end()
}

// Done ends one piece of work. Safe to call twice, and on nothing, so a caller may both defer it and
// end the work early.
func (t *Task) Done() {
	if t == nil {
		return
	}

	t.busy.mu.Lock()
	defer t.busy.mu.Unlock()
	t.end()
}

// end is Done with busy.mu held.
func (t *Task) end() {
	i := slices.Index(t.busy.tasks, t)
	if i < 0 {
		return
	}
	t.timer.Stop()
	t.busy.tasks = slices.Delete(t.busy.tasks, i, i+1)
	t.busy.show()
}

// Still says the work is still under way, for work that can take longer than busyLimit and knows that
// it is going (an update's download and install report their progress): the limit is counted again
// from now, so it ends the indication only once the work has gone quiet for that long, which is what
// it is for. Without it an update that took more than a minute lost the ring halfway, with "giving up
// a busy indication nothing finished" in the log for work that was finishing. Safe on nothing and on
// work that is over.
func (t *Task) Still() {
	if t == nil {
		return
	}

	t.busy.mu.Lock()
	defer t.busy.mu.Unlock()

	if slices.Index(t.busy.tasks, t) < 0 {
		return
	}
	t.until = time.Now().Add(busyLimit)
	t.timer.Reset(busyLimit)
}

// Running reports whether anything is working, for whoever wants to know without holding a task.
func (b *Busy) Running() bool {
	b.mu.Lock()
	defer b.mu.Unlock()

	return len(b.tasks) > 0
}

// show puts up the most recent work, or gives the ring back when there is none left. The most recent
// rather than the first: it is the one the user just asked for. Held with mu.
func (b *Busy) show() {
	if len(b.tasks) == 0 {
		b.claim.Clear()
		return
	}
	b.claim.Play(b.tasks[len(b.tasks)-1].work.appearance())
}
