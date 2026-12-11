package aec

import (
	"encoding/binary"
	"math"
	"math/rand/v2"
	"os"
	"testing"
)

// A two-tone chime is narrowband and white-ish noise is broadband; silence is neither.
func TestBandCheck(t *testing.T) {
	frame := make([]int16, 320)
	var tone BandCheck
	var last bool
	for f := range 50 {
		for i := range frame {
			tt := float64(f*len(frame)+i) / 16000
			frame[i] = int16(3000 * (math.Sin(2*math.Pi*660*tt) + math.Sin(2*math.Pi*880*tt)))
		}
		last = tone.Frame(frame)
	}
	if last {
		t.Error("a 660+880 Hz chime counted as broadband")
	}
	var noise BandCheck
	rng := rand.New(rand.NewPCG(3, 4))
	for range 50 {
		var lp float64
		for i := range frame {
			lp = 0.5*lp + rng.NormFloat64()
			frame[i] = int16(2000 * lp)
		}
		last = noise.Frame(frame)
	}
	if !last {
		t.Error("noise did not count as broadband")
	}
	// A chime's onset is not broadband either, before the predictor has locked on.
	var onset BandCheck
	for f := range 3 {
		for i := range frame {
			tt := float64(f*len(frame)+i) / 16000
			frame[i] = int16(3000 * (math.Sin(2*math.Pi*660*tt) + math.Sin(2*math.Pi*880*tt)))
		}
		if onset.Frame(frame) {
			t.Errorf("a chime's frame %d counted as broadband", f)
		}
	}
	var quiet BandCheck
	clear(frame)
	if quiet.Frame(frame) {
		t.Error("silence counted as broadband")
	}
}

// darkSpeech is a recorded voice through a steep low-pass (four poles, a few hundred Hz): what reaches the
// reference in a call, where the far end is a voice heard across a room, is as dark as this or darker.
func darkSpeech(t *testing.T) []int16 {
	t.Helper()
	b, err := os.ReadFile("../mwwfront/testdata/hey_jarvis.wav")
	if err != nil {
		t.Fatal(err)
	}
	b = b[44:]
	out := make([]int16, len(b)/2)
	var y [4]float64
	for i := range out {
		x := float64(int16(binary.LittleEndian.Uint16(b[2*i:])))
		y[0] += 0.15 * (x - y[0])
		for k := 1; k < len(y); k++ {
			y[k] += 0.15 * (y[k-1] - y[k])
		}
		out[i] = int16(max(-32768, min(32767, 8*y[3])))
	}
	return out
}

// broadbandShare is the share of a signal's loud frames that BandCheck called broadband.
func broadbandShare(s []int16) float64 {
	var b BandCheck
	loud, yes := 0, 0
	for i := 0; i+320 <= len(s); i += 320 {
		f := s[i : i+320]
		bb := b.Frame(f)
		var ms float64
		for _, v := range f {
			ms += float64(v) * float64(v)
		}
		if ms/320 < 2.5e-8*32768*32768 {
			continue
		}
		loud++
		if bb {
			yes++
		}
	}
	return float64(yes) / float64(max(loud, 1))
}

// A call's far end counts as broadband: under the filter's own 8% bar no frame of it did, and the call's
// near-voice check never learned that its canceller had converged (#948). The call's Chime ring, two
// short two-tone bursts with soft edges, still never does.
func TestBandCheckCallAndChimeRing(t *testing.T) {
	if got := broadbandShare(darkSpeech(t)); got < 0.25 {
		t.Errorf("a call's far end counted as broadband in %.0f%% of its frames, want a good share", 100*got)
	}
	var ring []int16
	burst := func(f1, f2 float64, ms int) {
		n := 16000 * ms / 1000
		for i := range n {
			tt := float64(i) / 16000
			env := math.Min(1, math.Min(float64(i), float64(n-i))/160)
			ring = append(ring, int16(9000*env*(0.5*math.Sin(2*math.Pi*f1*tt)+0.5*math.Sin(2*math.Pi*f2*tt))))
		}
	}
	for range 3 {
		burst(660, 880, 350)
		ring = append(ring, make([]int16, 16000*150/1000)...)
		burst(880, 1100, 350)
		ring = append(ring, make([]int16, 2*16000)...)
	}
	if got := broadbandShare(ring); got != 0 {
		t.Errorf("the Chime ring counted as broadband in %.0f%% of its frames", 100*got)
	}
}

