package media

import (
	"bytes"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
)

// A streamed WAVE at a rate of its own keeps its whole length: the converter is run out at the end.
func TestStreamWAVKeepsItsTail(t *testing.T) {
	const secs = 1.0
	var got, rate int
	if err := streamWAV(bytes.NewReader(toneWAV(440, 22050, secs, 8000)), func(b []byte, r int) { got += len(b) / 2; rate = r }); err != nil {
		t.Fatal(err)
	}
	want := int(secs * float64(rate))
	if rate != speaker.Rate || got < want-rate/1000 {
		t.Fatalf("got %d samples at %d Hz, want about %d", got, rate, want)
	}
}

// A WAVE at a rate the converter has no filter for still plays, brought to the voice rate.
func TestStreamWAVOddRate(t *testing.T) {
	var got, rate int
	if err := streamWAV(bytes.NewReader(toneWAV(300, 12345, 0.5, 8000)), func(b []byte, r int) { got += len(b) / 2; rate = r }); err != nil {
		t.Fatalf("an odd rate was refused: %v", err)
	}
	if got == 0 || rate == 0 {
		t.Fatalf("nothing came out (%d samples at %d Hz)", got, rate)
	}
}

type countOut struct{ queued, played int }

func (c *countOut) PlayVoiceAt(m []int16, _ int) { c.played += len(m) }
func (c *countOut) Queued() int                  { return c.queued }

// Speech that changes rate mid-way plays what was held and then waits only the resume cushion.
func TestTakeAtRateChangeKeepsFlowing(t *testing.T) {
	s := &SpeechStream{Buffer: AnnounceBuffer}
	out := &countOut{}
	piece := func(n int) []byte { return make([]byte, 2*n) }
	s.TakeAt(piece(speaker.VoiceRate/10), speaker.VoiceRate, out) // 100 ms held, under the cushion
	out.queued = 1
	if !s.TakeAt(piece(speaker.Rate/10), speaker.Rate, out) {
		t.Fatal("after a rate change, 100 ms at the new rate waited for a whole new start cushion")
	}
	if out.played == 0 {
		t.Fatal("what was held at the old rate was not played")
	}
}

// A WAVE header whose rate or channels no speech has is refused before anything is sized from it: a
// rate near 4 GHz on 65535 channels once asked for terabytes of buffer and took the daemon down.
func TestStreamWAVRefusesAHeaderNoSpeechHas(t *testing.T) {
	for _, c := range []struct{ channels, rate int }{
		{1, 0}, {1, 1000}, {1, 4_000_000_000}, {65535, 48000}, {65535, 4_000_000_000}, {9, 16000},
	} {
		body := append(wavHeader(c.channels, c.rate), make([]byte, 64)...)
		if err := streamWAV(bytes.NewReader(body), func([]byte, int) {}); err == nil {
			t.Errorf("%d channels at %d Hz were taken", c.channels, c.rate)
		}
	}
	for _, c := range []struct{ channels, rate int }{{1, 8000}, {2, 192000}, {8, 48000}} {
		body := append(wavHeader(c.channels, c.rate), make([]byte, 64)...)
		if err := streamWAV(bytes.NewReader(body), func([]byte, int) {}); err != nil {
			t.Errorf("%d channels at %d Hz were refused: %v", c.channels, c.rate, err)
		}
	}
}
