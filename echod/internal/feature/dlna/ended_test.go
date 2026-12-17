package dlna

import (
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type closer struct {
	closes atomic.Int32
	done   chan struct{}
}

func (c *closer) Close() error {
	if c.closes.Add(1) == 1 && c.done != nil {
		close(c.done)
	}
	return nil
}

// A read disarms the deadline that came before it, so a pause of any length after it does not close
// the song; the stream running out says so, once it does.
func TestTheSourceSaysWhenItRanOut(t *testing.T) {
	body := &closer{}
	ended := 0
	s := newSource(strings.NewReader("abc"), body, func() { ended++ })
	// Far enough out that a loaded run cannot see the timer expire before Read disarms it.
	_ = s.SetReadDeadline(time.Now().Add(time.Hour))
	s.mu.Lock()
	timer, arm := s.timer, s.arm
	s.mu.Unlock()
	if timer == nil {
		t.Fatal("SetReadDeadline did not arm a timer")
	}
	defer timer.Stop()
	buf := make([]byte, 8)
	if n, err := s.Read(buf); n != 3 || err != nil {
		t.Fatalf("read = %d, %v", n, err)
	}
	s.mu.Lock()
	stillArmed := s.timer != nil
	s.mu.Unlock()
	if stillArmed || timer.Stop() {
		t.Fatal("read did not stop its deadline timer")
	}
	// Even if the timer had already gone off just as Read finished, its stale callback must not
	// close the song.
	s.expired(arm)
	if body.closes.Load() != 0 {
		t.Fatal("the deadline of a finished read closed the song")
	}
	if ended != 0 {
		t.Fatal("ended before the end")
	}
	if _, err := s.Read(buf); !errors.Is(err, io.EOF) {
		t.Fatalf("read at the end = %v", err)
	}
	if ended != 1 {
		t.Fatalf("ended told %d times", ended)
	}

	// An active deadline that passes without a read finishing closes the song once, even if Close
	// also runs.
	stalled := &closer{done: make(chan struct{})}
	s2 := newSource(strings.NewReader("abc"), stalled, nil)
	_ = s2.SetReadDeadline(time.Now().Add(-time.Second))
	select {
	case <-stalled.done:
	case <-time.After(5 * time.Second):
		t.Fatal("an expired deadline did not close the song")
	}
	_ = s2.Close()
	if got := stalled.closes.Load(); got != 1 {
		t.Fatalf("stalled body closed %d times, want 1", got)
	}
}

// A song stopped from elsewhere (the screen, a station) is not an end to go on to the next song from;
// one whose stream ran out is.
func TestOnlyARunOutSongHasEnded(t *testing.T) {
	f := &Feature{}
	f.r.f = f
	r := &f.r
	r.cur = song{uri: "http://192.0.2.10/song.flac", title: "Winding Road"}
	r.gen, r.state = 3, stPlaying
	r.sync()
	if r.ended || r.state != stStopped {
		t.Errorf("stopped from elsewhere: ended %v, state %s", r.ended, r.state)
	}
	r.state, r.endedGen = stPlaying, 3
	r.sync()
	if !r.ended {
		t.Error("a song that ran out has not ended")
	}
	// A new song set clears it: the old end is not the new song's.
	if err := r.set("http://192.0.2.10/other.flac", "", "test"); err != nil {
		t.Fatal(err)
	}
	if r.ended || r.state != stStopped || r.cur.uri != "http://192.0.2.10/other.flac" {
		t.Errorf("after a new song: ended %v, state %s, uri %s", r.ended, r.state, r.cur.uri)
	}
}
