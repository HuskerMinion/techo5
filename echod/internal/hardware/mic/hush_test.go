package mic

import (
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/privacy"
)

// While something has hushed the microphones (privacy.Hush: the sign-in reading a password aloud) every
// listener gets silence, and the room again once it lets go.
func TestHushedFramesAreSilent(t *testing.T) {
	s := testSource()
	frames, stop := s.Listen("hushed")
	defer stop()

	loud := func() bool {
		frame := <-frames
		for _, v := range frame {
			if v != 0 {
				return true
			}
		}
		return false
	}
	release := privacy.Hush()
	s.broadcast(rawFrame(1000, false))
	if loud() {
		t.Error("a hushed frame was handed on with sound in it")
	}
	if len(s.Recent(time.Second)) > 0 && anyLoud(s.Recent(time.Second)) {
		t.Error("the pre-roll history kept a hushed frame")
	}
	release()
	s.broadcast(rawFrame(1000, false))
	if !loud() {
		t.Error("still silent after the hush was let go of")
	}
}

func anyLoud(pcm []int16) bool {
	for _, v := range pcm {
		if v != 0 {
			return true
		}
	}
	return false
}
