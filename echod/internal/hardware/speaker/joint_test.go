package speaker

import "testing"

func levelFrames(n int, v int16) []int16 {
	s := make([]int16, n*Channels)
	for i := range s {
		s[i] = v
	}
	return s
}

// jump is the largest jump from one frame to the next, from the frame before on.
func jump(before int16, buf []int16) (most int) {
	last := int(before)
	for i := 0; i < len(buf); i += Channels {
		most = max(most, int(buf[i])-last, last-int(buf[i]))
		last = int(buf[i])
	}
	return most
}

// Audio that starts in the middle of a loud passage, and silence after one, come without a jump, and are as
// they were 10 ms later. What follows on is not touched, a cut with no difference neither.
func TestAJointTakesTheEdgeOffACut(t *testing.T) {
	var j Joint
	const gentle = 20000 * 4 / jointFrames // a half cosine is steepest at pi/2 times its average
	on := levelFrames(2*jointFrames, 20000)
	j.Cut()
	j.Run(on)
	if got := jump(0, on); got > gentle {
		t.Errorf("a start jumps by %d", got)
	}
	if on[jointFrames*Channels] != 20000 {
		t.Errorf("10 ms on it is %d, want 20000", on[jointFrames*Channels])
	}
	// In pieces, as the speaker asks for it.
	j.Cut()
	last := int16(20000)
	for i := range 5 {
		piece := levelFrames(jointFrames/4, 0)
		j.Run(piece)
		if got := jump(last, piece); got > gentle {
			t.Errorf("piece %d of the end jumps by %d", i, got)
		}
		last = piece[len(piece)-1]
	}
	if !j.Idle() {
		t.Error("not idle after the end")
	}
	next := levelFrames(10, 7000)
	j.Run(next)
	if next[0] != 7000 {
		t.Errorf("audio that was not cut was changed to %d", next[0])
	}
	j.Cut()
	same := levelFrames(10, 7000)
	j.Run(same)
	if jump(7000, same) != 0 {
		t.Error("a cut with no difference was changed")
	}
}

type levelSource int16

func (s levelSource) Render(_ uint64, buf []int16) {
	copy(buf, levelFrames(len(buf)/Channels, int16(s)))
}

// A Source taken off the speaker while it plays is let down, and then there is nothing.
func TestASourceTakenOffIsLetDown(t *testing.T) {
	p := New()
	p.Attach(levelSource(20000))
	p.render()
	on := p.render()
	last := on[len(on)-1]
	if last != 20000 {
		t.Fatalf("playing at %d, want 20000", last)
	}
	p.Detach(levelSource(20000))
	off := p.render()
	if off == nil {
		t.Fatal("cut off")
	}
	if got := jump(last, off); got > 20000*4/jointFrames {
		t.Errorf("the end jumps by %d", got)
	}
	for range 4 {
		off = p.render()
	}
	if off != nil {
		t.Error("still playing")
	}
}
