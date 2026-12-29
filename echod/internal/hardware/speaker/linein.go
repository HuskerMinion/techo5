package speaker

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/alsa"
)

// The jack as an input (line in): a device on an AUX cable plays through the speaker. The jack is one
// socket and its plug sensor cannot tell a cable from headphones, so it is an input only when the Audio
// output choice says so (OutputModeLineIn). The speaker is the output then, and feature/linein reads the
// input and plays it as received audio.
//
// The path is written under pathMu, as the outputs' are, since the two share the socket's mute and its
// direction.

// lineInPath is a board's way of taking the jack in. mute and then up are written before the
// capture opens; unmute lets it go once the capture runs. quiet mutes it and takes its power off, and
// unroute undoes the routes, once the capture is closed.
type lineInPath struct {
	device                           int
	mute, up, unmute, quiet, unroute []kctl
}

const (
	// LineInPeriod is how many stereo frames at Rate a LineIn is read in, 20 ms.
	LineInPeriod  = Rate / 50
	lineInPeriods = 10

	// lineInSettle is how long the input's power and converter get behind the mute.
	lineInSettle = 150 * time.Millisecond
)

// ErrLineInOver is a LineIn whose jack has been taken for something else.
var ErrLineInOver = errors.New("the jack is not an input any more")

type lineInCapture interface {
	Read([]byte) (int, error)
	Close() error
}

// openLineInCapture opens the input's stream; a variable for the tests.
var openLineInCapture = func(device int) (lineInCapture, error) {
	c, err := alsa.Open(Card, device, alsa.Config{
		Channels: Channels, Rate: Rate, Format: alsa.FormatS16_LE, Bits: 16,
		PeriodSize: LineInPeriod, Periods: lineInPeriods,
	})
	if err != nil {
		return nil, err // not a nil *alsa.Capture in a non-nil interface
	}
	return c, nil
}

// LineIn is the jack while it is an input: stereo S16_LE at Rate.
type LineIn struct {
	p *Player
	c lineInCapture
}

// LineInWanted is whether the jack is to be an input now: chosen, with something plugged in (where the
// board has jack detection), and the speaker the output.
func (p *Player) LineInWanted() bool {
	return HasLineIn && p.lineInMode.Load() && (!hasJackDetect || DetectOutput() == OutputHeadphone) && p.speakerSettled()
}

// speakerSettled is whether the speaker is the output and the playback stream is open as it is for the
// speaker. Coming from the jack, the write loop opens the stream again a moment after the output changes,
// and until then the socket's codec still plays.
func (p *Player) speakerSettled() bool {
	if p.Output() != OutputSpeaker || p.reforming.Load() {
		return false
	}
	p.devMu.Lock()
	defer p.devMu.Unlock()
	return p.pb != nil && p.pbFormat.same(formatFor(OutputSpeaker))
}

// OpenLineIn turns the jack into an input and starts reading it. One at a time.
func (p *Player) OpenLineIn() (*LineIn, error) { return p.openLineIn(boardLineIn) }

func (p *Player) openLineIn(b *lineInPath) (*LineIn, error) {
	if b == nil {
		return nil, errors.New("this board has no line in")
	}
	p.pathMu.Lock()
	defer p.pathMu.Unlock()
	if !p.speakerSettled() || p.draining || !p.lineInMode.Load() || p.lineIn != nil {
		return nil, ErrLineInOver
	}
	undo := func() {
		p.apply(b.quiet)
		p.apply(b.unroute)
	}
	if !gateWrite(p, slices.Concat(b.mute, b.up)) {
		undo()
		return nil, errors.New("line in: its path was not written")
	}
	c, err := openLineInCapture(b.device)
	if err != nil {
		undo()
		return nil, fmt.Errorf("line in: %w", err)
	}
	time.Sleep(lineInSettle)
	if !p.lineInMode.Load() {
		_ = c.Close()
		undo()
		return nil, ErrLineInOver // chosen away meanwhile
	}
	if !gateWrite(p, b.unmute) {
		_ = c.Close()
		undo()
		return nil, errors.New("line in: its mute was not let go")
	}
	p.lineIn = b
	p.lineInUp.Store(true)
	return &LineIn{p: p, c: c}, nil
}

// Read fills b with whole frames, waiting for them. It ends with ErrLineInOver when the jack becomes an
// output, and alsa.ErrOverrun is audio lost, after which it reads on.
func (l *LineIn) Read(b []byte) (int, error) {
	if !l.p.lineInUp.Load() {
		return 0, ErrLineInOver
	}
	return l.c.Read(b)
}

// Close mutes the jack, stops reading it and takes the input's power off.
func (l *LineIn) Close() error {
	l.p.pathMu.Lock()
	defer l.p.pathMu.Unlock()
	b := l.p.lineIn
	l.p.lineInOver()
	err := l.c.Close()
	if b != nil {
		l.p.apply(b.unroute)
	}
	l.p.lineIn = nil
	return err
}

// lineInOver mutes the input and takes its power off, where it is up: before the jack becomes an output,
// or as it is closed. The routes stay until the capture that uses them is closed. Called with pathMu held.
func (p *Player) lineInOver() {
	if p.lineInUp.Swap(false) {
		p.apply(p.lineIn.quiet)
	}
}

// jackOff takes the jack's path down for the speaker, as headphoneOff does, but leaves an input that is
// still wanted alone: muting it would be heard. Called with pathMu held.
func (p *Player) jackOff() {
	if !p.lineInMode.Load() {
		p.lineInOver()
	}
	if !p.lineInUp.Load() {
		p.apply(headphoneOff)
	}
}

// lineInPathOr is seq, the speaker's path, or while the jack is an input that path, which leaves the mute
// let go: the speaker's mutes the jack. Called with pathMu held.
func (p *Player) lineInPathOr(seq []kctl) []kctl {
	if !p.lineInUp.Load() {
		return seq
	}
	return slices.Concat(p.lineIn.up, p.lineIn.unmute)
}
