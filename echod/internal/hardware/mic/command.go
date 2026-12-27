package mic

import (
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/denoise"
)

// The command microphone, a trial: on a board whose mix is the superdirective beam, a second stream made
// from the center microphone alone, for what is said after the wake word.
//
// The beam hears a wake word over the device's own loud music better than the center microphone does, and
// a sentence over music worse: replayed over recordings of an Echo Dot 5th gen (2026-12-26), 35 of 48 wake
// words against 22 at 6 m with loud music, and 16% of a command's words wrong against 11%. Changing the mix
// on the wake word fails, since the echo canceller would have to learn the other path at every change, so
// both streams run all the time, each with a canceller, noise reduction and leveling of its own.
//
// Nothing here runs unless trialFile was there when the daemon started.

// trialFile turns the trial on. It is in RAM, so a restart of the device ends it. It holds one of the
// CommandTrial values.
const trialFile = "/run/techo5/trial-command-mic"

// CommandTrial is what the command microphone is used for.
type CommandTrial string

const (
	// TrialOff is no second stream at all.
	TrialOff CommandTrial = ""
	// TrialCommand gives a turn the center microphone. Wake words are heard on the beam alone.
	TrialCommand CommandTrial = "command"
	// TrialShadow is TrialCommand, with the wake words scored on the center microphone too, and only
	// logged.
	TrialShadow CommandTrial = "shadow"
	// TrialEither is TrialShadow, with a wake word on either stream waking the device.
	TrialEither CommandTrial = "either"
)

// readTrial is what the trial file asks for; anything it does not know is off.
var readTrial = func() CommandTrial {
	b, err := os.ReadFile(trialFile)
	if err != nil {
		return TrialOff
	}
	switch t := CommandTrial(strings.TrimSpace(string(b))); t {
	case TrialCommand, TrialShadow, TrialEither:
		return t
	default:
		slog.Warn("command microphone trial: unknown value, staying off", "file", trialFile)
		return TrialOff
	}
}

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
	both      map[int]*bothListener

	// What the two paths cost since the last line.
	spent, spentMain, worst time.Duration
	frames                  int
	since                   time.Time
}

// BothFrame is one frame of each stream. Command is the same slice as Beam where the board's mix is not
// the beam just now.
type BothFrame struct{ Beam, Command []int16 }

type bothListener struct {
	name    string
	ch      chan BothFrame
	dropped uint64
	told    uint64
}

func newCommandMic() *commandMic {
	c := newBoardCanceller()
	if c == nil {
		return nil
	}
	c.who = "command"
	return &commandMic{cancel: c, denoiser: denoise.NewStream(Rate), leveler: newLeveler(),
		listeners: map[int]*listener{}, both: map[int]*bothListener{}, since: time.Now()}
}

// CommandTrial is what the trial is doing in this run of the daemon.
func (s *Source) CommandTrial() CommandTrial {
	if s == nil || s.command == nil {
		return TrialOff
	}
	return s.trial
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
	c.leveler.echoing = echoing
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
// as well. mainTook is what the main path cost. Held with mu.
func (s *Source) publishCommand(raw []byte, mics [][]int16, cut bool, main []int16, own bool, mainTook time.Duration) {
	c := s.command
	began := time.Now()
	frame := main
	if own {
		frame = s.commandFrame(raw, mics, cut)
	}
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
	for _, l := range c.both {
		select {
		case l.ch <- BothFrame{Beam: main, Command: frame}:
		default:
			l.dropped++
			s.dropped.Add(1)
		}
	}

	took := time.Since(began)
	c.spent += took
	c.spentMain += mainTook
	c.worst = max(c.worst, took+mainTook)
	c.frames++
	if elapsed := time.Since(c.since); elapsed >= time.Minute {
		slog.Info("command microphone trial", "mode", string(s.trial), "own_stream", own,
			"playing", c.cancel.active.Load(), "frames", c.frames,
			"beam_us", c.spentMain.Microseconds()/int64(c.frames), "command_us", c.spent.Microseconds()/int64(c.frames),
			"worst_ms", c.worst.Milliseconds())
		c.spent, c.spentMain, c.worst, c.frames, c.since = 0, 0, 0, 0, time.Now()
	}
}

// ListenBoth is Listen for both streams at once, in step. Only while CommandTrial is not TrialOff.
func (s *Source) ListenBoth(name string) (<-chan BothFrame, func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := &bothListener{name: name, ch: make(chan BothFrame, 8)}
	id := s.next
	s.next++
	s.command.both[id] = l
	return l.ch, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if _, ok := s.command.both[id]; ok {
			delete(s.command.both, id)
			close(l.ch)
			if lost := l.dropped - l.told; lost > 0 {
				slog.Warn("listener behind", "who", l.name, "stream", "both", "frames", lost, "total", l.dropped)
			}
		}
	}
}

