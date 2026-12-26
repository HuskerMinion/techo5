package detect

import (
	"log/slog"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
)

// second scores the wake words on the command microphone's stream too, for its trial (mic/command.go).
// Only microWakeWord's words: another engine's second copy would cost most of a core. All of it is held
// with Engine.mu.
type second struct {
	acts   bool // a word on this stream wakes the device, rather than only being logged
	b      backend
	loaded map[int]string // the word each slot has here, "" for one that would not load
	seen   map[int]*bothSeen

	frames int
	took   time.Duration
	since  time.Time
}

// bothSeen is one utterance that crossed its cutoff on either stream, for the log.
type bothSeen struct {
	last          time.Time
	beam, command float64
	beamAt        time.Time
	commandAt     time.Time
	cutoff        float64
}

// bothSettle is how long both streams have to be under the cutoff before what they heard is one line.
const bothSettle = 1500 * time.Millisecond

func newSecond(t mic.CommandTrial) *second {
	if t != mic.TrialShadow && t != mic.TrialEither {
		return nil
	}
	return &second{acts: t == mic.TrialEither, since: time.Now()}
}

// forget drops the models, for a cut microphone or a fresh start: they come back cold with the next frame.
func (x *second) forget() {
	if x == nil {
		return
	}
	if x.b != nil {
		x.b.close()
	}
	x.b, x.loaded, x.seen = nil, nil, nil
}

// sync loads and drops what the slots changed. Held with mu.
func (x *second) sync(slots []slot) {
	for i := range slots {
		if !isWakeSlot(i) {
			continue
		}
		s := &slots[i]
		want := ""
		if s.loaded && s.model.Kind == wake.KindMicroWakeWord {
			want = s.model.ID
		}
		was, tried := x.loaded[i]
		if was == want && (tried || want == "") {
			continue
		}
		if x.b == nil {
			b, err := build(wake.KindMicroWakeWord)
			if err != nil {
				continue
			}
			x.b, x.loaded, x.seen = b, map[int]string{}, map[int]*bothSeen{}
		}
		x.loaded[i] = want
		delete(x.seen, i)
		if want != "" {
			if err := x.b.load(s.model); err != nil {
				slog.Error("command microphone trial: wake word not loaded", "id", want, "err", err)
			}
		}
		if was != "" && !x.has(was) {
			x.b.unload(was)
		}
	}
}

func (x *second) has(id string) bool {
	for _, l := range x.loaded {
		if l == id {
			return true
		}
	}
	return false
}

// feed scores one frame of the command microphone's stream. Held with mu.
func (x *second) feed(frame []int16, slots []slot) map[string]float64 {
	x.sync(slots)
	if x.b == nil {
		return nil
	}
	began := time.Now()
	scores, fresh := x.b.feed(frame)
	x.b.failed()
	x.took += time.Since(began)
	x.frames++
	if elapsed := time.Since(x.since); elapsed >= time.Minute {
		slog.Info("command microphone trial: second wake word scoring", "frames", x.frames,
			"mean_us", x.took.Microseconds()/int64(x.frames))
		x.frames, x.took, x.since = 0, 0, time.Now()
	}
	if !fresh {
		return nil
	}
	return scores
}

// note follows what each stream made of slot n, and logs an utterance either one would have woken for
// once both have settled. Held with mu.
func (x *second) note(n int, id string, beam, command, cutoff float64, now time.Time) {
	if x.seen == nil {
		return
	}
	u := x.seen[n]
	if beam >= cutoff || command >= cutoff {
		if u == nil {
			u = &bothSeen{cutoff: cutoff}
			x.seen[n] = u
		}
		u.last = now
		if beam >= cutoff && u.beamAt.IsZero() {
			u.beamAt = now
		}
		if command >= cutoff && u.commandAt.IsZero() {
			u.commandAt = now
		}
	}
	if u == nil {
		return
	}
	u.beam, u.command = max(u.beam, beam), max(u.command, command)
	if now.Sub(u.last) < bothSettle {
		return
	}
	delete(x.seen, n)
	attrs := []any{"slot", n + 1, "id", id, "by", u.by(), "beam", u.beam, "command", u.command, "cutoff", u.cutoff}
	if !u.beamAt.IsZero() && !u.commandAt.IsZero() {
		attrs = append(attrs, "command_later_ms", u.commandAt.Sub(u.beamAt).Milliseconds())
	}
	slog.Info("command microphone trial: wake word", attrs...)
}

// by is which stream reached the cutoff.
func (u *bothSeen) by() string {
	switch {
	case u.commandAt.IsZero():
		return "beam"
	case u.beamAt.IsZero():
		return "command"
	}
	return "both"
}
