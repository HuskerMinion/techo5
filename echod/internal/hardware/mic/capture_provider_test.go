package mic

import (
	"context"
	"encoding/binary"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/asp"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/service"
)

// fakeProvider sends one value until it is broken or closed.
type fakeProvider struct {
	value  int16
	dead   chan struct{}
	closed atomic.Bool
}

func (p *fakeProvider) Read() ([]byte, error) {
	select {
	case <-p.dead:
		return nil, errors.New("gone")
	default:
	}
	if p.closed.Load() {
		return nil, errors.New("closed")
	}
	return providerBlock(func(_, ch int) int { return int(p.value) * min(ch/8, 1) }), nil
}

func (p *fakeProvider) Close() error { p.closed.Store(true); return nil }

// providerBlock is a block whose samples are value's, in 16 bits: channels 0 to 7, and the speech as 8.
func providerBlock(value func(frame, ch int) int) []byte {
	b := make([]byte, asp.ProviderSpeechAt+asp.OutputBytes)
	for f := range asp.ProviderFrames {
		for ch := range 8 {
			binary.LittleEndian.PutUint32(b[f*asp.ProviderStride+4*ch:], uint32(int32(value(f, ch)))<<16)
		}
		binary.LittleEndian.PutUint16(b[asp.ProviderSpeechAt+2*f:], uint16(int16(value(f, 8))))
	}
	return b
}

// providerCalls records what the Source asks of the provider.
type providerCalls struct {
	started, released int
	left              bool // a provider ran and was not released
	last              *fakeProvider
	startErr, freeErr error
}

func providerTestSource(t *testing.T) (*Source, *providerCalls) {
	t.Helper()
	old, c := providerOps, &providerCalls{}
	providerOps.installed = func() bool { return true }
	providerOps.start = func(context.Context) (captureProvider, error) {
		c.started++
		c.left = true
		if c.startErr != nil {
			return nil, c.startErr
		}
		c.last = &fakeProvider{value: 1234, dead: make(chan struct{})}
		return c.last, nil
	}
	providerOps.left = func() bool { return c.left }
	providerOps.release = func() error { c.released++; c.left = c.freeErr != nil; return c.freeErr }
	s := New()
	s.BindASP(context.Background())
	t.Cleanup(func() { s.StopASP(); s.WaitASP(); _ = s.Close(); providerOps = old })
	return s, c
}

// openForTest is open without the board. It reports whether a provider was opened.
func openForTest(t *testing.T, s *Source) bool {
	t.Helper()
	pcm, err := s.openProvider()
	if err != nil {
		t.Fatal(err)
	}
	s.devMu.Lock()
	s.pcm = pcm
	s.devMu.Unlock()
	return pcm != nil
}

// runUntilExternal runs the capture until a listener gets the provider's speech.
func runUntilExternal(t *testing.T, s *Source) <-chan error {
	t.Helper()
	frames, stop := s.Listen("test")
	defer stop()
	ended := make(chan error, 1)
	go func() { ended <- s.Run(context.Background()) }()
	if f := <-frames; len(f) != FrameSamples || f[0] != 1234 {
		t.Fatalf("the listener got %v...", f[:1])
	}
	if s.ActiveASP() != config.ASPExternal {
		t.Fatal("External is not reported active")
	}
	return ended
}

func TestProviderDiesAndTheBoardTakesOver(t *testing.T) {
	s, c := providerTestSource(t)
	s.SetASP(config.ASPExternal)
	if !openForTest(t, s) {
		t.Fatal("the provider was not opened")
	}
	ended := runUntilExternal(t, s)
	close(c.last.dead)
	if err := <-ended; !errors.Is(err, service.ErrRestart) {
		t.Fatalf("Run ended with %v, want a restart", err)
	}
	if s.ActiveASP() != config.ASPBuiltin || s.SelectedASP() != config.ASPExternal {
		t.Errorf("active %v, selected %v", s.ActiveASP(), s.SelectedASP())
	}
	if !c.last.closed.Load() {
		t.Error("the dead provider was not closed")
	}
	if openForTest(t, s) || c.released != 1 || c.started != 1 {
		t.Errorf("after the failure: started %d, released %d times", c.started, c.released)
	}
	if openForTest(t, s); c.released != 1 {
		t.Error("released again with nothing run since")
	}
	s.SetASP(config.ASPBuiltin)
	s.SetASP(config.ASPExternal)
	if !openForTest(t, s) || c.started != 2 {
		t.Error("selecting External again did not try again")
	}
}

