package mic

import (
	"log/slog"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/denoise"
)

// The command microphone, on a board with commandCenter: while the mix is the superdirective beam, a second
// stream made from the center microphone alone, for what is said after the wake word.
//
// The beam hears a wake word over the device's own loud music better than the center microphone does, and
// a sentence over music worse: replayed over recordings of an Echo Dot 5th gen (2026-12-26), 35 of 48 wake
// words against 22 at 6 m with loud music. In 24 real turns on one (2026-12-27), music turned down as a turn
// does, speech-to-text got 28% of a command's words wrong from the beam and 15% from the center microphone.
// Changing the mix on the wake word fails, since the echo canceller would have to learn the other path at
// every change, so both streams run all the time, each with a canceller, noise reduction and leveling of its
// own. That costs about 16% more of the daemon's processor time while something plays, and 1% otherwise.

// commandMic is the second stream. All of it is held with Source.mu.
type commandMic struct {
	cancel       *canceller
	denoiser     *denoise.Stream
	denoised     []float32
	wasDenoising bool
	leveler      *leveler
	wasLeveling  bool

	// history is kept beside the main one and gets as many samples at every frame, so a position in one
	// is the same moment in the other.
	history   history
	listeners map[int]*listener

	// own is whether the last frame was the center microphone's rather than the main stream's.
	own bool
}

func newCommandMic() *commandMic {
	c := newBoardCanceller()
	if c == nil {
		return nil
	}
	c.who = "command"
	l := newLeveler()
	l.second = true
	return &commandMic{cancel: c, denoiser: denoise.NewStream(Rate), leveler: l,
		listeners: map[int]*listener{}}
}

// rest is for when the second stream stops being made, or its canceller is turned off: the canceller stops
// counting as running. What it learned of the room stays.
func (c *commandMic) rest() {
	c.cancel.active.Store(false)
	c.cancel.hold = 0
	c.cancel.resetStats()
}

// commandFrame makes the center microphone's frame, the way broadcastSelected makes the main one. Held
// with mu.
func (s *Source) commandFrame(raw []byte, mics [][]int16, cut bool) []int16 {
	c := s.command
	frame := Center{}.Mix(mics)
	echoing := false
	if s.canceling {
		if canceled := c.cancel.apply(raw, frame); canceled != nil {
			echoing, frame = true, canceled
			if cut {
				clear(frame)
			}
		}
	}
	frame = append([]int16(nil), frame...)

	var exact []float32
	if s.denoising.Load() {
		if cap(c.denoised) < len(frame) {
			c.denoised = make([]float32, len(frame))
		}
		exact = c.denoised[:len(frame)]
		c.denoiser.ApplyKeeping(frame, exact)
		c.wasDenoising = true
	} else if c.wasDenoising {
		c.denoiser.Forget()
		c.wasDenoising = false
	}

	on := s.leveling.Load()
	c.leveler.echoing, c.leveler.held = echoing, s.leveler.held
	if on {
		c.leveler.applyFrom(frame, exact)
	} else if c.wasLeveling {
		c.leveler.forget()
	}
	c.wasLeveling = on
	if cut {
		clear(frame) // the noise reduction still holds a moment from before the cut
	}
	return frame
}

// publishCommand makes and hands on the second stream's frame, once main has been. own is whether main
// came from this device's beam: anything else (another mix, an external front end) is what a turn hears
// as well. Held with mu.
func (s *Source) publishCommand(raw []byte, mics [][]int16, cut bool, main []int16, own bool) {
	c := s.command
	frame := main
	if own {
		frame = s.commandFrame(raw, mics, cut)
	} else if c.own {
		c.rest()
	}
	c.own = own
	c.history.add(frame)
	for _, l := range c.listeners {
		out := frame
		if l.fromMain {
			l.fromMain, out = false, crossed(main, frame)
		}
		select {
		case l.ch <- out:
		default:
			l.dropped++
			s.dropped.Add(1)
		}
	}
}

// listenCommandLocked is listenLocked on the second stream.
func (s *Source) listenCommandLocked(name string) (*listener, func()) {
	l := &listener{name: name, ch: make(chan []int16, 8)}
	id := s.next
	s.next++
	s.command.listeners[id] = l
	return l, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if _, ok := s.command.listeners[id]; ok {
			delete(s.command.listeners, id)
			close(l.ch)
			if lost := l.dropped - l.told; lost > 0 {
				slog.Warn("listener behind", "who", l.name, "stream", "command", "frames", lost, "total", l.dropped)
			}
		}
	}
}

