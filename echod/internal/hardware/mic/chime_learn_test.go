package mic

import (
	"encoding/binary"
	"math"
	"math/rand/v2"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/aec"
)

// chimeRoom plays things at a canceller through one room, in 20 ms frames, on a clock of its own.
type chimeRoom struct {
	t     *testing.T
	c     *canceller
	s     *Source
	path  []float64
	past  []int16 // the reference so far, for the path's tail
	rng   *rand.Rand
	at    time.Time
	noise float64
}

func newChimeRoom(t *testing.T, cascaded bool, seed uint64) *chimeRoom {
	t.Helper()
	c := newCanceller()
	var f echoFilter
	var err error
	if cascaded {
		f, err = newCascade(1024)
	} else {
		f, err = aec.New(aec.Config{Taps: 1024, Mu: cancelMu})
	}
	if err != nil {
		t.Fatal(err)
	}
	c.filter.Store(&filterSlot{f})
	r := &chimeRoom{t: t, c: c, s: &Source{cancel: c}, rng: rand.New(rand.NewPCG(seed, 7)),
		at: time.Unix(1_700_000_000, 0), noise: math.Pow(10, -60.0/20) * fullScale}
	c.now = func() time.Time { return r.at }
	r.move()
	return r
}

// move changes the room: another path from the speaker to the microphones.
func (r *chimeRoom) move() {
	r.path = make([]float64, 512)
	r.path[24] = 0.6
	for k := 25; k < len(r.path); k++ {
		r.path[k] = (r.rng.Float64()*2 - 1) * 0.12 * math.Exp(-float64(k-24)/90)
	}
}

// play sends ref through the room with voice over it, and returns what of the echo was in the microphone and
// what the canceller left (or added) in its output, both as power.
func (r *chimeRoom) play(ref, voice []int16) (echo, left float64) {
	r.t.Helper()
	frameBytes := Channels * Bits / 8
	for at := 0; at+FrameSamples <= len(ref); at += FrameSamples {
		raw := make([]byte, FrameSamples*frameBytes)
		mic, near := make([]int16, FrameSamples), make([]float64, FrameSamples)
		for i := range FrameSamples {
			r.past = append(r.past, ref[at+i])
			putS24LE3(raw[i*frameBytes+RefFirst*3:], int32(ref[at+i])<<8)
			var e float64
			for k, h := range r.path {
				if j := len(r.past) - 1 - k; j >= 0 {
					e += h * float64(r.past[j])
				}
			}
			near[i] = r.rng.NormFloat64() * r.noise
			if at+i < len(voice) {
				near[i] += float64(voice[at+i])
			}
			mic[i] = int16(max(min(e+near[i], math.MaxInt16), math.MinInt16))
			echo += e * e
		}
		out := r.c.apply(raw, mic)
		if out == nil {
			out = mic
		}
		for i, v := range out {
			d := float64(v) - near[i]
			left += d * d
		}
		r.at = r.at.Add(20 * time.Millisecond)
	}
	return echo / float64(len(ref)), left / float64(len(ref))
}

func (r *chimeRoom) quiet(d time.Duration) { r.play(make([]int16, int(d*Rate/time.Second)), nil) }

// wakeSound is the Home Assistant wake sound at the microphones' rate, and how long it is loud.
func wakeSound(t *testing.T) ([]int16, time.Duration) {
	t.Helper()
	pcm, err := os.ReadFile("../speaker/sounds/wake_word_triggered.pcm")
	if err != nil {
		t.Fatal(err)
	}
	out := make([]int16, len(pcm)/6)
	peak, loud := 0, 0
	for i := range out {
		var sum int
		for k := range 3 {
			sum += int(int16(binary.LittleEndian.Uint16(pcm[i*6+k*2:])))
		}
		out[i] = int16(sum / 3 / 4) // 12 dB down: a middling volume
		peak = max(peak, int(out[i]), -int(out[i]))
	}
	for i, v := range out {
		if int(v)*10 > peak || int(v)*10 < -peak {
			loud = i
		}
	}
	return append(out, make([]int16, (FrameSamples-len(out)%FrameSamples)%FrameSamples)...), time.Duration(loud) * time.Second / Rate
}

// wake plays the Home Assistant wake sound as a turn does, with learning off, and returns how many dB of it
// were taken out. learn is whether the canceller is told of the sound.
func (r *chimeRoom) wake(learn bool, voice []int16) float64 {
	r.t.Helper()
	ref, loud := wakeSound(r.t)
	r.s.SetAdapting(false)
	if learn {
		r.s.LearnChime(r.at, r.at.Add(loud))
	}
	echo, left := r.play(ref, voice)
	r.quiet(time.Second)
	r.s.SetAdapting(true)
	return 10 * math.Log10(echo/left)
}

// Both of the built-in filters: the one filter, and the pair the Dot 5 and others run.
func eachChimeFilter(t *testing.T, f func(t *testing.T, cascaded bool)) {
	for name, cascaded := range map[string]bool{"one filter": false, "cascade": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f(t, cascaded)
		})
	}
}

