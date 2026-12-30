package mic

import (
	"math"
	"math/rand/v2"
	"testing"
	"time"
)

// roomFrame is a frame of quiet room noise, and toneFrame one of somebody speaking up: a tone in the
// band the level is measured in.
func roomFrame(r *rand.Rand) []int16 {
	f := make([]int16, FrameSamples)
	for i := range f {
		f[i] = int16(r.IntN(81) - 40)
	}
	return f
}

func toneFrame(nth int, amp float64) []int16 {
	f := make([]int16, FrameSamples)
	for i := range f {
		at := float64(nth*FrameSamples+i) / Rate
		f[i] = int16(amp * math.Sin(2*math.Pi*500*at))
	}
	return f
}

func TestSpeechStandsOutFromTheRoom(t *testing.T) {
	var s standout
	s.on.Store(true)
	r := rand.New(rand.NewPCG(1, 2))
	least := standoutLeast(quietest(20))
	for range 100 { // two seconds of the room
		s.add(roomFrame(r), least, false)
	}
	quiet := s.best(time.Second)
	for i := range 25 { // half a second of a voice
		s.add(toneFrame(i, 4000), least, false)
	}
	loud := s.best(time.Second)
	if quiet > 6 {
		t.Errorf("the room alone stands %.1f dB over itself, want little", quiet)
	}
	if loud < 25 {
		t.Errorf("a voice stands %.1f dB over the room, want well over 25", loud)
	}

	// Louder speech stands out further: the device nearer the speaker wins.
	var near standout
	near.on.Store(true)
	r = rand.New(rand.NewPCG(1, 2))
	for range 100 {
		near.add(roomFrame(r), least, false)
	}
	for i := range 25 {
		near.add(toneFrame(i, 12000), least, false)
	}
	if got := near.best(time.Second); got <= loud {
		t.Errorf("speech three times louder stands %.1f dB out, no more than %.1f", got, loud)
	}
}

func TestStandoutIsNothingWhileOff(t *testing.T) {
	var s standout
	for i := range 50 {
		s.add(toneFrame(i, 8000), standoutLeast(quietest(20)), false)
	}
	if got := s.best(time.Second); got != 0 {
		t.Errorf("measured %.1f while off", got)
	}
}

// A room measured with no floor to hold it up still gives a number a claim can carry.
func TestStandoutIsAlwaysANumber(t *testing.T) {
	var s standout
	s.on.Store(true)
	for i := range 20 {
		s.add(make([]int16, FrameSamples), 0, false)
		s.add(toneFrame(i, 8000), 0, false)
	}
	got := s.best(time.Second)
	if math.IsInf(got, 0) || math.IsNaN(got) || got > standoutMax {
		t.Errorf("stood out %v", got)
	}
}

// Turned on again, it does not report what it heard before it was turned off.
func TestStandoutStartsAfresh(t *testing.T) {
	s := New()
	s.SetStandout(true)
	for i := range 25 {
		s.standout.add(toneFrame(i, 8000), standoutLeast(quietest(20)), false)
	}
	s.SetStandout(false)
	s.SetStandout(true)
	if got := s.Standout(time.Second); got != 0 {
		t.Errorf("after turning it off and on, it reports %.1f from before", got)
	}
}

// Turned on again, the floor is learned again rather than carried over from the room it was in before.
func TestStandoutRelearnsTheFloor(t *testing.T) {
	s := New()
	s.SetStandout(true)
	r := rand.New(rand.NewPCG(3, 4))
	for range 100 {
		s.standout.add(roomFrame(r), standoutLeast(quietest(20)), false)
	}
	s.SetStandout(false)
	s.SetStandout(true)
	s.standout.add(roomFrame(r), standoutLeast(quietest(20)), false)
	if s.standout.fresh.Load() {
		t.Error("the reader did not take the request to start afresh")
	}
	if s.standout.n != 1 {
		t.Errorf("the reader carried %d frames over into the new block, want just this one", s.standout.n)
	}
}