// The daemon's own sounds, made here as the daemon makes them (at 16 kHz, the call's rate; the notes
// of the speaker's tones are sines with 5 ms edges), so BandCheck is held to what it really hears.

type bandNote struct {
	hz float64
	ms int
}

func bandNotes(level float64, notes ...bandNote) []int16 {
	var out []int16
	for _, n := range notes {
		frames := 16 * n.ms
		for i := range frames {
			env := math.Min(1, math.Min(float64(i), float64(frames-i))/80)
			out = append(out, int16(level*env*32767*math.Sin(2*math.Pi*n.hz*float64(i)/16000)))
		}
	}
	return out
}

func bandChord(hz ...float64) []int16 {
	out := make([]int16, 3*16000)
	for i := range out {
		var v float64
		for _, f := range hz {
			v += math.Sin(2 * math.Pi * f * float64(i) / 16000)
		}
		out[i] = int16(3000 * v)
	}
	return out
}

// bandChimeRing is phone's chimeRing: two rising two-tone bursts and a pause.
func bandChimeRing() []int16 {
	var out []int16
	burst := func(f1, f2 float64, ms int) {
		n := 16 * ms
		for i := range n {
			t := float64(i) / 16000
			env := math.Min(1, math.Min(float64(i), float64(n-i))/160)
			out = append(out, int16(9000*env*(0.5*math.Sin(2*math.Pi*f1*t)+0.5*math.Sin(2*math.Pi*f2*t))))
		}
	}
	burst(660, 880, 350)
	out = append(out, make([]int16, 16*150)...)
	burst(880, 1100, 350)
	return append(out, make([]int16, 16*2000)...)
}

// bandBellRing is phone's buildBellRing: a clapper beating two struck bells, two seconds of four.
func bandBellRing() []int16 {
	const rate = 16000
	type partial struct{ ratio, gain, decay float64 }
	partials := []partial{{1, 1, 0.15}, {2.76, 0.45, 0.07}, {4.9, 0.2, 0.03}}
	bells := []float64{1180, 1420}
	sum := make([]float64, 6*rate)
	for at, b := 0, 0; at < 2*rate; at, b = at+rate/40, 1-b {
		for _, pt := range partials {
			for i := 0; at+i < len(sum) && float64(i)/rate < 6*pt.decay; i++ {
				t := float64(i) / rate
				sum[at+i] += pt.gain * math.Exp(-t/pt.decay) * math.Sin(2*math.Pi*bells[b]*pt.ratio*t)
			}
		}
	}
	peak := 0.0
	for _, v := range sum {
		peak = math.Max(peak, math.Abs(v))
	}
	out := make([]int16, len(sum))
	for i, v := range sum {
		out[i] = int16(9000 * v / peak)
	}
	return out
}

// bandDoorbell is doorbell's chime: three struck bars, G E C, each ringing under the next, twice.
func bandDoorbell() []int16 {
	const rate = 16000
	type partial struct{ ratio, amp, decay float64 }
	partials := []partial{{1, 1, 1.3}, {1.003, 0.35, 1.1}, {2, 0.22, 0.55}, {2.756, 0.18, 0.22}, {5.404, 0.1, 0.05}}
	bars := []float64{784, 659.25, 523.25}
	round := 2*0.42 + 1.1
	sum := make([]float64, int((round+2*0.42+2.2)*rate))
	for r := range 2 {
		for i, f := range bars {
			from := int((float64(r)*round + float64(i)*0.42) * rate)
			n := min(int(2.2*rate), len(sum)-from)
			for k := range n {
				t := float64(k) / rate
				env := math.Min(1, float64(k)/(rate*0.002)) * math.Min(1, float64(n-k)/(rate*0.15))
				for _, p := range partials {
					sum[from+k] += env * p.amp * math.Exp(-t/p.decay) * math.Sin(2*math.Pi*f*p.ratio*t)
				}
			}
		}
	}
	peak := 0.0
	for _, v := range sum {
		peak = math.Max(peak, math.Abs(v))
	}
	out := make([]int16, len(sum))
	for i, v := range sum {
		out[i] = int16(math.Round(v / peak * 0.3 * 32767))
	}
	return out
}

