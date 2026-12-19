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
			v, err := NewVoiceRater(rate)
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
		if len(whole) != speaker.VoiceRate {
			t.Errorf("%d Hz: a second came out as %d samples, want %d", rate, len(whole), speaker.VoiceRate)
		}
		if !slices.Equal(convert(1, 1023, 7, 4096), whole) {
			t.Errorf("%d Hz: speech in pieces is not the speech whole", rate)
		}
	}
}

func TestVoiceRaterRefusesARateNoSpeechIsAt(t *testing.T) {
	for _, rate := range []int{0, -1, 100, 10_000_000} {
		if _, err := NewVoiceRater(rate); err == nil {
			t.Errorf("%d Hz was taken", rate)
		}
	}
}
