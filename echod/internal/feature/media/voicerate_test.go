package media

import (
	"math"
	"slices"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
)

// Speech in pieces comes out as the same signal as speech whole, at the length it has: a seam at every
// join is a click ten times a second.
func TestVoiceRaterJoinsPiecesAsOneSignal(t *testing.T) {
	for _, rate := range []int{16000, 22050, 24000, 48000} {
		in := make([]int16, rate) // a second
		for i := range in {
			in[i] = int16(8000 * math.Sin(2*math.Pi*440*float64(i)/float64(rate)))
		}
		convert := func(sizes ...int) []int16 {
			v, err := NewVoiceRater(rate, 0)
			if err != nil {
				t.Fatal(err)
			}
			var out []int16
			for rest, i := in, 0; len(rest) > 0; i++ {
				n := min(sizes[i%len(sizes)], len(rest))
				out = append(out, v.Run(rest[:n])...)
				rest = rest[n:]
			}
			return append(out, v.Finish()...)
		}
		whole := convert(len(in))
		if want := SpeechRate(rate); len(whole) != want {
			t.Errorf("%d Hz: a second came out as %d samples, want %d", rate, len(whole), want)
		}
		if !slices.Equal(convert(1, 1023, 7, 4096), whole) {
			t.Errorf("%d Hz: speech in pieces is not the speech whole", rate)
		}
	}
}

// Speech made at 24 kHz keeps what it has above 8 kHz: brought to the voice rate, that was cut off and the
// reply sounded duller than a sound of the owner's own beside it.
func TestVoiceRaterKeepsTheBand(t *testing.T) {
	const rate, tone = 24000, 10000
	in := make([]int16, rate)
	for i := range in {
		in[i] = int16(8000 * math.Sin(2*math.Pi*tone*float64(i)/rate))
	}
	level := func(to int) float64 {
		v, err := NewVoiceRater(rate, to)
		if err != nil {
			t.Fatal(err)
		}
		out := append(v.Run(in), v.Finish()...)
		return math.Sqrt(SumSquares(out)/float64(len(out))) / math.Sqrt(SumSquares(in)/float64(len(in)))
	}
	if got := level(0); got < 0.9 || got > 1.1 {
		t.Errorf("a 10 kHz tone came out at %.2f of its level, want all of it", got)
	}
	if got := level(speaker.VoiceRate); got > 0.1 {
		t.Errorf("at the voice rate a 10 kHz tone came out at %.2f of its level, want none: it folds back", got)
	}
}

// Speech asked for at a rate comes at it, whatever it was made at, and at the length it has.
func TestVoiceRaterToARate(t *testing.T) {
	for _, rate := range []int{16000, 22050, 24000, 48000} {
		for _, to := range []int{speaker.VoiceRate, speaker.Rate} {
			v, err := NewVoiceRater(rate, to)
			if err != nil {
				t.Fatal(err)
			}
			if n := len(v.Run(make([]int16, rate))) + len(v.Finish()); v.Rate() != to || n != to {
				t.Errorf("%d Hz to %d: a second came out as %d samples at %d", rate, to, n, v.Rate())
			}
		}
	}
}

func TestVoiceRaterRefusesARateNoSpeechIsAt(t *testing.T) {
	for _, rate := range []int{0, -1, 100, 10_000_000} {
		if _, err := NewVoiceRater(rate, 0); err == nil {
			t.Errorf("%d Hz was taken", rate)
		}
	}
}
