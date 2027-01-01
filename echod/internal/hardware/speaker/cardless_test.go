package speaker

import (
	"context"
	"encoding/binary"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// countSink counts the frames it is sent, and the samples in them that are not silence.
type countSink struct{ frames, loud atomic.Int64 }

func (c *countSink) Write(b []byte) (int, error) {
	c.frames.Add(int64(len(b) / (2 * Channels)))
	for i := 0; i+1 < len(b); i += 2 {
		if binary.LittleEndian.Uint16(b[i:]) != 0 {
			c.loud.Add(1)
		}
	}
	return len(b), nil
}
func (c *countSink) Pause() error  { return nil }
func (c *countSink) Resume() error { return nil }
func (c *countSink) Close() error  { return nil }

// fakeCard is a card's stream that says when it is closed.
type fakeCard struct{ closed chan struct{} }

func (f *fakeCard) Write(b []byte) (int, error) { return len(b), nil }
func (f *fakeCard) Delay() (int, error)         { return 0, nil }
func (f *fakeCard) Close() error                { close(f.closed); return nil }

// retryAfter sets the first retry for one test.
func retryAfter(t *testing.T, d time.Duration) {
	was := cardRetry
	cardRetry = d
	t.Cleanup(func() { cardRetry = was })
}

// noCard is a player whose card would not open.
func noCard() *Player {
	p := New()
	p.cardless = true
	p.SetVolume(VolumeSteps)
	return p
}

func loud(d time.Duration) []int16 {
	s := make([]int16, int(d*Rate/time.Second)*Channels)
	for i := range s {
		s[i] = 8000
	}
	return s
}

// A Bluetooth speaker gets everything that plays while the card cannot be opened, at the pace a card would
// take it (techo5-dot#267).
func TestASinkPlaysWithoutACard(t *testing.T) {
	retryAfter(t, time.Hour)
	for name, play := range map[string]func(p *Player){
		"reply":    func(p *Player) { p.Play(loud(5 * time.Second)) },
		"overlay":  func(p *Player) { p.Overlay(loud(5 * time.Second)) },
		"track":    func(p *Player) { p.Bed().Play(loud(5 * time.Second)) },
		"underlay": func(p *Player) { p.Underlay(loud(5 * time.Second)) },
		"bell":     func(p *Player) { p.Bell(VolumeSteps, 0.5, Note{Freq: 440, Ms: 5000}) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := noCard()
			s := &countSink{}
			p.SetSink(s, "test", Rate, Channels)
			play(p)
			ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
			defer cancel()
			began := time.Now()
			if p.withoutCard(ctx, nil) {
				t.Fatal("a card was said to open")
			}
			if s.loud.Load() == 0 {
				t.Fatal("the sink got no sound")
			}
			// Never faster than it plays; how much slower is the test machine's business.
			got := time.Duration(s.frames.Load()) * time.Second / Rate
			if most := time.Since(began) + 2*time.Duration(period)*time.Second/Rate; got > most {
				t.Errorf("the sink got %v of sound in %v", got, most)
			}
			if p.written.Load() == 0 {
				t.Error("the position stood still")
			}
		})
	}
}

// With neither a card nor a sink, sound is dropped rather than queued for ever, as it always was, and a
// closed player takes none even with a sink.
func TestNothingIsQueuedForNobody(t *testing.T) {
	p := noCard()
	p.Play(loud(time.Second))
	if p.Queued() != 0 {
		t.Errorf("queued %d with no card and no sink", p.Queued())
	}
	p.SetSink(&countSink{}, "test", Rate, Channels)
	p.Play(loud(time.Second))
	if p.Queued() == 0 {
		t.Error("nothing queued for the sink")
	}
	p.Drain()
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	p.Play(loud(time.Second))
	if p.Queued() != 0 {
		t.Errorf("queued %d on a closed player", p.Queued())
	}
}

// A card that was only late is the player's once it opens, and not before.
func TestALateCardIsTaken(t *testing.T) {
	retryAfter(t, time.Millisecond)
	p := noCard()
	card := &fakeCard{closed: make(chan struct{})}
	tries := 0
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if !p.withoutCard(ctx, func() (heldCard, error) {
		if tries++; tries < 4 {
			return heldCard{}, errors.New("late")
		}
		return heldCard{pb: card}, nil
	}) {
		t.Fatal("the card was not taken")
	}
	if pb, _ := p.device(); pb != playback(card) || p.cardless || tries != 4 {
		t.Errorf("held %v, cardless %v, tries %d", pb, p.cardless, tries)
	}
}

// Shutting down does not wait for a try under way, and the card it opens after that is closed.
func TestShutdownDoesNotWaitForTheCard(t *testing.T) {
	retryAfter(t, time.Millisecond)
	p := noCard()
	card := &fakeCard{closed: make(chan struct{})}
	started, finish := make(chan struct{}), make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan bool, 1)
	go func() {
		ended <- p.withoutCard(ctx, func() (heldCard, error) {
			close(started)
			<-finish
			return heldCard{pb: card}, nil
		})
	}()
	<-started
	cancel()
	select {
	case took := <-ended:
		if took {
			t.Error("a card was said to open")
		}
	case <-time.After(20 * time.Second):
		t.Fatal("it waited for the try")
	}
	close(finish)
	select {
	case <-card.closed:
	case <-time.After(20 * time.Second):
		t.Fatal("the late card was left open")
	}
	if pb, _ := p.device(); pb != nil {
		t.Error("the late card became the player's")
	}
}

// A kernel that turns out to have no playback device is not asked again.
func TestNoPlaybackIsNotTriedAgain(t *testing.T) {
	retryAfter(t, time.Millisecond)
	var tries atomic.Int64
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if noCard().withoutCard(ctx, func() (heldCard, error) { tries.Add(1); return heldCard{}, ErrNoPlayback }) {
		t.Error("a card was said to open")
	}
	if n := tries.Load(); n != 1 {
		t.Errorf("tried %d times", n)
	}
}
