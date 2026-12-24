package endpoint

import (
	"math"
	"math/rand"
	"testing"
)

// sound is a second of a room at 45, with add laid over it from 0.4 s on.
func sound(add func(t float64) float64) []int16 {
	r := rand.New(rand.NewSource(1))
	out := make([]int16, 16000)
	for i := range out {
		v := r.NormFloat64() * 45
		if t := float64(i)/16000 - 0.4; t >= 0 {
			v += add(t)
		}
		out[i] = int16(max(min(v, 32767), -32768))
	}
	return out
}

// voice is a voice of a pitch, for long seconds: the harmonics of a vowel, falling a little.
func voice(pitch, long float64) func(float64) float64 {
	return func(t float64) (v float64) {
		if t > long {
			return 0
		}
		for h := 1.0; h*pitch < 3000; h++ {
			near := math.Exp(-math.Pow((h*pitch-600)/400, 2)) + 0.2
			v += 900 * near * math.Sin(2*math.Pi*h*pitch*(t-0.1*t*t))
		}
		return v * math.Sin(math.Pi*t/long)
	}
}

func TestVoiced(t *testing.T) {
	r := rand.New(rand.NewSource(2))
	thud := func(t float64) float64 {
		return math.Exp(-t/0.03) * (2000*math.Sin(2*math.Pi*110*t) + 900*r.NormFloat64())
	}
	for _, c := range []struct {
		name string
		add  func(float64) float64
		want bool
	}{
		{"a low voice", voice(95, 0.35), true},
		{"a voice", voice(130, 0.3), true},
		{"a high voice", voice(260, 0.3), true},
		{"the room", func(float64) float64 { return 0 }, false},
		{"a thud", thud, false},
		{"a hiss", func(t float64) float64 { return 800 * r.NormFloat64() }, false},
		{"a ring", func(t float64) float64 { return 3000 * math.Exp(-t/0.3) * math.Sin(2*math.Pi*1700*t) }, false},
	} {
		if got := Voiced(sound(c.add)); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
	if Voiced(nil) || Voiced(make([]int16, 16000)) {
		t.Error("a voice in silence")
	}
}

// Loud is about how long the sound lasts, and none for a room.
func TestLoud(t *testing.T) {
	hold := func(long float64) func(float64) float64 {
		return func(t float64) float64 {
			if t > long {
				return 0
			}
			return 2000 * math.Sin(2*math.Pi*200*t)
		}
	}
	for _, want := range []float64{0, 0.08, 0.3} {
		if got := Loud(sound(hold(want))).Seconds(); math.Abs(got-want) > 0.021 {
			t.Errorf("%v s of sound: %v", want, got)
		}
	}
	if Loud(nil) != 0 || Loud(make([]int16, 16000)) != 0 {
		t.Error("something loud in silence")
	}
}

// A second of a running tap: loud all through, so that every window is looked at.
func BenchmarkVoiced(b *testing.B) {
	r := rand.New(rand.NewSource(3))
	pcm := sound(func(float64) float64 { return 2000 * r.NormFloat64() })
	b.ReportAllocs()
	for b.Loop() {
		if Voiced(pcm) {
			b.Fatal("a voice in a hiss")
		}
	}
}
