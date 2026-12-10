package mic

import (
	"math"
	"math/rand/v2"
	"testing"
	"time"
)

// A cold canceller hears a two-tone chime (the ring of a call), then far-end speech only, with nobody
// in the room: the chime, which a filter cancels in milliseconds without learning the room, must not
// make the far end's voice pass for someone near (from [ring]'s review of v1.6.72).
func TestAChimeBeforeFarEndSpeechIsNoNearVoice(t *testing.T) {
	for _, chimeSec := range []float64{0, 0.02, 0.35, 1.0} {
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
		gapN := Rate / 5
		farN := 4 * Rate
		totalN := chimeN + gapN + farN
		ref := make([]int16, totalN)
		amp := math.Pow(10, -25.0/20) * fullScale / math.Sqrt(2) // two tones share -25 dBFS
		for i := 0; i < chimeN; i++ {
			tt := float64(i) / Rate
			ref[i] = int16(amp * (math.Sin(2*math.Pi*660*tt) + math.Sin(2*math.Pi*880*tt)) / math.Sqrt(2) * math.Sqrt(2))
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
			t.Errorf("chime %.2fs: far-end-only frames with NearOverEcho=%d first at %.2fs info=%+v", chimeSec, falseFrames, float64(first)/Rate, firstInfo)
		}
	}
}
