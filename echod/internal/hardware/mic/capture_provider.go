package mic

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/HuskerMinion/techo5/echod/internal/asp"
)

// captureProvider is asp.Provider, or a stand-in in the tests.
type captureProvider interface {
	Read() ([]byte, error)
	Close() error
}

// providerOps is package asp's side of a provider, replaced in the tests.
var providerOps = struct {
	installed func() bool
	start     func(context.Context) (captureProvider, error)
	left      func() bool
	release   func() error
}{
	// Its blocks have one format, so only a board with these microphones and references can have one.
	installed: func() bool { return Mics == asp.ProviderMics && Refs == asp.ProviderRefs && asp.ProviderInstalled() },
	start: func(ctx context.Context) (captureProvider, error) {
		p, err := asp.StartProvider(ctx)
		if err != nil {
			return nil, err
		}
		return p, nil
	},
	left:    asp.ProviderLeft,
	release: asp.ReleaseProvider,
}

// onProvider tells the board that a provider's references are in use.
var onProvider = func() {}

// openProvider starts the provider if it is wanted, and returns nil where the board's own capture is to
// be opened. It fails if a provider's hardware cannot be freed first: on some boards a second reader of
// the microphones panics the kernel.
func (s *Source) openProvider() (capture, error) {
	for {
		ask, stopped, parent := s.providerSelected()
		if stopped {
			return nil, context.Canceled
		}
		if ask == 0 {
			break
		}
		c, err := startProviderCapture(parent, ask)
		if err == nil && s.keepProvider(c) {
			onProvider()
			slog.Info("capture provider running")
			return c, nil
		} else if err == nil { // another selection was made while it started
			c.attempt.cancel()
			_ = c.Close()
			continue
		}
		if parent.Err() != nil {
			return nil, context.Canceled // the next daemon cleans up
		}
		s.mu.Lock()
		s.denyProviderLocked(ask)
		s.mu.Unlock()
		slog.Warn("capture provider failed, back to the board's own capture", "err", err)
	}
	if providerOps.left() {
		if err := providerOps.release(); err != nil {
			return nil, fmt.Errorf("mic: the capture provider's hardware is not free: %w", err)
		}
	}
	return nil, nil
}

func (s *Source) providerSelected() (ask uint64, stopped bool, parent context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if parent = s.aspParent; parent == nil {
		parent = context.Background()
	}
	return s.providerAsk, s.aspStopped, parent
}

// askProviderLocked makes a new request for the provider, or with want unset takes the last one back.
func (s *Source) askProviderLocked(want bool) {
	s.providerAsk = 0
	if want {
		s.providerAsks++
		s.providerAsk = s.providerAsks
	}
}

// denyProviderLocked ends the request ask, unless a newer one has taken its place.
func (s *Source) denyProviderLocked(ask uint64) {
	if s.providerAsk == ask {
		s.providerAsk = 0
	}
}

// keepProvider makes c the current attempt if its request still stands.
func (s *Source) keepProvider(c *providerCapture) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.providerAsk != c.ask || s.aspStopped {
		return false
	}
	s.aspCurrent = c.attempt
	return true
}

func startProviderCapture(parent context.Context, ask uint64) (*providerCapture, error) {
	p, err := providerOps.start(parent)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	return &providerCapture{p: p, ask: ask, attempt: &aspAttempt{ctx: ctx, cancel: cancel}}, nil
}

// providerOf is the request a capture is for, 0 for the board's own.
func providerOf(c capture) uint64 {
	if p, ok := c.(*providerCapture); ok {
		return p.ask
	}
	return 0
}

// failProvider falls back to Built-in after the provider stopped by itself, until External is selected again.
func (s *Source) failProvider(p *providerCapture, err error) {
	s.mu.Lock()
	s.denyProviderLocked(p.ask)
	s.failASPLocked(p.attempt, fmt.Errorf("capture provider: %w", err), false)
	s.mu.Unlock()
	_ = s.Close()
}

// reopenForProvider has the supervisor reopen the capture if it is not the one asked for. While none is
// open there is nothing to do: open calls this last.
func (s *Source) reopenForProvider() {
	s.mu.Lock()
	s.devMu.Lock()
	pcm := s.pcm
	keep := pcm == nil || providerOf(pcm) == s.providerAsk
	if !keep {
		s.pcm = nil
		s.rewiring.Store(true)
	}
	s.devMu.Unlock()
	s.mu.Unlock()
	if keep {
		return
	}
	if err := pcm.Close(); err != nil {
		slog.Warn("closing the capture device", "err", err)
	}
}

// providerCapture turns the provider's blocks into the board's own frames, so everything measured on the
// microphones goes on as before, with the finished speech beside them.
type providerCapture struct {
	p       captureProvider
	ask     uint64 // the request it was started for
	attempt *aspAttempt
	speech  [asp.OutputBytes]byte
}

func (c *providerCapture) Read(raw []byte) (int, error) {
	frameBytes := Channels * Bits / 8 // not a constant on the Show
	if len(raw) != asp.ProviderFrames*frameBytes {
		return 0, errors.New("mic: a provider is read a whole frame at a time")
	}
	block, err := c.p.Read()
	if err != nil {
		return 0, err
	}
	for f := range asp.ProviderFrames {
		for ch := range min(Channels, asp.ProviderMics+asp.ProviderRefs) {
			copy(raw[f*frameBytes+3*ch:][:3], block[f*asp.ProviderStride+4*ch+1:]) // the upper 24 bits of 32
		}
	}
	copy(c.speech[:], block[asp.ProviderSpeechAt:])
	return len(raw), nil
}

// ReadWithNative cuts the finished speech with the microphones. It has no native block: a PCM helper is
// never used beside a provider.
func (c *providerCapture) ReadWithNative(raw []byte, policy func() bool, _ func(NativeBlock)) (int, bool, error) {
	n, err := c.Read(raw)
	if err != nil {
		return n, false, err
	}
	cut := policy()
	if cut {
		clear(raw)
		clear(c.speech[:])
	}
	return n, cut, nil
}

func (c *providerCapture) response() *aspResponse {
	return &aspResponse{attempt: c.attempt, pcm: c.speech[:]}
}

func (c *providerCapture) Close() error { return c.p.Close() }