// listenCommandLocked is listenLocked on the second stream.
func (s *Source) listenCommandLocked(name string) (<-chan []int16, func()) {
	l := &listener{name: name, ch: make(chan []int16, 8)}
	id := s.next
	s.next++
	s.command.listeners[id] = l
	return l.ch, func() {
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
	report := func(stream, name string, dropped uint64, told *uint64) {
		since := dropped - *told
		if since == 0 {
			return
		}
		*told = dropped
		slog.Warn("listener behind", "who", name, "stream", stream, "frames", since,
			"per_second", float64(since)/dropReport.Seconds(), "total", dropped)
	}
	for _, l := range c.listeners {
		report("command", l.name, l.dropped, &l.told)
	}
	for _, l := range c.both {
		report("both", l.name, l.dropped, &l.told)
	}
}

// ListenCommandHistory is ListenHistory for what is said after a wake word: the command microphone's
// stream while there is one, and the main one otherwise.
func (s *Source) ListenCommandHistory(name string, d time.Duration) (<-chan []int16, []int16, func()) {
	if s.CommandTrial() == TrialOff {
		return s.ListenHistory(name, d)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	frames, unlisten := s.listenCommandLocked(name)
	var pre []int16
	if d > 0 {
		pre = s.command.history.recent(d)
	}
	return frames, pre, unlisten
}

// ListenCommandFromSample is ListenFromSample as ListenCommandHistory is ListenHistory.
func (s *Source) ListenCommandFromSample(name string, from uint64) (<-chan []int16, []int16, uint64, uint64, func()) {
	if s.CommandTrial() == TrialOff {
		return s.ListenFromSample(name, from)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	frames, unlisten := s.listenCommandLocked(name)
	pre, start, end := s.command.history.fromSample(from)
	return frames, pre, start, end, unlisten
}

// A turn that sends its wake word along, for Home Assistant's own check of it, sends the word as the
// wake word engine heard it: the main stream's, then the command microphone's from where the word ends.
// Home Assistant would otherwise be asked about sound the device never heard the word in.

// ListenWakeHistory is ListenCommandHistory with all but the last command of the history from the main
// stream.
func (s *Source) ListenWakeHistory(name string, d, command time.Duration) (<-chan []int16, []int16, func()) {
	if s.CommandTrial() == TrialOff {
		return s.ListenHistory(name, d)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	frames, unlisten := s.listenCommandLocked(name)
	var pre []int16
	if d > 0 {
		pre = s.command.history.recent(d)
		s.wakeFromMain(s.next-1, pre, len(pre)-int(command/time.Millisecond)*Rate/1000)
	}
	return frames, pre, unlisten
}

// ListenWakeFromSample is ListenCommandFromSample with the history up to the sample wakeEnd from the main
// stream.
func (s *Source) ListenWakeFromSample(name string, from, wakeEnd uint64) (<-chan []int16, []int16, uint64, uint64, func()) {
	if s.CommandTrial() == TrialOff {
		return s.ListenFromSample(name, from)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	frames, unlisten := s.listenCommandLocked(name)
	pre, start, end := s.command.history.fromSample(from)
	if wakeEnd > start {
		s.wakeFromMain(s.next-1, pre, int(min(wakeEnd, end)-start))
	}
	return frames, pre, start, end, unlisten
}

// wakeFromMain puts the main stream's sound in the first wake samples of pre, the command stream's newest
// history, and goes over from one to the other in the frame after them. Where less than a frame of pre is
// left for that, the main stream runs to pre's end and listener id's first live frame does it. Held with mu.
func (s *Source) wakeFromMain(id int, pre []int16, wake int) {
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
		s.command.listeners[id].fromMain = true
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