// reportDrops is Source.reportDrops for the second stream's listeners. Held with Source.mu.
func (c *commandMic) reportDrops() {
	if c == nil {
		return
	}
	for _, l := range c.listeners {
		since := l.dropped - l.told
		if since == 0 {
			continue
		}
		l.told = l.dropped
		slog.Warn("listener behind", "who", l.name, "stream", "command", "frames", since,
			"per_second", float64(since)/dropReport.Seconds(), "total", l.dropped)
	}
}

// ListenCommandHistory is ListenHistory for what is said after a wake word: the command microphone's
// stream while there is one, and the main one otherwise.
func (s *Source) ListenCommandHistory(name string, d time.Duration) (<-chan []int16, []int16, func()) {
	if s.command == nil {
		return s.ListenHistory(name, d)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	l, unlisten := s.listenCommandLocked(name)
	var pre []int16
	if d > 0 {
		pre = s.command.history.recent(d)
	}
	return l.ch, pre, unlisten
}

// ListenCommandFromSample is ListenFromSample as ListenCommandHistory is ListenHistory.
func (s *Source) ListenCommandFromSample(name string, from uint64) (<-chan []int16, []int16, uint64, uint64, func()) {
	if s.command == nil {
		return s.ListenFromSample(name, from)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	l, unlisten := s.listenCommandLocked(name)
	pre, start, end := s.command.history.fromSample(from)
	return l.ch, pre, start, end, unlisten
}

// A turn that sends its wake word along, for Home Assistant's own check of it, sends the word as the
// wake word engine heard it: the main stream's, then the command microphone's from where the word ends.
// Home Assistant would otherwise be asked about sound the device never heard the word in.

// ListenWakeHistory is ListenCommandHistory with all but the last command of the history from the main
// stream.
func (s *Source) ListenWakeHistory(name string, d, command time.Duration) (<-chan []int16, []int16, func()) {
	if s.command == nil {
		return s.ListenHistory(name, d)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	l, unlisten := s.listenCommandLocked(name)
	var pre []int16
	if d > 0 {
		pre = s.command.history.recent(d)
		s.wakeFromMain(l, pre, len(pre)-int(command/time.Millisecond)*Rate/1000)
	}
	return l.ch, pre, unlisten
}

// ListenWakeFromSample is ListenCommandFromSample with the history up to the sample wakeEnd from the main
// stream.
func (s *Source) ListenWakeFromSample(name string, from, wakeEnd uint64) (<-chan []int16, []int16, uint64, uint64, func()) {
	if s.command == nil {
		return s.ListenFromSample(name, from)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	l, unlisten := s.listenCommandLocked(name)
	pre, start, end := s.command.history.fromSample(from)
	if wakeEnd > start {
		s.wakeFromMain(l, pre, int(min(wakeEnd, end)-start))
	}
	return l.ch, pre, start, end, unlisten
}

// wakeFromMain puts the main stream's sound in the first wake samples of pre, the command stream's newest
// history, and goes over from one to the other in the frame after them. Where less than a frame of pre is
// left for that, the main stream runs to pre's end and l's first live frame does it. Held with mu.
func (s *Source) wakeFromMain(l *listener, pre []int16, wake int) {
	if wake <= 0 || len(pre) == 0 {
		return
	}
	end := s.history.totalSamples()
	main, _, _ := s.history.fromSample(end - uint64(len(pre)))
	if len(main) != len(pre) {
		return
	}
	if len(pre)-wake < FrameSamples {
		copy(pre, main)
		l.fromMain = true
		return
	}
	copy(pre, main[:wake])
	copy(pre[wake:], crossed(main[wake:wake+FrameSamples], pre[wake:wake+FrameSamples]))
}

// crossed goes from a to b over their length, so that going over between the streams is not heard as a click.
func crossed(a, b []int16) []int16 {
	if len(a) != len(b) {
		return b
	}
	out := make([]int16, len(b))
	for i := range out {
		out[i] = int16((int(a[i])*(len(b)-i) + int(b[i])*i) / len(b))
	}
	return out
}
