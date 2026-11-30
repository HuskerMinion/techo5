package agc

import (
	"math"
	"math/rand/v2"
	"testing"
)

const rate = 16000

// dbfs is the RMS of s in dBFS.
func dbfs(s []int16) float64 {
	var sum float64
	for _, v := range s {
		sum += float64(v) * float64(v)
	}
	return 20 * math.Log10(math.Sqrt(sum/float64(len(s)))/fullScale)
}

func peakOf(s []int16) int {
	p := 0
	for _, v := range s {
		p = max(p, int(v), -int(v))
	}
	return p
}

// talk is seconds of something like speech at levelDBFS RMS over a room at floorDBFS: 300 ms syllables
// of a few harmonics, each with a short gap, over white noise.
func talk(seconds, levelDBFS, floorDBFS float64, r *rand.Rand) []int16 {
	n := int(seconds * rate)
	out := make([]int16, n)
	amp := math.Pow(10, levelDBFS/20) * fullScale * math.Sqrt2 / math.Sqrt(1+0.25+0.0625)
	noise := math.Pow(10, floorDBFS/20) * fullScale
	for i := range out {
		t := float64(i) / rate
		v := 0.0
		if math.Mod(t, 0.35) < 0.3 {
			v = amp * (math.Sin(2*math.Pi*180*t) + 0.5*math.Sin(2*math.Pi*360*t) + 0.25*math.Sin(2*math.Pi*720*t))
		}
		v += noise * r.NormFloat64()
		out[i] = int16(max(min(math.Round(v), 32767), -32768))
	}
	return out
}

func room(seconds, floorDBFS float64, r *rand.Rand) []int16 {
	return talk(seconds, -200, floorDBFS, r)
}

func process(a *AGC, s []int16) []int16 {
	out := append([]int16(nil), s...)
	for i := 0; i < len(out); i += 320 {
		a.Process(out[i:min(i+320, len(out))])
	}
	return out
}

// Speech 20 dB under the target comes up to it within a couple of seconds and stays there.
func TestSpeechReachesTheTarget(t *testing.T) {
	target, _ := TargetFor(31)
	a := New(rate, target, State{})
	r := rand.New(rand.NewPCG(1, 2))
	in := append(room(1, -75, r), talk(6, target-20, -75, r)...)
	out := process(a, in)

	last := out[len(out)-2*rate:]
	if got := dbfs(last); math.Abs(got-target) > 1.5 {
		t.Errorf("speech after 5 s is at %.1f dBFS, want %.1f within 1.5 dB", got, target)
	}
	if a.Clipped != 0 {
		t.Errorf("%d samples clipped", a.Clipped)
	}
}

// Loud speech comes down to the target as well: it is a leveler, not only a boost.
func TestLoudSpeechComesDown(t *testing.T) {
	target, _ := TargetFor(31)
	a := New(rate, target, State{})
	r := rand.New(rand.NewPCG(3, 4))
	in := append(room(1, -70, r), talk(3, target+8, -70, r)...)
	out := process(a, in)
	if got := dbfs(out[len(out)-rate:]); math.Abs(got-target) > 1.5 {
		t.Errorf("loud speech is at %.1f dBFS, want %.1f within 1.5 dB", got, target)
	}
}

// A talker starting loud at full gain is not clipped: the block that would go over gets less, at once.
func TestNothingClips(t *testing.T) {
	target, _ := TargetFor(31)
	r := rand.New(rand.NewPCG(5, 6))
	for _, level := range []float64{-30, -12, -3, 0} {
		a := New(rate, target, State{Gain: float32(math.Pow(10, MaxGainDB/20)), Floor: 3})
		in := append(room(0.5, -80, r), talk(2, level, -80, r)...)
		out := process(a, in)
		limit := int(math.Pow(10, PeakDBFS/20)*fullScale) + 1
		if p := peakOf(out); p > limit {
			t.Errorf("speech at %v dBFS: peak %d over the limit %d", level, p, limit)
		}
		if a.Clipped != 0 {
			t.Errorf("speech at %v dBFS: %d samples clipped", level, a.Clipped)
		}
	}
}

// A very quiet talker gets MaxGainDB and no more.
func TestTheGainIsCapped(t *testing.T) {
	target, _ := TargetFor(31)
	a := New(rate, target, State{})
	r := rand.New(rand.NewPCG(7, 8))
	quiet := target - 40
	in := append(room(1, -90, r), talk(8, quiet, -90, r)...)
	out := process(a, in)
	if g := a.GainDB(); g > MaxGainDB+0.01 {
		t.Errorf("gain %.2f dB, want at most %v", g, MaxGainDB)
	}
	got := dbfs(out[len(out)-rate:]) - dbfs(in[len(in)-rate:])
	if math.Abs(got-MaxGainDB) > 0.5 {
		t.Errorf("a quiet talker came up %.1f dB, want the cap of %v", got, MaxGainDB)
	}
}

