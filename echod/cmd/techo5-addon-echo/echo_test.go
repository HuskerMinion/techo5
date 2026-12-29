package main

import (
	"os"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/addons/catalog"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

func room(level int16, flags uint16) addonapi.MicFrame {
	s := make([]int16, addonapi.MicFrameSamples)
	for i := range s {
		s[i] = level
		if i%2 == 1 {
			s[i] = -level
		}
	}
	return addonapi.MicFrame{Flags: flags, Samples: s}
}

func TestItSaysBackWhatItHeardAndIsCutOff(t *testing.T) {
	var e echo
	feed := func(n int, f addonapi.MicFrame, sent bool) (action, []int16) {
		for range n {
			if a, s := e.hear(f, sent); a != nothing {
				return a, s
			}
		}
		return nothing, nil
	}
	if a, _ := feed(200, room(40, 0), false); a != nothing {
		t.Fatalf("a quiet room: %v", a)
	}
	if a, _ := feed(100, room(3000, 0), false); a != nothing {
		t.Fatalf("while they speak: %v", a)
	}
	a, s := feed(pauseFor, room(40, 0), false)
	if a != say {
		t.Fatalf("after they stop: %v", a)
	}
	if got := len(s) / addonapi.MicFrameSamples; got < 100+preRoll || got > 100+preRoll+pauseFor {
		t.Errorf("says back %d frames", got)
	}
	// Its own voice, loud in the room, is not somebody speaking.
	speaker := addonapi.MicFlagSpeakerPlaying
	if a, _ := feed(50, room(5000, speaker), false); a != nothing {
		t.Fatalf("over its own voice: %v", a)
	}
	known := speaker | addonapi.TalkFlagNearKnown
	if a, _ := feed(cutFor-1, room(5000, known|addonapi.TalkFlagNearSpeech), false); a != nothing {
		t.Fatalf("a moment of a person: %v", a)
	}
	if a, _ := feed(1, room(5000, known), false); a != nothing {
		t.Fatalf("and gone again: %v", a)
	}
	if a, _ := feed(cutFor, room(5000, known|addonapi.TalkFlagNearSpeech), false); a != cut {
		t.Fatalf("a person over it: %v", a)
	}
	if e.speaking != 50+2*cutFor || e.near != 2*cutFor-1 || e.unknown != 50 {
		t.Errorf("counted %d, %d, %d", e.speaking, e.near, e.unknown)
	}
	// What cut it off is said back next, and then heard to its end.
	if a, _ := feed(30, room(3000, 0), false); a != nothing {
		t.Fatalf("while they go on: %v", a)
	}
	if a, _ := feed(pauseFor, room(40, 0), false); a != say {
		t.Fatalf("what cut it off: %v", a)
	}
	if a, _ := feed(tailFor, room(40, 0), true); a != nothing {
		t.Fatalf("before the speaker started: %v", a)
	}
	feed(1, room(40, speaker), true)
	if a, _ := feed(tailFor, room(40, 0), false); a != nothing {
		t.Fatalf("before all was sent: %v", a)
	}
	if a, _ := feed(1, room(40, 0), true); a != quiet {
		t.Fatalf("heard to its end: %v", a)
	}
}

func TestItsManifest(t *testing.T) {
	b, err := os.ReadFile("addon.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := catalog.ParseManifest(b); err != nil {
		t.Error(err)
	}
}
