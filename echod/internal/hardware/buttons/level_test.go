package buttons

import (
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestAHoldIsCheckedAgainstTheLevel(t *testing.T) {
	// In a bubble, whose clock moves only when everything in it waits: a busy machine changes no times here.
	synctest.Test(t, func(t *testing.T) {
		was := isUp
		t.Cleanup(func() { isUp = was })

		for _, test := range []struct {
			name string
			up   bool
			want Kind
		}{
			{"the button is down", false, Hold},
			{"the release was missed", true, Tap},
		} {
			isUp = func(Name) bool { return test.up }
			c := &Controller{}
			var mu sync.Mutex
			var heard []Kind
			c.Events.Listen(func(e Event) {
				mu.Lock()
				defer mu.Unlock()
				heard = append(heard, e.Kind)
			})
			press := c.pressed(Mute)
			time.Sleep(LongPress + 100*time.Millisecond)
			if down, _ := c.Pressed(Mute); down == test.up {
				t.Errorf("%s: pressed %v", test.name, down)
			}

			mu.Lock()
			if want := []Kind{test.want}; !slices.Equal(heard, want) {
				t.Errorf("%s: heard %v, want %v", test.name, heard, want)
			}
			mu.Unlock()

			// The kernel's release can still come, with the next press.
			next := c.pressed(Mute)
			c.released(Mute, press)
			if down, _ := c.Pressed(Mute); !down {
				t.Errorf("%s: the late release ended the next press", test.name)
			}
			c.released(Mute, next)
			if down, _ := c.Pressed(Mute); down {
				t.Errorf("%s: still pressed after both releases", test.name)
			}
		}
	})
}

// The release can come while the level is being read: the press is then a tap, and no hold follows it.
func TestAReleaseWhileTheLevelIsRead(t *testing.T) {
	was := isUp
	t.Cleanup(func() { isUp = was })

	c := &Controller{}
	var mu sync.Mutex
	var heard []Kind
	c.Events.Listen(func(e Event) {
		mu.Lock()
		defer mu.Unlock()
		heard = append(heard, e.Kind)
	})
	reading, read := make(chan struct{}), make(chan struct{})
	var once sync.Once
	isUp = func(Name) bool {
		once.Do(func() { close(reading) })
		<-read
		return false // read before the button came up
	}
	press := c.pressed(Mute)
	<-reading
	c.released(Mute, press)
	close(read)
	time.Sleep(100 * time.Millisecond)

	mu.Lock()
	defer mu.Unlock()
	if want := []Kind{Tap}; !slices.Equal(heard, want) {
		t.Errorf("heard %v, want %v", heard, want)
	}
}
