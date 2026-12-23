package announce

import (
	"math"
	"math/rand"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
)

// What trim has to get right is the difference between somebody who said nothing and somebody who
// said something and then stopped: the first is a press of a button and a walk away, and sending it
// would put a chime and a silence in every room.
func TestSilenceIsNotAnAnnouncement(t *testing.T) {
	quiet := make([]int16, mic.Rate*3) // three seconds of nothing
	if got := trim(quiet); got != nil {
		t.Errorf("three seconds of silence came back as %d samples", len(got))
	}

	// Too short to be anybody speaking, even with sound in it.
	brief := make([]int16, mic.Rate/5)
	for i := range brief {
		brief[i] = 5000
	}
	if got := trim(brief); got != nil {
		t.Errorf("a fifth of a second came back as %d samples", len(got))
	}
}

// And the trailing silence goes, since it would be played in every room.
func TestTheTailIsTrimmed(t *testing.T) {
	said := make([]int16, mic.Rate*4)
	for i := 0; i < mic.Rate*2; i++ {
		said[i] = 8000 // two seconds of talking, then two of nothing
	}

	got := trim(said)
	if len(got) == 0 {
		t.Fatal("two seconds of speech came back as nothing")
	}
	if len(got) > mic.Rate*5/2 {
		t.Errorf("kept %.1f s, which is most of the silence after it", float64(len(got))/mic.Rate)
	}
	if len(got) < mic.Rate*2+mic.Rate/5 {
		t.Errorf("kept %.2f s, which leaves no fade after the last word (#464)", float64(len(got))/mic.Rate)
	}
}

// The floor has to sit between a quiet room and somebody talking in it.
func TestWhatCountsAsSound(t *testing.T) {
	room := make([]int16, 160)
	for i := range room {
		room[i] = int16(i % 40) // the microphone's own noise, nowhere near the floor
	}
	if loud(room) {
		t.Error("an empty room counted as somebody talking")
	}

	talking := make([]int16, 160)
	for i := range talking {
		talking[i] = int16(2000 - i*10)
	}
	if !loud(talking) {
		t.Error("somebody talking counted as an empty room")
	}
}

// The end of a recording, on made-up rooms (#787). Each is fed as the microphone delivers it, from
// the moment it opens, and has to end on its own: by the talker stopping, or at the ceiling.

// room is s seconds of noise peaking near amp, steady or, for a television or people talking, coming
// and going a few times a second.
func room(r *rand.Rand, s float64, amp float64, bursty bool) []int16 {
	out := make([]int16, int(s*mic.Rate))
	for i := range out {
		a := amp
		if bursty {
			a *= 0.5 + 0.5*math.Abs(math.Sin(2*math.Pi*3*float64(i)/mic.Rate))
		}
		out[i] = int16((r.Float64()*2 - 1) * a)
	}
	return out
}

// talk lays s seconds of somebody near the device over audio from at seconds: a voice at amp,
// in syllables of a fifth of a second with a short breath between them.
func talk(audio []int16, at, s float64, amp float64) {
	from, n := int(at*mic.Rate), int(s*mic.Rate)
	for i := 0; i < n && from+i < len(audio); i++ {
		syl := float64(i%(mic.Rate/4)) / (mic.Rate / 5)
		if syl > 1 {
			continue // the breath between syllables
		}
		env := math.Sin(math.Pi * syl)
		v := float64(audio[from+i]) + amp*env*math.Sin(2*math.Pi*220*float64(i)/mic.Rate)
		audio[from+i] = int16(max(-32767, min(32767, v)))
	}
}

// listen feeds audio to an ending frame by frame and says how far in it ended, in seconds of what
// the microphone heard, and how long the clip it kept is.
func listen(t *testing.T, audio []int16) (endedAt, kept float64) {
	t.Helper()
	var e ending
	for at := 0; at < len(audio); at += mic.FrameSamples {
		if e.take(audio[at:min(len(audio), at+mic.FrameSamples)]) {
			return float64(min(len(audio), at+mic.FrameSamples)) / mic.Rate, float64(len(e.clip())) / mic.Rate
		}
	}
	t.Fatalf("never ended in %.1f s of audio", float64(len(audio))/mic.Rate)
	return 0, 0
}

func TestAQuietRoomEndsWhenTheTalkerStops(t *testing.T) {
	audio := room(rand.New(rand.NewSource(1)), 20, 40, false)
	talk(audio, 0.6, 2.5, 6000) // stops at 3.1 s

	ended, kept := listen(t, audio)
	if ended > 3.1+hush.Seconds()+0.3 {
		t.Errorf("ended at %.2f s, though the talker stopped at 3.1 s", ended)
	}
	if kept < 2.4 || kept > 3.3 {
		t.Errorf("kept %.2f s of a 2.5 s announcement", kept)
	}
}

