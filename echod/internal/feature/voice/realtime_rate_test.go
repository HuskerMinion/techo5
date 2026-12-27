package voice

import (
	"math"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
)

// A realtime answer arrives at 24 kHz in pieces. What is above 8 kHz in it, most of an s, has to stay where
// it was: folded back down it is a hiss at 6 kHz for a tone at 10.
func TestRealtimeAnswerKeepsItsBand(t *testing.T) {
	const from, tone, ghost = 24000, 10000.0, 6000.0
	in := make([]int16, from)
	for i := range in {
		in[i] = int16(10000 * math.Sin(2*math.Pi*tone*float64(i)/from))
	}
	turn := &rtTurn{}
	var out []int16
	for i := 0; i < len(in); i += 777 {
		out = append(out, turn.voice(in[i:min(i+777, len(in))], from)...)
	}
	out = append(out, turn.voiceEnd()...)
	if turn.to != speaker.Rate {
		t.Fatalf("plays at %d, want %d", turn.to, speaker.Rate)
	}
	if want := len(in) * speaker.Rate / from; len(out) != want {
		t.Errorf("%d samples out, want %d", len(out), want)
	}
	level := func(hz float64) float64 {
		var re, im float64
		for i, s := range out {
			a := 2 * math.Pi * hz * float64(i) / float64(turn.to)
			re += float64(s) * math.Cos(a)
			im += float64(s) * math.Sin(a)
		}
		return 2 * math.Hypot(re, im) / float64(len(out))
	}
	if l := level(tone); l < 8000 {
		t.Errorf("the tone came out at %.0f, want about 10000", l)
	}
	if l := level(ghost); l > 10 {
		t.Errorf("a ghost at %.0f Hz of %.0f", ghost, l)
	}
}