func TestSelectingBuiltinGivesTheHardwareBackFirst(t *testing.T) {
	s, c := providerTestSource(t)
	s.SetASP(config.ASPExternal)
	openForTest(t, s)
	ended := runUntilExternal(t, s)
	s.SetASP(config.ASPBuiltin)
	if err := <-ended; !errors.Is(err, service.ErrRestart) {
		t.Fatalf("Run ended with %v, want a restart", err)
	}
	if !c.last.closed.Load() || s.ActiveASP() != config.ASPBuiltin {
		t.Error("the provider still runs")
	}
	if openForTest(t, s) || c.released != 1 {
		t.Errorf("released %d times before the board's own capture", c.released)
	}
}

func TestProviderThatCannotStart(t *testing.T) {
	s, c := providerTestSource(t)
	c.startErr = errors.New("no")
	s.SetASP(config.ASPExternal)
	if openForTest(t, s) || c.released != 1 || s.ActiveASP() != config.ASPBuiltin {
		t.Errorf("released %d times, active %v", c.released, s.ActiveASP())
	}
}

// Nothing may open the board's capture while the provider's hardware may still be running.
func TestHardwareNotGivenBackOpensNothing(t *testing.T) {
	s, c := providerTestSource(t)
	c.left, c.freeErr = true, errors.New("still running") // from an earlier daemon
	if pcm, err := s.openProvider(); err == nil || pcm != nil {
		t.Fatalf("got %v, %v", pcm, err)
	}
	c.freeErr = nil
	if openForTest(t, s) || c.released != 2 {
		t.Errorf("released %d times, want another try", c.released)
	}
}

// With Built-in selected, an installed provider does not run.
func TestBuiltinRunsNoProvider(t *testing.T) {
	s, c := providerTestSource(t)
	c.freeErr = errors.New("a provider that cannot even clean up")
	if openForTest(t, s) || c.started != 0 || c.released != 0 {
		t.Errorf("started %d, released %d times", c.started, c.released)
	}
}

func TestBuiltinSelectedWhileTheProviderStarts(t *testing.T) {
	s, c := providerTestSource(t)
	start := providerOps.start
	providerOps.start = func(ctx context.Context) (captureProvider, error) {
		s.SetASP(config.ASPBuiltin)
		return start(ctx)
	}
	s.SetASP(config.ASPExternal)
	if openForTest(t, s) || !c.last.closed.Load() || c.released != 1 {
		t.Errorf("the provider was kept, or its hardware not freed (released %d times)", c.released)
	}
}

// boardCapture stands in for the board's capture.
type boardCapture struct{ closed atomic.Bool }

func (c *boardCapture) Read([]byte) (int, error) { return 0, errors.New("closed") }
func (c *boardCapture) Close() error             { c.closed.Store(true); return nil }

func TestExternalSelectedWhileTheBoardOpens(t *testing.T) {
	s, c := providerTestSource(t)
	if openForTest(t, s) {
		t.Fatal("a provider was opened for Built-in")
	}
	s.SetASP(config.ASPExternal) // nothing is open yet, so nothing is closed
	board := &boardCapture{}
	s.devMu.Lock()
	s.pcm = board
	s.devMu.Unlock()
	s.reopenForProvider() // open calls this last
	if !board.closed.Load() {
		t.Fatal("the board's capture was kept")
	}
	if err := s.Run(context.Background()); !errors.Is(err, service.ErrRestart) {
		t.Fatalf("Run ended with %v, want a restart", err)
	}
	if !openForTest(t, s) || c.started != 1 {
		t.Error("the provider was not opened after all")
	}
}

// After the provider failed, selecting Built-in does not reopen the board's capture.
func TestSelectionThatChangesNothingKeepsTheCapture(t *testing.T) {
	s, c := providerTestSource(t)
	c.startErr = errors.New("no")
	s.SetASP(config.ASPExternal)
	openForTest(t, s)
	board := &boardCapture{}
	s.devMu.Lock()
	s.pcm = board
	s.devMu.Unlock()
	if s.SetASP(config.ASPBuiltin); board.closed.Load() {
		t.Error("the board's capture was closed")
	}
}

func TestProviderFillsTheBoardsFrame(t *testing.T) {
	value := func(f, ch int) int { return -100*(ch+1) + f%50 }
	c := &providerCapture{p: blockProvider(providerBlock(value))}
	frameBytes := Channels * Bits / 8
	raw := make([]byte, FrameSamples*frameBytes)
	if _, err := c.Read(raw); err != nil {
		t.Fatal(err)
	}
	for _, f := range []int{0, 7, FrameSamples - 1} {
		for ch := range min(Channels, 8) {
			o := f*frameBytes + 3*ch // 24 bits
			if got := int(int16(binary.LittleEndian.Uint16(raw[o+1:]))); got != value(f, ch) || raw[o] != 0 {
				t.Errorf("frame %d, channel %d: %d, want %d", f, ch, got, value(f, ch))
			}
		}
		if got := int(int16(binary.LittleEndian.Uint16(c.response().pcm[2*f:]))); got != value(f, 8) {
			t.Errorf("frame %d, speech: %d, want %d", f, got, value(f, 8))
		}
	}
	if _, err := c.Read(raw[1:]); err == nil {
		t.Error("read less than a frame")
	}
}