// The mean is against each device's own floor: a mic with four times the gain hears the same word the
// same, and a nearer, louder voice stands further out. The room is turned up so its floor is its own,
// not the least the converter allows.
func TestTheMeanIgnoresMicGain(t *testing.T) {
	mean := func(gain, voice float64) float64 {
		var s standout
		s.on.Store(true)
		r := rand.New(rand.NewPCG(1, 2))
		least := standoutLeast(quietest(20))
		for range 100 {
			f := roomFrame(r)
			for i := range f {
				f[i] = int16(float64(f[i]) * gain)
			}
			s.add(f, least, false)
		}
		for i := range 25 {
			s.add(toneFrame(i, voice*gain), least, false)
		}
		_, m := s.over(time.Second)
		return m
	}
	quiet, hot := mean(4, 500), mean(16, 500)
	if math.Abs(quiet-hot) > 1 {
		t.Errorf("four times the gain moves the mean from %.1f to %.1f dB, want within 1", quiet, hot)
	}
	if near := mean(4, 1500); near <= quiet+3 {
		t.Errorf("a voice three times louder has a mean of %.1f dB, want well over %.1f", near, quiet)
	}
}

// steadyFrame is a frame of a room of the given level, in sample steps, rounded to whole ones as the frames
// are; with a voice of the given level in the band where it is over 0.
func steadyFrame(r *rand.Rand, nth int, room, voice float64) []int16 {
	f := make([]int16, FrameSamples)
	for i := range f {
		at := float64(nth*FrameSamples+i) / Rate
		f[i] = int16(math.Round(room*r.NormFloat64() + voice*math.Sqrt2*math.Sin(2*math.Pi*500*at)))
	}
	return f
}

// word is the score and mean of half a second of voice after ten seconds of room, at a gain.
func word(gain int, room, voice float64) (top, mean float64) {
	s := New()
	s.leveler.atGain(gain)
	s.SetStandout(true)
	r := rand.New(rand.NewPCG(14, 15))
	add := func(n int, voice float64) {
		for i := range n {
			s.standout.add(steadyFrame(r, i, room, voice), standoutLeast(s.leveler.leastNow()), false)
		}
	}
	add(500, 0)
	add(25, voice)
	return s.standout.over(heardInTest)
}

const heardInTest = 1200 * time.Millisecond

// A voice across a quiet room is under the least the leveler's floors may go to on a Dot 4 or a Pop, and has
// to score all the same, or the name decides which device answers (#1415): the louder one wins.
func TestAVoiceUnderTheLevelersLeastScores(t *testing.T) {
	for _, gain := range []int{20, 40, 59} { // the same voice through more gain, room and all
		up := math.Pow(10, float64(gain-20)/20)
		far, farMean := word(gain, 0.3*up, 8*up)
		near, nearMean := word(gain, 0.3*up, 20*up)
		t.Logf("gain %d: far %.1f (mean %.1f), near %.1f (mean %.1f)", gain, far, farMean, near, nearMean)
		if far < 5 || math.IsNaN(farMean) || farMean <= 0 {
			t.Errorf("at %d dB a voice across the room scores %.1f, mean %.1f; want over 5", gain, far, farMean)
		}
		if near < far+6 {
			t.Errorf("at %d dB a voice 8 dB louder scores %.1f, against %.1f", gain, near, far)
		}
	}
}

// How a board rounds a quiet room is not how near the voice is: rooms from digital silence to one step give
// the same voice the same score, and score nothing themselves.
func TestTheRoundingOfAQuietRoomDoesNotScore(t *testing.T) {
	want, _ := word(20, 0, 8)
	for _, room := range []float64{0, 0.1, 0.3, 0.6, 1} {
		if got, _ := word(20, room, 8); math.Abs(got-want) > 1 {
			t.Errorf("a room of %.1f steps scores the voice %.1f, want about %.1f", room, got, want)
		}
		if got, _ := word(20, room, 0); got != 0 {
			t.Errorf("a room of %.1f steps scores %.1f with nobody talking", room, got)
		}
	}
}