func readPCM16(t *testing.T, path string) []int16 {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]int16, len(b)/2)
	for i := range out {
		out[i] = int16(binary.LittleEndian.Uint16(b[2*i:]))
	}
	return out
}

// bandClip is a speaker clip, kept at 48 kHz mono, as 16 kHz: low-passed under 7 kHz and every third sample.
func bandClip(t *testing.T, name string) []int16 {
	t.Helper()
	in := readPCM16(t, "../../hardware/speaker/sounds/"+name+".pcm")
	const taps = 63
	var h [taps]float64
	for i := range h {
		x := float64(i - taps/2)
		s := 2 * 7000.0 / 48000
		if x != 0 {
			s = math.Sin(2*math.Pi*7000.0/48000*x) / (math.Pi * x)
		}
		h[i] = s * (0.54 - 0.46*math.Cos(2*math.Pi*float64(i)/(taps-1)))
	}
	var out []int16
	for i := taps; i < len(in); i += 3 {
		var a float64
		for k := range h {
			a += h[k] * float64(in[i-k])
		}
		out = append(out, int16(max(-32768, min(32767, a))))
	}
	return out
}

// bandHiss is s with white noise 35 dB under its power added, as a hissy loopback would.
func bandHiss(s []int16) []int16 {
	var e float64
	for _, v := range s {
		e += float64(v) * float64(v)
	}
	sd := math.Sqrt(e/float64(len(s))) * math.Pow(10, -35.0/20)
	rng := rand.New(rand.NewPCG(7, 9))
	out := make([]int16, len(s))
	for i, v := range s {
		out[i] = int16(max(-32768, min(32767, float64(v)+sd*rng.NormFloat64())))
	}
	return out
}

