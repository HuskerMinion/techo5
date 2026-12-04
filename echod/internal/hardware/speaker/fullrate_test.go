package speaker

import (
	"math"
	"testing"
)

// heldPlayback is a playback device that takes everything, so Play queues rather than drops.
type heldPlayback struct{}

func (heldPlayback) Write(p []byte) (int, error) { return len(p), nil }
func (heldPlayback) Close() error                { return nil }
func (heldPlayback) Delay() (int, error)         { return 0, nil }

func heldPlayer() *Player {
	p := newTestPlayer()
	p.pb = heldPlayback{}
	p.voice = &sinc{}
	return p
}

// toneAt is n samples of a sine at hz, sampled at rate, at amplitude.
func toneAt(hz float64, rate, n int, amplitude float64) []int16 {
	out := make([]int16, n)
	for i := range out {
		out[i] = int16(amplitude * math.Sin(2*math.Pi*hz*float64(i)/float64(rate)))
	}
	return out
}

// level is the amplitude of the hz component of x, sampled at rate (one DFT bin, Hann-windowed).
func level(x []float64, hz float64, rate int) float64 {
	var re, im, wsum float64
	for i, v := range x {
		w := 0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/float64(len(x)-1))
		a := 2 * math.Pi * hz * float64(i) / float64(rate)
		re += w * v * math.Cos(a)
		im += w * v * math.Sin(a)
		wsum += w
	}
	return 2 * math.Hypot(re, im) / wsum
}

// heard plays everything queued, a period at a time, and returns the left channel of what went out.
func heard(t *testing.T, p *Player) []float64 {
	t.Helper()
	var left []float64
	for p.Queued() > 0 {
		for i, v := range played(t, p) {
			if i%Channels == 0 {
				left = append(left, float64(v))
			}
		}
	}
	return left
}

// Speech at the card's rate is queued as it is, a stereo frame for every sample (#858): a second of it
// plays for a second, and a 10 kHz tone in it, above anything the voice rate can carry, reaches the
// speaker's output.
func TestSpeechAtTheCardsRateKeepsItsTreble(t *testing.T) {
	p := heldPlayer()
	in := toneAt(10000, Rate, Rate, 8000)
	p.PlayVoiceAt(in, Rate)
	if got := p.Queued(); got != len(in) {
		t.Fatalf("queued %d frames for %d samples", got, len(in))
	}
	out := heard(t, p)
	mid := out[Rate/4 : 3*Rate/4]
	if got, want := level(mid, 10000, Rate), 8000*voiceHeadroom; math.Abs(got-want) > 0.05*want {
		t.Fatalf("10 kHz came out at %.0f, want about %.0f", got, want)
	}
}

// A reply is as loud at the card's rate as at the voice rate, so the lanes keep their balance: the same
// 1 kHz tone through either path comes out at the same level.
func TestSpeechIsAsLoudAtEitherRate(t *testing.T) {
	slow := heldPlayer()
	slow.PlayVoiceAt(toneAt(1000, VoiceRate, VoiceRate, 8000), VoiceRate)
	fast := heldPlayer()
	fast.PlayVoiceAt(toneAt(1000, Rate, Rate, 8000), Rate)

	a, b := heard(t, slow), heard(t, fast)
	if len(a) < Rate || len(b) < Rate {
		t.Fatalf("played %d and %d frames, want a second of each", len(a), len(b))
	}
	la := level(a[Rate/4:3*Rate/4], 1000, Rate)
	lb := level(b[Rate/4:3*Rate/4], 1000, Rate)
	if db := 20 * math.Log10(lb/la); math.Abs(db) > 0.2 {
		t.Fatalf("voice rate %.0f, card rate %.0f: %.2f dB apart", la, lb, db)
	}
}

// Speech at a rate of its own is brought to the card's, keeping its length.
func TestSpeechAtAnotherRateIsBroughtToTheCards(t *testing.T) {
	p := heldPlayer()
	p.PlayVoiceAt(toneAt(1000, 24000, 24000, 8000), 24000)
	if frames := p.Queued(); frames < Rate-100 || frames > Rate+100 {
		t.Fatalf("a second at 24 kHz queued %d frames, want about %d", frames, Rate)
	}
}

// Every output on every board takes speech at Rate without the speech path converting it again: the
// card runs at Rate or a whole multiple of it, which the write loop makes after the mix.
func TestTheCardRunsAtAWholeMultipleOfTheMix(t *testing.T) {
	for _, out := range []Output{OutputSpeaker, OutputHeadphone} {
		f := formatFor(out)
		if f.rate < Rate || f.rate%Rate != 0 {
			t.Errorf("output %v: the card runs at %d Hz, not a whole multiple of %d", out, f.rate, Rate)
		}
	}
}