// After a restart the canceller knows nothing, and a turn has its learning off: told of the wake sound, it
// takes most of it out all the same, talked over or not, and from then on it no longer needs telling.
func TestANewCancellerLearnsFromTheWakeSound(t *testing.T) {
	eachChimeFilter(t, func(t *testing.T, cascaded bool) {
		if db := newChimeRoom(t, cascaded, 1).wake(false, nil); db > 1 {
			t.Fatalf("%.1f dB taken out with nothing learned; the test proves nothing", db)
		}
		r := newChimeRoom(t, cascaded, 1)
		r.quiet(200 * time.Millisecond)
		for i := range 3 {
			if db := r.wake(true, nil); db < 9 {
				t.Errorf("wake sound %d: %.1f dB taken out", i+1, db)
			}
		}
		over := newChimeRoom(t, cascaded, 2)
		over.quiet(200 * time.Millisecond)
		for i := range 3 {
			// Never worse than nothing taken out: the voice is the request.
			if db := over.wake(true, speechLikeFarEnd(Rate, -30, Rate, uint64(20+i))); db < 0 {
				t.Errorf("wake sound %d, talked over: %.1f dB", i+1, db)
			}
		}
	})
}

// It learns only while the sound is heard: a turn's own time stays without learning, and a sound that
// runs on is learned from for chimeLearnMax.
func TestLearningStopsWithTheWakeSound(t *testing.T) {
	r := newChimeRoom(t, false, 3)
	r.s.SetAdapting(false)
	r.s.LearnChime(r.at.Add(100*time.Millisecond), r.at.Add(time.Hour))
	ref := speechLikeFarEnd(FrameSamples, -25, Rate, 5)
	for ms, want := range map[int]bool{0: false, 100: true, 1080: true, 1120: false} {
		r := *r
		at := r.at.Add(time.Duration(ms) * time.Millisecond)
		r.c.now = func() time.Time { return at }
		r.play(ref, nil)
		if got := r.c.filter.Load().Adapting(); got != want {
			t.Errorf("%d ms: learning %v, want %v", ms, got, want)
		}
	}
	r.c.now = func() time.Time { return r.at }
	r.s.SetAdapting(true)
	r.play(ref, nil)
	if !r.c.filter.Load().Adapting() {
		t.Error("learning stayed off after the turn")
	}
}

// Words have taught the canceller the room: it takes the wake sound out as it is, and learns nothing from
// one. A wake sound, or many, is not words.
func TestATrainedCancellerLearnsNothingFromTheWakeSound(t *testing.T) {
	eachChimeFilter(t, func(t *testing.T, cascaded bool) {
		r := newChimeRoom(t, cascaded, 4)
		for range 4 {
			r.wake(true, nil)
		}
		if r.c.chime.knows {
			t.Fatal("wake sounds alone passed for knowing the room")
		}
		r.play(speechLikeFarEnd(12*Rate, -25, 12*Rate, 8), nil)
		if !r.c.chime.knows {
			t.Fatal("12 s of speech did not count as knowing the room")
		}
		r.quiet(time.Second)
		if db := r.wake(true, speechLikeFarEnd(Rate, -30, Rate, 9)); db < 25 {
			t.Errorf("%.1f dB of the wake sound taken out", db)
		}
	})
}

// Right after a start no wake sound has played yet: words then count toward knowing the room.
func TestWordsCountBeforeTheFirstWakeSound(t *testing.T) {
	var l chimeLearn
	ref := speechLikeFarEnd(Rate, -25, Rate, 5)
	for at := 0; at+FrameSamples <= len(ref); at += FrameSamples {
		l.note(1+int64(at)*int64(time.Second)/Rate, ref[at:at+FrameSamples], knowsDB)
	}
	if l.run == 0 {
		t.Error("no frame of the first second counted")
	}
}

// A turn may start or end while a frame is in the filter. Both halves of the cascade follow what was asked
// for last, never one of them alone: only the capture loop sets them.
func TestTheCascadeStaysTogetherAsTurnsComeAndGo(t *testing.T) {
	r := newChimeRoom(t, true, 6)
	ref := speechLikeFarEnd(FrameSamples, -25, Rate, 5)
	r.play(ref, nil)
	f := r.c.filter.Load().echoFilter.(*cascade)
	r.s.SetAdapting(false)
	if !f.freq.Adapting() || !f.tail.Adapting() {
		t.Fatal("SetAdapting reached into the filter beside the capture loop")
	}
	r.play(ref, nil)
	if f.freq.Adapting() || f.tail.Adapting() {
		t.Fatal("the next frame still learned")
	}
	for i := range 50 {
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			r.s.SetAdapting(i%2 == 0)
		}()
		r.play(ref, nil)
		wg.Wait()
		r.play(ref, nil)
		if want := i%2 == 0; f.freq.Adapting() != want || f.tail.Adapting() != want {
			t.Fatalf("turn %d: learning %v and %v, want %v", i, f.freq.Adapting(), f.tail.Adapting(), want)
		}
	}
}
