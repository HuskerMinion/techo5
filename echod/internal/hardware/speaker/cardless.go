package speaker

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
	"github.com/HuskerMinion/techo5/echod/internal/lib/spectrum"
)

// How often the card is tried again. Each try has the kernel say why it failed, so on a card that is
// broken for good they get far apart.
var (
	cardRetry    = 2 * time.Second
	cardRetryMax = 5 * time.Minute
)

// withoutCard is the write loop on a device whose card will not open: a dead amplifier, or a card that is
// late. What is queued goes to the sink (Bluetooth) at the pace a card would take it. With no sink nothing
// new is queued (accepts), and what was left runs out at the same pace.
//
// open, unless nil, is tried until it works, and the card it opened is made the player's here, in the
// goroutine that sets it up next. It reports whether that happened; false is ctx ending.
func (p *Player) withoutCard(ctx context.Context, open func() (heldCard, error)) bool {
	const every = time.Duration(period) * time.Second / Rate
	p.ring.Store(nil)

	// The tries are made beside the loop, since one can take seconds (the Panel's waits for the app). They
	// are not waited for: a card that opens once nobody is here to take it is closed again.
	cards := make(chan heldCard)
	trying, stop := context.WithCancel(ctx)
	defer stop()
	if open != nil {
		safe.Go("speaker card", func() { tryCard(trying, open, cards) })
	}

	buf := make([]byte, period*Channels*Bits/8)
	began := time.Now()
	next := began
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case c := <-cards:
			p.useCard(c)
			slog.Info("speaker: the sound card opened", "after", time.Since(began).Round(time.Second))
			return true
		case <-timer.C:
		}
		// Counted from the last period's time, not from now, so the pace holds. After a stall it starts
		// again rather than sending all that was missed at once.
		now := time.Now()
		if next = next.Add(every); now.Sub(next) > 4*every {
			next = now.Add(every)
		}
		timer.Reset(time.Until(next))

		p.driven, p.jackFilled = false, false
		p.fill(buf)
		spectrum.Speaker.PushStereo(buf)
		if s := p.sink.Load(); s != nil {
			s.push(buf)
		}
		p.written.Add(period)
	}
}

// tryCard tries open, further and further apart, until it works or ctx ends, and hands over the card.
func tryCard(ctx context.Context, open func() (heldCard, error), cards chan<- heldCard) {
	for wait := cardRetry; ; wait = min(2*wait, cardRetryMax) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		c, err := open()
		if errors.Is(err, ErrNoPlayback) {
			slog.Warn("speaker: no playback on this kernel; the card is not tried again", "err", err)
			return
		}
		if err != nil {
			slog.Debug("speaker: the sound card still cannot be opened", "err", err)
			continue
		}
		select {
		case cards <- c:
		case <-ctx.Done():
			c.close()
		}
		return
	}
}