// In a room louder than the leveler's least nothing changed: the floor is the room's own.
func TestALoudRoomScoresAgainstItself(t *testing.T) {
	loud, _ := word(20, 400, 1000)
	if loud < 15 || loud > 35 {
		t.Errorf("a voice in a loud room scores %.1f, want it over that room and no more", loud)
	}
	if quiet, _ := word(20, 0.3, 1000); quiet <= loud {
		t.Errorf("the same voice scores %.1f in a quiet room and %.1f in a loud one", quiet, loud)
	}
}

// The microphones cut are not a quiet room: back on, the room is the one it was, and does not stand out.
func TestTheFloorIsKeptOverACut(t *testing.T) {
	s := New()
	s.SetStandout(true)
	r := rand.New(rand.NewPCG(5, 6))
	least := standoutLeast(quietest(20))
	for i := range 500 {
		s.standout.add(steadyFrame(r, i, 200, 0), least, false)
	}
	for range 500 {
		s.standout.add(make([]int16, FrameSamples), least, true)
	}
	for i := range 50 {
		s.standout.add(steadyFrame(r, i, 200, 0), least, false)
	}
	if got := s.Standout(heardInTest); got > 6 {
		t.Errorf("after a cut the room itself scores %.1f, want little", got)
	}

	// Cut from the start there is no floor yet, and still nothing scores.
	s.SetStandout(false)
	s.SetStandout(true)
	for i := range 50 {
		s.standout.add(toneFrame(i, 8000), least, true)
	}
	if got := s.Standout(heardInTest); got != 0 {
		t.Errorf("with no floor learned a cut microphone scores %.1f", got)
	}
}

// The pop of an unmute is not a wake word: held, it scores nothing, wherever in a block the hold begins and
// ends, and a word said right after the hold scores what it would have without one, the mean too.
func TestAnUnmutePopDoesNotScore(t *testing.T) {
	least := standoutLeast(quietest(20))
	run := func(before, pop int) (popped, top, mean float64) {
		s := New()
		s.SetStandout(true)
		r := rand.New(rand.NewPCG(7, 8))
		for i := range 500 + before {
			s.standout.add(steadyFrame(r, i, 0.3, 0), least, false)
		}
		for i := range pop {
			s.standout.add(toneFrame(i, 30000), least, true)
		}
		for i := range 10 {
			s.standout.add(steadyFrame(r, i, 0.3, 0), least, false)
		}
		popped = s.Standout(heardInTest)
		for i := range 25 {
			s.standout.add(steadyFrame(r, i, 0.3, 20), least, false)
		}
		return popped, s.Standout(heardInTest), s.StandoutMean(heardInTest)
	}
	_, wantTop, wantMean := run(0, 0)
	for before := range standoutBlock {
		for pop := 20; pop < 20+standoutBlock; pop++ {
			popped, top, mean := run(before, pop)
			if popped != 0 {
				t.Errorf("%d frames into a block, a hold of %d scores its pop %.1f, want 0", before, pop, popped)
			}
			if math.Abs(top-wantTop) > 1 || math.Abs(mean-wantMean) > 1 {
				t.Errorf("%d frames into a block, a word after a hold of %d scores %.1f (mean %.1f), want about %.1f (%.1f)",
					before, pop, top, mean, wantTop, wantMean)
			}
		}
	}
}

// The reader hands the standout the hold the leveler has.
func TestTheReaderHoldsTheStandout(t *testing.T) {
	s := New()
	s.SetStandout(true)
	s.HoldLevel()
	s.standout.fresh.Store(false) // or the first frame would forget the floor put here
	s.standout.floor = 2
	raw := make([]byte, FrameSamples*Channels*Bits/8)
	for i := range raw {
		raw[i] = byte(i * 37)
	}
	for range 2 * standoutBlock {
		s.broadcastWithCut(raw, false)
	}
	if s.standout.floor != 2 {
		t.Errorf("held, the floor moved to %.1f", s.standout.floor)
	}
	if got := s.Standout(heardInTest); got != 0 {
		t.Errorf("held, the reader scores %.1f, want 0", got)
	}
}
