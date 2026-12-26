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
			go func() { pump(ctx, "Spotify", r, c.lv, starts); close(ended) }()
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
