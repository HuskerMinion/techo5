package speaker

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/android/prop"
	"github.com/HuskerMinion/techo5/echod/internal/lib/alsa"
)

const (
	acquireRetry    = 250 * time.Millisecond
	acquireAttempts = 8
)

// ErrNoPlayback is what opening says on a board whose kernel has no playback yet: a 2nd gen Show 5 on 6.18
// whose device tree names no speaker codec (trial DTBs drop amzn,dac-codec), so the card is capture-only.
// It is not a fault, so Start answers it with a held-nothing Player
// rather than an error the supervisor would retry for ever.
var ErrNoPlayback = errors.New("speaker: this kernel has no playback device yet")

// Start takes the playback device, off Android if it got there first.
//
// mediaserver retries the open and wins it within a few hundred milliseconds of echod releasing,
// so a restart can leave us with no speaker. Stopping the service releases it; it is started again
// either way, because leaving it down trips the framework watchdog.
func (p *Player) Start(context.Context) error {
	err := p.open()
	if errors.Is(err, ErrNoPlayback) {
		slog.Warn("no playback on this kernel: the speaker stays silent and idle", "err", err)
		p.devMu.Lock()
		p.noPlayback = true
		p.devMu.Unlock()
		return nil
	}
	if err == nil || !errors.Is(err, alsa.ErrBusy) {
		return err
	}

	slog.Warn("playback device busy, stopping "+MediaService+" to take it", "err", err)
	if err := prop.Stop(MediaService); err != nil {
		return err
	}
	defer func() {
		if err := prop.Start(MediaService); err != nil {
			slog.Error("restarting "+MediaService+" failed", "err", err)
		}
	}()

	for range acquireAttempts {
		time.Sleep(acquireRetry)

		err = p.open()
		if err == nil {
			slog.Info("playback device acquired")
			return nil
		}
		if !errors.Is(err, alsa.ErrBusy) {
			return err
		}
	}
	return err
}

// Acquire is New and Start together, for a tool that wants the speaker for the length of one command.
// The supervised path holds the Player from the start and lets the service take the device.
func Acquire() (*Player, error) {
	p := New()
	if err := p.Start(context.Background()); err != nil {
		return nil, err
	}
	return p, nil
}
