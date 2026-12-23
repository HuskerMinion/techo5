package buttons

import (
	"slices"
	"sync"
	"testing"
	"time"
)

func TestAHoldIsCheckedAgainstTheLevel(t *testing.T) {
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
}
