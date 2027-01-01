package ultrasound

import (
	"encoding/binary"
	"math"
	"math/rand"
	"testing"
	"time"
)

// clicky is room's still room, three microphones at 96 kHz, with a click on microphone 0 alone every
// second: for 250 ms the tone as that microphone hears it wobbles in level by depth, at random within
// 300 Hz either side, so its energy is on both sides of the tone and in the motion band, as the
// single-microphone clicks in raw captures from an Echo Dot 5th gen were (#1077). The other two
// microphones hear the room as it is.
func clicky(hz int, seconds, depth float64, seed int64) []byte {
	const ch = 6
	n := int(seconds * testRate)
	out := make([]byte, n*ch*4)
	rng := rand.New(rand.NewSource(seed))
	tone := math.Pow(10, -30.0/20)
	noise := math.Pow(10, -70.0/20)
	clickLen := int(0.25 * testRate)
	// The wobble: a dozen tones of random phase between 20 and 300 Hz, so nothing of it reaches the
	// noise band, at a standard deviation of 1.
	var wf, wp [12]float64
	for k := range wf {
		wf[k], wp[k] = 20+280*rng.Float64(), 2*math.Pi*rng.Float64()
	}
	norm := 1 / math.Sqrt(float64(len(wf))/2)
	for i := range n {
		t := float64(i) / testRate
		var wob float64
		for k := range wf {
			wob += math.Sin(2*math.Pi*wf[k]*t + wp[k])
		}
		in := i % testRate
		env := 0.0
		if in < clickLen {
			env = 0.5 - 0.5*math.Cos(2*math.Pi*float64(in)/float64(clickLen))
		}
		for m := range 3 {
			a := tone
			if m == 0 {
				a *= 1 + depth*env*wob*norm
			}
			v := a*math.Cos(2*math.Pi*float64(hz)*t+float64(m)) + noise*rng.NormFloat64()
			binary.LittleEndian.PutUint32(out[(i*ch+m)*4:], uint32(int32(v*(1<<31-1))))
		}
	}
	return out
}

// A click on one microphone reads as movement on that microphone alone, and the vote does not take
// it at any sensitivity, though the most of the three (what the detector went by before) crosses
// sensitivity 1's threshold. Somebody moving is seen on every microphone and is still taken.
func TestAClickOnOneMicrophoneIsNotMovement(t *testing.T) {
	rs := readings(t, 40000, clicky(40000, 6, 0.01, 7))
	if len(rs) < 40 {
		t.Fatalf("%d readings out of six seconds", len(rs))
	}
	var lone, others float64
	for _, r := range rs {
		if len(r.mics) != 3 {
			t.Fatalf("a reading has %d microphones' motion, want 3", len(r.mics))
		}
		lone = max(lone, r.mics[0])
		others = max(others, r.mics[1], r.mics[2])
	}
	t.Logf("the click reads up to %.1f dB on its microphone, the others up to %.1f dB", lone, others)
	if lone <= thresholdFor(1) {
		t.Fatalf("the click reads only %.1f dB on its microphone: the test does not show what it is for", lone)
	}
	if others > thresholdFor(100) {
		t.Fatalf("the other microphones read %.1f dB of the click", others)
	}
	for _, s := range []int{1, 50, 100} {
		d := detector{threshold: thresholdFor(s)}
		var maxed detector // the same readings, the most of the microphones only
		maxed.threshold = d.threshold
		now := time.Unix(0, 0)
		took := false
		for _, r := range rs {
			now = now.Add(64 * time.Millisecond)
			if d.take(r, now) {
				t.Fatalf("sensitivity %d: a click on one microphone was taken for movement", s)
			}
			took = maxed.take(reading{carrier: r.carrier, motion: r.motion}, now) || took
		}
		if !took {
			t.Errorf("sensitivity %d: the most of the microphones never crossed; the click is too weak to show the vote", s)
		}
	}

	d := detector{threshold: thresholdFor(1)}
	now := time.Unix(0, 0)
	seen := false
	for _, r := range readings(t, 40000, room(40000, 4, 180, 8)) {
		now = now.Add(64 * time.Millisecond)
		seen = d.take(r, now) || seen
	}
	if !seen {
		t.Error("movement on every microphone was not taken at sensitivity 1")
	}
}

// The vote: two microphones of two or more, the one there is of one, and a reading without each
// microphone's motion goes by its own.
func TestTheVote(t *testing.T) {
	for _, c := range []struct {
		mics []float64
		want bool
	}{
		{[]float64{12, 0, 0}, false},
		{[]float64{12, 7, 0}, true},
		{[]float64{5, 5, 5}, false},
		{[]float64{12, 0, 0, 0}, false},
		{[]float64{0, 0, 7, 8}, true},
		{[]float64{7}, true},
		{[]float64{5}, false},
	} {
		if got := moved(reading{carrier: 40, mics: c.mics}, 6); got != c.want {
			t.Errorf("%v over 6 dB: %v, want %v", c.mics, got, c.want)
		}
	}
	if !moved(reading{carrier: 40, motion: 7}, 6) || moved(reading{carrier: 40, motion: 5}, 6) {
		t.Error("a reading without each microphone's motion is not taken by its own")
	}
}