// bandShareOver is the share of the frames that are loud in loud (the sound without its hiss) that
// BandCheck called broadband in s, and the longest run of them.
func bandShareOver(s, loud []int16) (share float64, longest int) {
	var b BandCheck
	n, yes, run := 0, 0, 0
	for i := 0; i+320 <= len(s); i += 320 {
		bb := b.Frame(s[i : i+320])
		if bb {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
		var ms float64
		for _, v := range loud[i : i+320] {
			ms += float64(v) * float64(v)
		}
		if ms/320 < 2.5e-8*32768*32768 {
			continue
		}
		n++
		if bb {
			yes++
		}
	}
	return float64(yes) / float64(max(n, 1)), longest
}

// Tonal sounds are never broadband, with or without hiss under them; speech and a call's dark speech
// mostly are. The struck bells and recorded clips have partials that are not harmonics, and some of
// their frames are broadband as they were under the filter's own 8% bar; they are not held to a figure.
func TestBandCheckDaemonSounds(t *testing.T) {
	n := func(hz float64, ms int) bandNote { return bandNote{hz, ms} }
	gap := func(ms int) bandNote { return bandNote{0, ms} }
	const lvl = 0.3
	tonal := []struct {
		name string
		s    []int16
	}{
		{"chord 523+659+784", bandChord(523, 659, 784)},
		{"two tones 660+880", bandChord(660, 880)},
		{"call Chime ring", bandChimeRing()},
		{"timer beeps", bandNotes(lvl, n(880, 160), gap(130), n(880, 160), gap(130), n(880, 160))},
		{"alarm Chimes", bandNotes(lvl, n(523, 90), n(659, 90), n(784, 90), n(1047, 320))},
		{"alarm Bells", bandNotes(lvl, n(1319, 320), gap(80), n(1047, 520))},
		{"alarm Gentle", bandNotes(lvl, n(587, 240), gap(140), n(740, 360))},
		{"alarm Pulse", bandNotes(lvl, n(988, 70), gap(50), n(988, 70), gap(50), n(988, 70), gap(50), n(988, 70))},
		{"notify", bandNotes(lvl, n(988, 150), gap(60), n(784, 260))},
		{"announce", bandNotes(lvl, n(659, 90), n(988, 160))},
		{"trouble", bandNotes(lvl, n(622, 90), n(466, 90), n(349, 180))},
		{"pairing", bandNotes(lvl, n(523, 70), n(659, 70), n(988, 140))},
		{"paired", bandNotes(lvl, n(988, 90), gap(60), n(1319, 200))},
		{"wake chirp", bandNotes(lvl, n(784, 60), n(1175, 90))},
		{"wake ding", bandNotes(lvl, n(1319, 200))},
		{"wake rise", bandNotes(lvl, n(659, 55), n(880, 55), n(1319, 110))},
		{"mute", bandNotes(lvl, n(880, 70), n(587, 110))},
	}
	for _, c := range tonal {
		for _, hiss := range []bool{false, true} {
			s, name := c.s, c.name
			if hiss {
				s, name = bandHiss(s), name+" with hiss"
			}
			if share, run := bandShareOver(s, c.s); share != 0 {
				t.Errorf("%s: broadband in %.0f%% of its loud frames (longest run %d), want none", name, 100*share, run)
			}
		}
	}
	// Struck sounds: logged only.
	for name, s := range map[string][]int16{
		"old phone ring": bandBellRing(), "doorbell": bandDoorbell(),
		"clip wake": bandClip(t, "wake_word_triggered"), "clip timer": bandClip(t, "timer_finished"),
		"clip mute on": bandClip(t, "mute_switch_on"), "clip mute off": bandClip(t, "mute_switch_off"),
	} {
		share, run := bandShareOver(s, s)
		t.Logf("%s: broadband in %.0f%% of its loud frames, longest run %d", name, 100*share, run)
	}
	speech := map[string][]int16{
		"say failed":       readPCM16(t, "../../feature/improv/say/failed.pcm"),
		"say joined_setup": readPCM16(t, "../../feature/improv/say/joined_setup.pcm"),
		"say offer":        readPCM16(t, "../../feature/improv/say/offer.pcm"),
		"say offer_press":  readPCM16(t, "../../feature/improv/say/offer_press.pcm"),
		"hey jarvis":       readPCM16(t, "../mwwfront/testdata/hey_jarvis.wav")[22:],
	}
	for name, s := range speech {
		if share, _ := bandShareOver(s, s); share < 0.5 {
			t.Errorf("%s: broadband in only %.0f%% of its loud frames, want most", name, 100*share)
		}
	}
	// Through a steep low-pass, as a call's far end is heard, fewer of its frames count but a good
	// share still does, which is what the convergence latch needs to learn over a call.
	dark := map[string][]int16{"dark hey jarvis": darkSpeech(t), "dark say offer": darken(speech["say offer"]), "dark say failed": darken(speech["say failed"])}
	for name, s := range dark {
		if share, _ := bandShareOver(s, s); share < 0.25 {
			t.Errorf("%s: broadband in only %.0f%% of its loud frames, want a good share", name, 100*share)
		}
	}
}

// darken is darkSpeech's low-pass on any recording.
func darken(in []int16) []int16 {
	out := make([]int16, len(in))
	var y [4]float64
	for i := range out {
		y[0] += 0.15 * (float64(in[i]) - y[0])
		for k := 1; k < len(y); k++ {
			y[k] += 0.15 * (y[k-1] - y[k])
		}
		out[i] = int16(max(-32768, min(32767, 8*y[3])))
	}
	return out
}
