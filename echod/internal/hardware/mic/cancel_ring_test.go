package mic

import (
	"math"
	"math/rand/v2"
	"testing"
	"time"
)

// A cold canceller (the first call after a boot) hears the device's own ring, the default Old phone
// bell or the chime, then the call comes up and the far end talks with nobody in the room: the far
// end's voice must never pass for someone near ([ring]'s review of v1.6.72; probes by [ring]).
func TestTheRingNeverMakesTheFarEndPassForNear(t *testing.T) {
	type tc struct {
		sec, gap float64
		real     string
	}
	cases := []tc{{2, 0.2, "bell"}, {0.5, 0.2, "bell"}, {2, 0, "bell"}, {0.85, 0.2, "chime"}}
	for _, cs := range cases {
		chimeSec := cs.sec
		c := newCanceller()
		now := time.Unix(1_700_000_000, 0)
		c.now = func() time.Time { return now }
		c.active.Store(true)
		s := &Source{cancel: c}
		for i := range 50 {
			c.updateFloor(meanSquare(cancelNoise(-51, uint64(10+i))))
			now = now.Add(20 * time.Millisecond)
		}
		chimeN := int(chimeSec * Rate)
		gapN := int(cs.gap * Rate)
		farN := 4 * Rate
		totalN := chimeN + gapN + farN
		ref := make([]int16, totalN)
		realRing := ringBell()
		if cs.real == "chime" {
			realRing = ringChime()
		}
		for i := 0; i < chimeN && i < len(realRing); i++ {
			ref[i] = realRing[i]
		}
		far := speechLikeFarEnd(farN, -22, farN, 42)
		copy(ref[chimeN+gapN:], far)
		rng := rand.New(rand.NewPCG(1, 2))
		early := make([]float64, 512)
		early[24] = 0.8
		for k := 25; k < len(early); k++ {
			early[k] = (rng.Float64()*2 - 1) * 0.14 * math.Exp(-float64(k-24)/90)
		}
		noiseRMS := math.Pow(10, -51.0/20) * fullScale
		micSig := make([]int16, totalN)
		for i := range totalN {
			var e float64
			for k, h := range early {
				if i-k >= 0 {
					e += h * float64(ref[i-k])
				}
			}
			v := e + rng.NormFloat64()*noiseRMS
			micSig[i] = int16(max(min(v, math.MaxInt16), math.MinInt16))
		}
		falseFrames, first := 0, -1
		var firstInfo NearOverEchoInfo
		for f := 0; f*FrameSamples+FrameSamples <= totalN; f++ {
			at := f * FrameSamples
			if at == chimeN {
				s.ResetNear() // the call comes up (phone.talk)
			}
			m, r := micSig[at:at+FrameSamples], ref[at:at+FrameSamples]
			out, erleDB, err := c.process(m, r)
			if err != nil {
				t.Fatal(err)
			}
			c.erle.Store(int64(erleDB * 1000))
			c.noteNear(m, out, r, erleDB)
			if at >= chimeN && s.NearOverEcho() {
				if first < 0 {
					first, firstInfo = at, s.NearOverEchoInfo()
				}
				falseFrames++
			}
			now = now.Add(20 * time.Millisecond)
		}
		if falseFrames > 0 {
			t.Errorf("%s %.2fs, gap %.1fs: far-end-only frames with NearOverEcho=%d, first at %.2fs, info=%+v", cs.real, chimeSec, cs.gap, falseFrames, float64(first)/Rate, firstInfo)
		}
	}
}

func ringBell() []int16 {
	const (
		rate   = 16000
		strike = rate / 20
		on     = 2 * rate
		cycle  = 6 * rate
	)
	type partial struct{ ratio, gain, decay float64 }
	partials := []partial{{1, 1, 0.15}, {2.76, 0.45, 0.07}, {4.9, 0.2, 0.03}}
	bells := []float64{1180, 1420}
	sum := make([]float64, cycle)
	for at, b := 0, 0; at < on; at, b = at+strike/2, 1-b {
		for _, pt := range partials {
			f := bells[b] * pt.ratio
			for i := 0; at+i < cycle && float64(i)/rate < 6*pt.decay; i++ {
				t := float64(i) / rate
				sum[at+i] += pt.gain * math.Exp(-t/pt.decay) * math.Sin(2*math.Pi*f*t)
			}
		}
	}
	peak := 0.0
	for _, v := range sum {
		peak = math.Max(peak, math.Abs(v))
	}
	out := make([]int16, cycle)
	for i, v := range sum {
		out[i] = int16(9000 * v / peak)
	}
	return out
}

func ringChime() []int16 {
	const rate = 16000
	var out []int16
	burst := func(f1, f2 float64, ms int) {
		n := rate * ms / 1000
		for i := 0; i < n; i++ {
			t := float64(i) / rate
			env := math.Min(1, math.Min(float64(i), float64(n-i))/(rate/100))
			v := 0.5*math.Sin(2*math.Pi*f1*t) + 0.5*math.Sin(2*math.Pi*f2*t)
			out = append(out, int16(9000*env*v))
		}
	}
	burst(660, 880, 350)
	out = append(out, make([]int16, rate*150/1000)...)
	burst(880, 1100, 350)
	return out
}
