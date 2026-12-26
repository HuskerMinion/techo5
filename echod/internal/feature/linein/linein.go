// Package linein plays what a device on an AUX cable sends into the jack, on a board whose jack is an
// input too (speaker.HasLineIn), while the Audio output choice says it is one. It is received audio like a
// phone's over Bluetooth: it takes the speaker when it starts, a voice turn ducks it, and the volume, pause
// and stop are the media player's.
package linein

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"sync/atomic"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/internal/lib/alsa"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
	"github.com/HuskerMinion/techo5/echod/internal/service"
)

func init() {
	if !speaker.HasLineIn {
		return
	}
	component.Register(component.Device, &Feature{}, component.Order(71),
		component.Supervise(service.Restart(2*time.Second, 30*time.Second)))
}

const (
	frame = speaker.Channels * 2
	piece = speaker.LineInPeriod * frame // one read, 20 ms

	// look is how often the choice and the plug are looked at, and lookPieces the same in reads.
	look       = 500 * time.Millisecond
	lookPieces = 25

	// settlePieces is what is thrown away after the mute is let go: its click, and the filter settling.
	settlePieces = 10

	// idlePieces is how long an input just opened is listened to before the log says how loud it is (10 s):
	// what a cable that plays by itself, or a device too quiet to be heard, is told by.
	idlePieces = 500

	// retryMost is the longest wait between tries at an input that does not open.
	retryMost = time.Minute
)

// Feature is the jack's line in.
type Feature struct{}

// Name is how it appears in the log.
func (*Feature) Name() string { return "linein" }

// Run opens the input while it is wanted, and plays it while something sounds on it.
func (*Feature) Run(ctx context.Context) error {
	f := &feed{play: func(src media.PCMSource) {
		// Aside: taking the speaker from a remote can take longer than the card's ring holds.
		safe.Go("line in", func() { media.Get().PlayReceived(media.LineInName, src, speaker.Rate, speaker.Channels) })
	}}
	media.TellPending(media.LineInName, f.pending)

	wait := look
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
		if !speaker.Get().LineInWanted() {
			wait = look
			continue
		}
		in, err := speaker.Get().OpenLineIn()
		if err == nil {
			slog.Info("line in: the jack is an input")
			wait = look
			err = f.listen(ctx, in, speaker.Get().LineInWanted)
			f.stop()
			_ = in.Close()
			slog.Info("line in: the input is closed")
		}
		if err != nil && !errors.Is(err, speaker.ErrLineInOver) {
			wait = min(2*wait, retryMost)
			slog.Warn("line in failed; trying again", "in", wait, "err", err)
		}
	}
}

// reader is the open input.
type reader interface{ Read([]byte) (int, error) }

// listen reads in until ctx is done, it is not wanted, or it fails.
func (f *feed) listen(ctx context.Context, in reader, wanted func() bool) error {
	f.hears = hears{}
	f.recent = f.recent[:0]
	buf := make([]byte, piece)
	var loudest float32
	for n := 1; ctx.Err() == nil; n++ {
		if n%lookPieces == 0 && !wanted() {
			return nil
		}
		got, err := in.Read(buf)
		if errors.Is(err, alsa.ErrOverrun) {
			slog.Debug("line in: audio lost, read too late")
			continue
		}
		if err != nil {
			return err
		}
		if n <= settlePieces {
			f.hears.peak(buf[:got])
			continue
		}
		f.take(buf[:got])
		loudest = max(loudest, f.hears.last)
		if n == idlePieces {
			slog.Info("line in: heard so far", "peak", int(loudest), "starts_at", startLevel, "playing", f.hears.on)
		}
	}
	return nil
}

const (
	// cushion is how much audio is kept queued ahead of the speaker, so that a read a little late is not a
	// gap: what is heard is late by that and the card's ring.
	cushion = 6 * piece

	// shortQueue is a queue that has just been empty, and longQueue one so long that what is heard is late
	// for nothing (audio held while the amplifier woke).
	shortQueue = 25 * time.Millisecond
	longQueue  = 400 * time.Millisecond

	// refillPieces is how many reads there are at least between one cushion put back and the next: enough
	// for the player to have said what became of it. One put while a reply or a pause holds the track up is
	// dropped, so the wait is short, for the next to be there when the track goes on.
	refillPieces = 5

	// putWait bounds a write to a player that is not reading. The card's ring is ten times that.
	putWait = 5 * time.Millisecond
)

// feed hands what the input hears to the player while something sounds on it.
//
// The input and the speaker keep the same pace (speaker/linein_laser.go), so the queue neither drains nor
// grows by itself. A reply empties it on purpose, though, and it would start again with nothing in hand:
// the cushion is put back then, as silence.
type feed struct {
	play   func(media.PCMSource)
	hears  hears
	recent []byte // the last of what was heard, up to cushion

	// out is the player's end of the audio, nil while it has none: nothing sounds, or it let go of it. A
	// pipe is what the player reads its other sources by, and a write of a piece to one is all or nothing.
	out *os.File

	short, long atomic.Bool // the queue as the player last told it
	since       int         // reads since the cushion was last put back
}

// pending is the player saying how long until the newest of the audio is heard (media.TellPending).
func (f *feed) pending(d time.Duration) {
	queued := d - speaker.OutputLatency
	f.short.Store(queued < shortQueue)
	f.long.Store(queued > longQueue)
}

// take is one read of the input.
func (f *feed) take(b []byte) {
	turned := f.hears.take(b)
	f.since++
	f.recent = append(f.recent, b...)
	if over := len(f.recent) - cushion; over > 0 {
		f.recent = append(f.recent[:0], f.recent[over:]...)
	}
	switch {
	case turned && f.hears.on:
		f.start()
	case turned:
		f.stop()
	case f.out == nil:
		// Silent, or something else took the speaker: it is not taken back until this stops and starts.
	case f.long.Swap(false):
		// Dropped, to be heard sooner again.
	case f.short.Swap(false) && f.since >= refillPieces:
		f.since = 0
		f.put(make([]byte, cushion))
		f.put(b)
	default:
		f.put(b)
	}
}

// start gives the player a new source, beginning with the moments that said something plays.
func (f *feed) start() {
	r, w, err := os.Pipe()
	if err != nil {
		slog.Warn("line in: no pipe to the player", "err", err)
		return
	}
	f.stop()
	f.out, f.since = w, 0
	f.short.Store(false)
	f.long.Store(false)
	f.play(r)
	f.put(f.recent)
}

// stop ends the player's source, and its track with it.
func (f *feed) stop() {
	if f.out != nil {
		_ = f.out.Close()
		f.out = nil
	}
}

// put writes b to the player a piece at a time. One it does not take in time is dropped, and a player that
// has let go of the source is done with.
func (f *feed) put(b []byte) {
	for len(b) > 0 && f.out != nil {
		n := min(len(b), piece)
		_ = f.out.SetWriteDeadline(time.Now().Add(putWait))
		if _, err := f.out.Write(b[:n]); err != nil && !errors.Is(err, os.ErrDeadlineExceeded) {
			f.stop()
		}
		b = b[n:]
	}
}
