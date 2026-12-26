package streaming

import (
	"context"
	"encoding/binary"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
)

// librespot's stdout is written up to the last newline byte in the audio, so what arrives splits samples
// anywhere. Audio set aside after a track was taken must not leave the next one starting part way through
// a frame: every sample after it would be out of step, which is loud static (techo5-dot#120).
func TestATrackAfterAudioSetAsideStartsOnAWholeFrame(t *testing.T) {
	was, wasAside := play, setAside
	setAside = 5 * time.Second // long, so only a new start ends the setting aside
	t.Cleanup(func() { play, setAside = was, wasAside })
	// Each frame carries its number on the left, and on the right what only that number gives.
	right := func(l uint16) uint16 { return l*31 + 7 }
	frames := func(from, n int) []byte {
		b := make([]byte, 0, n*4)
		for i := from; i < from+n; i++ {
			b = binary.LittleEndian.AppendUint16(b, uint16(i))
			b = binary.LittleEndian.AppendUint16(b, right(uint16(i)))
		}
		return b
	}
	for _, c := range []struct {
		name  string
		lv    *level
		first int // bytes the first track is started by
		aside int // bytes set aside after it
	}{
		{"one byte over", nil, 400, 401},
		{"two bytes over", nil, 400, 402},
		{"three bytes over", nil, 400, 403},
		{"whole frames", nil, 400, 400},
		{"split at the first track", nil, 401, 400},
		{"with a level", newLevel(), 401, 402},
	} {
		t.Run(c.name, func(t *testing.T) {
			var mu sync.Mutex
			var started []media.PCMSource
			play = func(name string, src media.PCMSource, rate, channels int) {
				mu.Lock()
				started = append(started, src)
				mu.Unlock()
			}
			track := func(i int) media.PCMSource {
				mu.Lock()
				defer mu.Unlock()
				if len(started) <= i {
					return nil
				}
				return started[i]
			}
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer w.Close()
			ctx, cancel := context.WithCancel(context.Background())
			starts := &startCount{}
			ended := make(chan struct{})
			go func() { pump(ctx, "Spotify", &pipe{File: r}, c.lv, starts); close(ended) }()
			t.Cleanup(func() {
				cancel()
				r.Close()
				<-ended
			})

			sent := frames(0, 4000)
			w.Write(sent[:c.first])
			waitUntil(t, func() bool { return track(0) != nil })
			track(0).Close()
			time.Sleep(20 * time.Millisecond) // the pump is setting aside now
			w.Write(sent[c.first : c.first+c.aside])
			time.Sleep(50 * time.Millisecond)
			starts.start()
			// The read that was waiting takes this piece with it, and ends where the piece does.
			at := c.first + c.aside
			w.Write(sent[at : at+400])
			time.Sleep(50 * time.Millisecond)
			w.Write(sent[at+400:])
			waitUntil(t, func() bool { return track(1) != nil })

			src, got := track(1), []byte(nil)
			buf := make([]byte, 64)
			for len(got) < 200 {
				_ = src.SetReadDeadline(time.Now().Add(2 * time.Second))
				n, err := src.Read(buf)
				got = append(got, buf[:n]...)
				if err != nil {
					t.Fatalf("after %d bytes: %v", len(got), err)
				}
			}
			src.Close()
			for i := 0; i+4 <= len(got); i += 4 {
				l, r := binary.LittleEndian.Uint16(got[i:]), binary.LittleEndian.Uint16(got[i+2:])
				if r != right(l) {
					t.Fatalf("frame %d of the new track is out of step: % x", i/4, got[i:i+4])
				}
			}
		})
	}
}

// playedInto has play send each track started to the channel it returns.
func playedInto(t *testing.T) chan media.PCMSource {
	was, wasAside := play, setAside
	started := make(chan media.PCMSource, 16)
	play = func(name string, src media.PCMSource, rate, channels int) { started <- src }
	t.Cleanup(func() { play, setAside = was, wasAside })
	return started
}

func nextTrack(t *testing.T, started chan media.PCMSource) media.PCMSource {
	t.Helper()
	select {
	case src := <-started:
		return src
	case <-time.After(3 * time.Second):
		t.Fatal("no track started")
		return nil
	}
}