type blockProvider []byte

func (p blockProvider) Read() ([]byte, error) { return p, nil }
func (p blockProvider) Close() error          { return nil }

func TestProviderIsCutWithTheMicrophones(t *testing.T) {
	c := &providerCapture{p: blockProvider(providerBlock(func(int, int) int { return 1234 }))}
	raw := make([]byte, FrameSamples*Channels*Bits/8)
	for _, cut := range []bool{false, true} {
		if _, got, err := c.ReadWithNative(raw, func() bool { return cut }, nil); err != nil || got != cut {
			t.Fatal(got, err)
		}
		if silent := allZero(raw) && allZero(c.response().pcm); silent != cut {
			t.Errorf("cut %v: silent %v", cut, silent)
		}
	}
}

func allZero(b []byte) bool {
	for _, v := range b {
		if v != 0 {
			return false
		}
	}
	return true
}

// between runs f after the provider's next successful start and before the Source looks at its request again.
func between(c *providerCalls, f func()) {
	start := providerOps.start
	providerOps.start = func(ctx context.Context) (captureProvider, error) {
		p, err := start(ctx)
		providerOps.start = start
		f()
		return p, err
	}
}

func reselect(s *Source) {
	s.SetASP(config.ASPBuiltin)
	s.SetASP(config.ASPExternal)
}

func TestExternalSelectedAgainWhileTheProviderStarts(t *testing.T) {
	s, c := providerTestSource(t)
	s.SetASP(config.ASPExternal)
	var first *fakeProvider
	between(c, func() { first = c.last; reselect(s) })
	if !openForTest(t, s) || c.started != 2 || !first.closed.Load() || c.last.closed.Load() {
		t.Fatalf("started %d times", c.started)
	}
	runUntilExternal(t, s)
}

func TestExternalSelectedAgainWhileTheProviderFailsToStart(t *testing.T) {
	s, c := providerTestSource(t)
	s.SetASP(config.ASPExternal)
	c.startErr = errors.New("no")
	between(c, func() { c.startErr = nil; reselect(s) })
	if !openForTest(t, s) || c.started != 2 {
		t.Errorf("the new request was lost (started %d times)", c.started)
	}
}

func TestExternalSelectedAgainAsTheProviderDies(t *testing.T) {
	s, c := providerTestSource(t)
	s.SetASP(config.ASPExternal)
	openForTest(t, s)
	dead := s.device().(*providerCapture)
	reselect(s)
	s.failProvider(dead, errors.New("gone")) // its read had failed before
	if !openForTest(t, s) || c.started != 2 {
		t.Errorf("the new request was lost (started %d times)", c.started)
	}
}

// The provider runs, but its attempt was canceled before open could store it.
func TestExternalSelectedAgainBeforeTheProviderIsStored(t *testing.T) {
	s, c := providerTestSource(t)
	s.SetASP(config.ASPExternal)
	pcm, err := s.openProvider()
	if err != nil || pcm == nil {
		t.Fatal(pcm, err)
	}
	reselect(s)
	s.devMu.Lock()
	s.pcm = pcm
	s.devMu.Unlock()
	s.reopenForProvider() // open calls this last
	if !c.last.closed.Load() || s.device() != nil {
		t.Fatal("a provider whose speech is refused was kept")
	}
	if err := s.Run(context.Background()); !errors.Is(err, service.ErrRestart) {
		t.Fatalf("Run ended with %v, want a restart", err)
	}
	if !openForTest(t, s) {
		t.Fatal("the provider was not started again")
	}
	runUntilExternal(t, s)
}

// The gain is the provider's while it runs, so another setting must not move what the room is measured against.
func TestGainSetUnderAProviderIsLeftForTheBoard(t *testing.T) {
	t.Cleanup(config.UseWithRestore(filepath.Join(t.TempDir(), "state.json")))
	s, _ := providerTestSource(t)
	once.Do(func() {})
	old := shared
	shared = s
	t.Cleanup(func() { shared = old })
	s.SetASP(config.ASPExternal)
	openForTest(t, s)
	s.atGain(20)
	before := s.leveler.least.Load()
	if err := SetGain(0); err != nil {
		t.Fatal(err)
	}
	if config.Get().Microphone.Gain != 0 || s.leveler.least.Load() != before {
		t.Error("the setting was not saved, or taken for the provider's gain")
	}
	if s.atGain(0); s.leveler.least.Load() == before {
		t.Error("the gain makes no difference here, so this test shows nothing")
	}
}
