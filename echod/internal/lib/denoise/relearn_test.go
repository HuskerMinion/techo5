package denoise

import (
	"math"
	"math/rand/v2"
	"testing"
)

// room makes sound for a filter and measures what comes out of it.
type room struct {
	f    *Filter
	rng  *rand.Rand
	low  float64
	buf  []float64 // the window in hand
	out  []float64
	rate int
}

func newRoom(rate int) *room {
	f := New(rate)
	return &room{f: f, rng: rand.New(rand.NewPCG(1, 2)), rate: rate,
		buf: make([]float64, f.Frame()), out: make([]float64, f.Hop())}
}

// hum is a sample of low, steady noise at about rms, most of it under a few hundred Hz as a fan's is.
func (r *room) hum(rms float64) float64 {
	r.low = 0.9*r.low + 0.1*r.rng.NormFloat64()
	return r.low * rms * 4.36
}

// run plays seconds of sample and returns the power in and out over the last of them, in dB.
func (r *room) run(seconds int, sample func(i int) float64) (in, out float64) {
	hops := seconds * r.rate / r.f.Hop()
	last := hops - r.rate/r.f.Hop()
	at := 0
	for h := range hops {
		copy(r.buf, r.buf[r.f.Hop():])
		fresh := r.buf[r.f.Frame()-r.f.Hop():]
		for i := range fresh {
			fresh[i] = sample(at)
			at++
		}
		r.f.Push(r.buf, r.out)
		if h < last {
			continue
		}
		for i := range r.out {
			in += fresh[i] * fresh[i]
			out += r.out[i] * r.out[i]
		}
	}
	return 10 * math.Log10(in+1e-9), 10 * math.Log10(out+1e-9)
}

func heldPower(f *Filter) float64 {
	var sum float64
	for _, v := range f.noise {
		sum += v
	}
	return 10 * math.Log10(sum)
}

// A fan that comes on in a room the filter already knows is taken out as one that was running all along is.
func TestNoiseThatStartsLaterIsLearned(t *testing.T) {
	for _, loud := range []float64{100, 400, 1500, 5000} {
		r := newRoom(micRate)
		r.run(5, func(int) float64 { return r.hum(20) })
		in, out := r.run(25, func(int) float64 { return r.hum(loud) })
		if in-out < 15 {
			t.Errorf("a fan at %.0f: %.1f dB taken out, want 15 or more", loud, in-out)
		}

		// It goes off: the room is soon what is held again.
		r.run(8, func(int) float64 { return r.hum(20) })
		quiet := newRoom(micRate)
		quiet.run(5, func(int) float64 { return quiet.hum(20) })
		if d := heldPower(r.f) - heldPower(quiet.f); d > vad {
			t.Errorf("a fan at %.0f, eight seconds after it stopped: the noise held is %.1f dB over the room's", loud, d)
		}
	}
}

// Speech is not learned as the room's noise, however long somebody talks.
func TestLongSpeechIsNotLearned(t *testing.T) {
	speech, rate := wav(t, "in_SNR15.wav")
	r := newRoom(rate)
	r.run(2, func(int) float64 { return r.hum(20) })
	loop := func(i int) float64 { return float64(speech[i%len(speech)]) }
	r.run(len(speech)/rate, loop)
	before := heldPower(r.f)
	for range 6 {
		r.run(10, loop)
		if d := heldPower(r.f) - before; d > vad {
			t.Fatalf("the noise held rose by %.1f dB", d)
		}
	}
}

// Somebody talking over the fan does not keep it from being learned once they pause.
func TestNoiseIsLearnedAfterSpeechOverIt(t *testing.T) {
	speech, rate := wav(t, "in_SNR15.wav")
	r := newRoom(rate)
	r.run(5, func(int) float64 { return r.hum(20) })
	r.run(25, func(i int) float64 { return r.hum(1500) + float64(speech[i%len(speech)]) })
	in, out := r.run(25, func(int) float64 { return r.hum(1500) })
	if in-out < 15 {
		t.Errorf("%.1f dB taken out, want 15 or more", in-out)
	}
}

// chords is steady music at about rms, a held chord that changes every two seconds. fade is how fast each
// beat dies away: 0 is a pad that never lets up, 4 and over is a piano.
func (r *room) chords(rms, fade float64) func(i int) float64 {
	notes := [][]float64{{220, 277, 330}, {196, 247, 294}, {175, 220, 262}, {165, 208, 247}}
	return func(i int) float64 {
		at := float64(i) / float64(r.rate)
		beat := int(at * 2)
		var v float64
		for _, hz := range notes[beat/4%len(notes)] {
			v += math.Sin(2*math.Pi*hz*at) + math.Sin(4*math.Pi*hz*at)/2
		}
		return v * rms / 1.37 * math.Exp(-fade*(at-float64(beat)/2))
	}
}

// Music that rises and falls is not learned.
func TestMusicThatFadesIsNotLearned(t *testing.T) {
	r := newRoom(micRate)
	r.run(5, func(int) float64 { return r.hum(20) })
	before := heldPower(r.f)
	music := r.chords(1500, 6)
	r.run(30, func(i int) float64 { return music(i) + r.hum(20) })
	if d := heldPower(r.f) - before; d > vad {
		t.Errorf("the noise held rose by %.1f dB", d)
	}
}

// Music that never lets up is learned, as a fan is. A voice over it, no louder than it, still comes through.
func TestVoiceOverSteadyMusicIsKept(t *testing.T) {
	speech, rate := wav(t, "in_SNR15.wav")
	var sum float64
	for _, v := range speech {
		sum += float64(v) * float64(v)
	}
	r := newRoom(rate)
	r.run(5, func(int) float64 { return r.hum(20) })
	before := heldPower(r.f)
	music := r.chords(math.Sqrt(sum/float64(len(speech))), 0)
	r.run(25, music)
	if d := heldPower(r.f) - before; d <= vad {
		t.Fatalf("the noise held rose by %.1f dB: the music was not learned, so this shows nothing", d)
	}

	// How much of the voice is in the output, at the delay where the most of it is.
	var voice, out []float64
	hop := r.f.Hop()
	for h := range 6 * rate / hop {
		copy(r.buf, r.buf[hop:])
		fresh := r.buf[r.f.Frame()-hop:]
		for i := range fresh {
			at := h*hop + i
			v := float64(speech[at%len(speech)])
			voice = append(voice, v)
			fresh[i] = v + music(at)
		}
		r.f.Push(r.buf, r.out)
		out = append(out, r.out...)
	}
	var kept float64
	for lag := 0; lag <= r.f.Frame(); lag++ {
		var both, alone float64
		for i := lag; i < len(out); i++ {
			both += out[i] * voice[i-lag]
			alone += voice[i-lag] * voice[i-lag]
		}
		kept = max(kept, both/alone)
	}
	if lost := -20 * math.Log10(kept+1e-9); lost > 6 {
		t.Errorf("%.1f dB of the voice lost, want 6 or less", lost)
	}
}
