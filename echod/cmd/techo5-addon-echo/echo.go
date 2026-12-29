package main

import (
	"math"
	"slices"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// action is what the add-on does after a frame.
type action int

const (
	nothing action = iota
	say            // say back what was heard
	cut            // somebody talks over it: stop
	quiet          // it has been heard to its end
)

// In frames of 20 ms.
const (
	preRoll   = 10      // kept from before somebody starts to speak
	speechFor = 3       // of sound in a row is somebody speaking
	pauseFor  = 35      // of quiet is the end of what they say
	longest   = 10 * 50 // the most it says back
	cutFor    = 6       // of a person over the speaker in a row cuts it off
	tailFor   = 15      // of a quiet speaker, once all was sent, is the answer's end
	startFor  = 100     // is how long the speaker may take to start
)

// echo is what the add-on makes of the room: it waits for somebody to speak, and for them to stop.
type echo struct {
	floor float64 // how loud the room is with nobody speaking

	heard    []int16
	loud     int // frames in a row with sound
	still    int // frames in a row without
	talking  bool
	answers  bool
	started  bool // the speaker was heard in this answer
	overs    int
	speakOff int

	// While it spoke: frames, those with a person in them, and those the device could not tell of.
	speaking, near, unknown int
}

// hear takes a frame; sent is whether all of the answer has been sent.
func (e *echo) hear(f addonapi.MicFrame, sent bool) (action, []int16) {
	if e.answers {
		return e.over(f, sent), nil
	}
	level := loudness(f.Samples)
	if e.floor == 0 {
		e.floor = level
	}
	// Down at once, up slowly: a voice is not taken for the room.
	e.floor = min(level, e.floor*1.002+0.01)
	if level > max(250, 3*e.floor) {
		e.loud, e.still = e.loud+1, 0
	} else {
		e.loud, e.still = 0, e.still+1
	}
	e.heard = append(e.heard, f.Samples...)
	if !e.talking {
		if keep := (preRoll + speechFor) * addonapi.MicFrameSamples; len(e.heard) > keep {
			e.heard = slices.Delete(e.heard, 0, len(e.heard)-keep)
		}
		e.talking = e.loud >= speechFor
		return nothing, nil
	}
	if e.still < pauseFor && len(e.heard) < longest*addonapi.MicFrameSamples {
		return nothing, nil
	}
	answer := e.heard
	e.heard, e.talking, e.loud, e.still, e.answers, e.started, e.overs, e.speakOff = nil, false, 0, 0, true, false, 0, 0
	return say, answer
}

// over is a frame heard while it speaks.
func (e *echo) over(f addonapi.MicFrame, sent bool) action {
	near, known := f.NearSpeech()
	if f.Flags&addonapi.MicFlagSpeakerPlaying == 0 {
		if e.speakOff++; sent && e.speakOff >= startFor || sent && e.started && e.speakOff >= tailFor {
			e.answers = false
			return quiet
		}
		return nothing
	}
	e.speakOff, e.started = 0, true
	e.speaking++
	switch {
	case !known:
		e.unknown++
	case near:
		e.near++
	}
	if !near {
		e.overs = 0
		return nothing
	}
	if e.overs++; e.overs < cutFor {
		return nothing
	}
	e.answers, e.talking = false, true // what they say is already under way
	return cut
}

func loudness(s []int16) float64 {
	var sum float64
	for _, v := range s {
		sum += float64(v) * float64(v)
	}
	return math.Sqrt(sum / float64(max(len(s), 1)))
}
