//go:build !dot && !spot && !panel

package buttons

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// The Smart Display's keys and switch come from their own pins: Vol+ from 42 (low while down), Vol-
// from gpio 576 (1 while down) and the microphone switch from 105, whose every move, either way, is one
// tap of the mute button. Where the switch is at start is not a move.
func TestTheSmartDisplayPinsAreItsButtons(t *testing.T) {
	// In a bubble, whose clock moves only when everything in it waits: a busy machine changes no times here.
	synctest.Test(t, func(t *testing.T) {
		defer func(f func(...int) (map[int]bool, error), v string) { ivyPins, ivyVolDownVal = f, v }(ivyPins, ivyVolDownVal)
		if layout.IvyMicPin != 105 || ivyVolUpPin != 42 {
			t.Fatalf("pins %d and %d, want 105 and 42", layout.IvyMicPin, ivyVolUpPin)
		}

		ivyVolDownVal = filepath.Join(t.TempDir(), "value")
		volDown := func(v string) {
			if err := os.WriteFile(ivyVolDownVal, []byte(v+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		volDown("0")

		var mu sync.Mutex
		levels := map[int]bool{42: true, 105: false} // Vol+ up, microphones muted
		ivyPins = func(pins ...int) (map[int]bool, error) {
			mu.Lock()
			defer mu.Unlock()
			got := map[int]bool{}
			for _, p := range pins {
				v, ok := levels[p]
				if !ok {
					t.Errorf("read pin %d, want only 42 and 105", p)
				}
				got[p] = v
			}
			return got, nil
		}
		set := func(pin int, high bool) {
			mu.Lock()
			defer mu.Unlock()
			levels[pin] = high
		}

		c := &Controller{}
		events := make(chan Event, 64)
		defer c.Events.Listen(func(e Event) { events <- e })()
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- pollIvy(ctx, c) }()
		defer func() {
			cancel()
			if err := <-done; err != nil {
				t.Errorf("pollIvy: %v", err)
			}
		}()

		quiet := func(when string) {
			t.Helper()
			select {
			case e := <-events:
				t.Fatalf("%s: got %v, want nothing", when, e)
			case <-time.After(5 * ivyPoll):
			}
		}
		tap := func(want Name) {
			t.Helper()
			select {
			case e := <-events:
				if e != (Event{Name: want, Kind: Tap}) {
					t.Fatalf("got %v, want a tap of %v", e, want)
				}
			case <-time.After(2 * time.Second):
				t.Fatalf("no tap of %v", want)
			}
		}

		quiet("at start, muted")
		set(105, true)
		tap(Mute)
		quiet("after unmuting")
		time.Sleep(doubleTap) // the next move is a gesture of its own
		set(105, false)
		tap(Mute)
		quiet("after muting")

		set(42, false)
		tap(VolumeUp)
		set(42, true)
		quiet("after Vol+")
		volDown("1")
		tap(VolumeDown)
		volDown("0")
		quiet("after Vol-")
	})
}