// A track closed while its read waits lets the pipe go at once, and takes nothing of what comes next.
func TestAClosedTrackLeavesTheNextOneWhole(t *testing.T) {
	started := playedInto(t)
	setAside = 300 * time.Millisecond // long enough to tell a read let go from one that waits it out
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan struct{})
	go func() { pump(ctx, "AirPlay", &pipe{File: r}, nil, nil); close(ended) }()
	defer func() { cancel(); w.Close(); <-ended; r.Close() }()
	for i := range 12 {
		piece := []byte{byte(i), 1, 2, 3, 4, 5, 6, 7}
		w.Write(piece)
		src := nextTrack(t, started)
		got := make([]byte, 64)
		if n, err := src.Read(got); err != nil || string(got[:n]) != string(piece) {
			t.Fatalf("track %d began % x (%v), want % x", i, got[:n], err, piece)
		}
		over := make(chan error, 1)
		go func() { _, err := src.Read(make([]byte, 64)); over <- err }()
		if i%2 == 0 {
			time.Sleep(time.Millisecond) // as often as not the read is waiting already
		}
		src.Close()
		_ = src.SetReadDeadline(time.Now()) // late, and no longer its to set
		select {
		case err := <-over:
			if err == nil {
				t.Fatalf("track %d read on after it was closed", i)
			}
		case <-time.After(150 * time.Millisecond):
			t.Fatalf("track %d's read still waits after it was closed", i)
		}
		time.Sleep(400 * time.Millisecond) // quiet, so what comes next is a track of its own
	}
}

// A program that died part way through a sample leaves the one started after it in step, in a track that
// plays on through it: whether its read was waiting or the audio was still in the pipe, and past several.
func TestAProgramThatDiedMidSampleLeavesTheNextInStep(t *testing.T) {
	// What each program sends, and what is heard of it: the frame it left unfinished, finished with silence.
	pieces := [][]byte{{1, 2, 3, 4, 5}, {11, 12, 13, 14, 15, 16}, {21, 22, 23}, {31, 32, 33, 34, 35, 36, 37, 38}}
	var want []byte
	for _, b := range pieces {
		want = append(want, b...)
		want = append(want, make([]byte, (4-len(b)%4)%4)...)
	}
	for _, waiting := range []bool{true, false} {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		p := &pipe{File: r}
		src := &pipeSource{f: p, done: make(chan struct{})}
		_ = src.SetReadDeadline(time.Now().Add(3 * time.Second))
		heard := make(chan []byte, 1)
		listen := func() {
			var got []byte
			for buf := make([]byte, 64); len(got) < len(want); {
				n, err := src.Read(buf)
				got = append(got, buf[:n]...)
				if err != nil {
					break
				}
			}
			heard <- got
		}
		if waiting {
			go listen()
		}
		for _, b := range pieces {
			p.restarted()
			w.Write(b)
			if waiting {
				time.Sleep(10 * time.Millisecond)
			}
		}
		if !waiting {
			go listen()
		}
		if got := <-heard; string(got) != string(want) {
			t.Errorf("waiting %v: heard % x, want % x", waiting, got, want)
		}
		r.Close()
		w.Close()
	}
}

// Several programs that died mid-sample, all still in the pipe as one read could take them: each leaves the
// next in step, however large the reader's buffer is, and whatever room it has to spare.
func TestProgramsThatDiedMidSampleInOneRead(t *testing.T) {
	for _, size := range []int{4, 5, 8, 9, 64, 4096, 16384, 32768} {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		p := &pipe{File: r}
		var want []byte
		for i, n := range []int{max(size-11, 1), 5, 1, 5, 9, 8} {
			b := make([]byte, n)
			for j := range b {
				b[j] = byte(i + 1)
			}
			p.restarted()
			w.Write(b)
			want = append(want, b...)
			want = append(want, make([]byte, (4-n%4)%4)...)
		}
		w.Close()
		var got []byte
		for buf := make([]byte, size); ; {
			n, into, err := p.take(buf, time.Now().Add(3*time.Second))
			if n > 0 && into != len(got)%4 {
				t.Errorf("a buffer of %d: a read %d bytes in says it begins %d into a frame", size, len(got), into)
			}
			got = append(got, buf[:max(n, 0)]...)
			if err != nil {
				break
			}
		}
		if string(got) != string(want) {
			t.Errorf("a buffer of %d: heard %d bytes, want %d, or not the same ones", size, len(got), len(want))
		}
		r.Close()
	}
}