// A room on its own is never taken for speech: steady noise, loud or soft, leaves the gain at unity.
func TestNoiseAloneIsNotRaised(t *testing.T) {
	target, _ := TargetFor(31)
	r := rand.New(rand.NewPCG(9, 10))
	for _, floor := range []float64{-70, -55, -40} {
		a := New(rate, target, State{})
		in := room(5, floor, r)
		out := process(a, in)
		if d := dbfs(out) - dbfs(in); math.Abs(d) > 0.1 {
			t.Errorf("a room at %v dBFS came out %.2f dB louder", floor, d)
		}
	}
}

// The room's floor is kept noiseUnderDB under the target however quiet the talker: in a noisy room a far
// talker is brought up only as far as the room allows, and the pauses stay well under the speech.
func TestTheRoomStaysUnderTheTarget(t *testing.T) {
	target, _ := TargetFor(31)
	a := New(rate, target, State{})
	r := rand.New(rand.NewPCG(11, 12))
	floor := -50.0
	in := append(room(2, floor, r), talk(6, floor+12, floor, r)...)
	in = append(in, room(2, floor, r)...)
	out := process(a, in)
	pause := out[len(out)-rate:]
	if got := dbfs(pause); got > target-noiseUnderDB+1 {
		t.Errorf("the room between words came out at %.1f dBFS, want at most %.1f", got, target-noiseUnderDB)
	}
}

// Primed on a wake word in the history, the first syllables of a request are already at the target,
// where a fresh leveler would still be climbing.
func TestPrimeLevelsTheFirstSyllables(t *testing.T) {
	target, _ := TargetFor(31)
	r := rand.New(rand.NewPCG(13, 14))
	level := target - 15
	history := append(room(0.4, -75, r), talk(0.7, level, -75, r)...)
	request := talk(0.3, level, -75, r)

	primed := New(rate, target, State{})
	primed.Prime(history, rate)
	got := dbfs(process(primed, request))
	if math.Abs(got-target) > 2 {
		t.Errorf("primed: the first 300 ms at %.1f dBFS, want %.1f within 2 dB", got, target)
	}

	fresh := New(rate, target, State{})
	if f := dbfs(process(fresh, request)); f > got-5 {
		t.Errorf("fresh: the first 300 ms at %.1f dBFS, which priming should beat by 5 dB (%.1f)", f, got)
	}
}

// The gain moves smoothly: no block's gain differs from the last by more than the fastest rise allows,
// so a word is not pumped.
func TestTheGainRisesSmoothly(t *testing.T) {
	target, _ := TargetFor(31)
	a := New(rate, target, State{})
	r := rand.New(rand.NewPCG(15, 16))
	in := append(room(1, -75, r), talk(4, target-20, -75, r)...)
	prev := a.GainDB()
	worst := 0.0
	for i := 0; i < len(in); i += a.block {
		a.Process(in[i:min(i+a.block, len(in))])
		worst = max(worst, a.GainDB()-prev)
		prev = a.GainDB()
	}
	if most := releaseDBPerS * float64(a.block) / rate; worst > most+0.01 {
		t.Errorf("the gain rose %.2f dB in one block, want at most %.2f", worst, most)
	}
}

// No request for auto gain is no target.
func TestNoAutoGainIsNoTarget(t *testing.T) {
	if _, ok := TargetFor(0); ok {
		t.Error("auto gain 0 gave a target")
	}
	if db, ok := TargetFor(31); !ok || db != TopTargetDBFS {
		t.Errorf("auto gain 31: %v %v, want %v", db, ok, TopTargetDBFS)
	}
	if db, _ := TargetFor(10); math.Abs(db-20*math.Log10(3000.0/fullScale)) > 1e-9 {
		t.Errorf("auto gain 10: %.2f dBFS, want Home Assistant's 3000 of full scale", db)
	}
}

// One 20 ms frame, as the turn sends them.
func BenchmarkProcess(b *testing.B) {
	target, _ := TargetFor(31)
	a := New(rate, target, State{})
	r := rand.New(rand.NewPCG(17, 18))
	in := talk(2, -40, -70, r)
	frame := make([]int16, 320)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		off := (i * 320) % (len(in) - 320)
		copy(frame, in[off:off+320])
		a.Process(frame)
	}
}