// The room the issue described: something in it over the fixed floor every second or so.
func TestANoisyRoomEndsWhenTheTalkerStops(t *testing.T) {
	for _, bursty := range []bool{false, true} {
		audio := room(rand.New(rand.NewSource(2)), 20, 1200, bursty)
		talk(audio, 0.6, 2.5, 6000) // stops at 3.1 s
		if !loud(audio[int(10*mic.Rate) : int(10*mic.Rate)+mic.FrameSamples]) {
			t.Fatal("the room is too quiet to show anything: it has to be over the floor")
		}

		ended, kept := listen(t, audio)
		if ended > 3.1+hush.Seconds()+0.3 {
			t.Errorf("bursty=%v: ended at %.2f s, though the talker stopped at 3.1 s", bursty, ended)
		}
		// The room after the last word is not sent: the talking, the fade, and little else.
		if kept < 2.4 || kept > 3.4 {
			t.Errorf("bursty=%v: kept %.2f s of a 2.5 s announcement", bursty, kept)
		}
	}
}

// A pause in the middle of a sentence is not the end of it, in a noisy room either.
func TestAPauseIsNotTheEnd(t *testing.T) {
	audio := room(rand.New(rand.NewSource(3)), 20, 1200, true)
	talk(audio, 0.6, 2, 6000)
	talk(audio, 3.4, 2, 6000) // after eight tenths of a second of the room, stops at 5.4 s

	ended, kept := listen(t, audio)
	if ended < 5.4 {
		t.Errorf("ended at %.2f s, in the pause before the second half", ended)
	}
	if kept < 4.7 {
		t.Errorf("kept %.2f s, which loses the second half", kept)
	}
}

// Nobody near it, only the room, and loud: nothing tells it to stop but the ceiling, and that does.
func TestNoiseAloneStopsAtTheCeiling(t *testing.T) {
	audio := room(rand.New(rand.NewSource(4)), 30, 3000, false)
	ended, _ := listen(t, audio)
	if ended > (leadIn+longest).Seconds()+0.1 {
		t.Errorf("ended at %.2f s, past the ceiling", ended)
	}
}

// The prompt still in the microphone as it opens is not the talker, so it cannot set the level the
// talker is measured against.
func TestThePromptIsNotTheTalker(t *testing.T) {
	audio := room(rand.New(rand.NewSource(5)), 20, 40, false)
	talk(audio, 0.25, 0.2, 20000) // the prompt's tail, louder than anybody
	talk(audio, 1.0, 3, 3000)     // a softer talker, stopping at 4 s

	ended, kept := listen(t, audio)
	if ended < 4 {
		t.Errorf("ended at %.2f s, while they were still talking", ended)
	}
	if kept < 3.5 {
		t.Errorf("kept %.2f s of a 3 s announcement and its start", kept)
	}
}

// Nor does it start the silence that ends a recording: somebody who takes a few seconds to think is
// still waited for.
func TestThePromptDoesNotStartTheSilence(t *testing.T) {
	audio := room(rand.New(rand.NewSource(6)), 20, 40, false)
	talk(audio, 0.25, 0.2, 20000) // the prompt's tail
	talk(audio, 4, 2, 6000)       // stops at 6 s

	ended, kept := listen(t, audio)
	if ended < 6 || ended > 6+hush.Seconds()+0.3 {
		t.Errorf("ended at %.2f s, though they talked from 4 s to 6 s", ended)
	}
	if kept < 2 {
		t.Errorf("kept %.2f s of a 2 s announcement", kept)
	}

	// And with nobody there at all it is the ceiling that ends it, with nothing to send.
	audio = room(rand.New(rand.NewSource(7)), 20, 40, false)
	talk(audio, 0.25, 0.2, 20000)
	if ended, kept := listen(t, audio); ended < longest.Seconds() || kept != 0 {
		t.Errorf("with nobody there: ended at %.2f s with %.2f s to send", ended, kept)
	}
}

// A clip the size of the longest recording is given the time to reach a device on a slow link.
func TestALongClipHasTimeToArrive(t *testing.T) {
	if w := waitFor(0); w != sendWait {
		t.Errorf("a text announcement waits %v, not %v", w, sendWait)
	}
	seven := 7 * mic.Rate * 2
	if w := waitFor(seven); w < 8*time.Second {
		t.Errorf("a seven-second clip waits only %v", w)
	}
	if w := waitFor(mostAudio); w > 30*time.Second {
		t.Errorf("the largest clip waits %v, which holds up the rest too long", w)
	}
}
