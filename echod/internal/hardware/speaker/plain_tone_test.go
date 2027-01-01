package speaker

import (
	"bytes"
	"encoding/binary"
	"math"
	"math/rand"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/asp"
)

// plainPlayer is a board without a tuning whose Bass and Treble have a stage of their own.
func plainPlayer(out Output, stage bool) *Player {
	p := newTestPlayer()
	p.out = out
	p.outNow.Store(out)
	if stage {
		p.plainTone = newPlainTone()
	}
	return p
}

// music is a period of loud left and right, different every time.
func music(rng *rand.Rand) []int16 {
	x := make([]int16, period*Channels)
	for i := range x {
		x[i] = int16(rng.Intn(1<<16) - 1<<15)
	}
	return x
}

func peakS16(buf []byte) int {
	m := 0
	for i := 0; i < len(buf); i += 2 {
		m = max(m, abs(int(int16(binary.LittleEndian.Uint16(buf[i:])))))
	}
	return m
}

// With both at 0 a board with the stage sends the very bytes it sent without it: at every kind of volume,
// through the soft clip, through silence, and again after a boost has come and gone.
func TestPlainToneAtZeroIsBitIdentical(t *testing.T) {
	with, without := plainPlayer(OutputSpeaker, true), plainPlayer(OutputSpeaker, false)
	rng := rand.New(rand.NewSource(2))
	a, b := make([]byte, period*Channels*2), make([]byte, period*Channels*2)
	both := func(tone asp.Tone, gain float32, pcm []int16) bool {
		with.SetTone(tone)
		for _, p := range []*Player{with, without} {
			p.volume.Store(math.Float32bits(gain))
			p.pending = append([]int16(nil), pcm...)
		}
		with.fill(a)
		without.fill(b)
		return bytes.Equal(a, b)
	}
	for i, gain := range []float32{1, 1, 0.5, 0.02, 0, 1} {
		if !both(asp.Tone{}, gain, music(rng)) {
			t.Fatalf("period %d at gain %g is not what it was", i, gain)
		}
	}
	if !both(asp.Tone{}, 1, nil) {
		t.Fatal("silence is not what it was")
	}
	both(asp.Tone{}, 0.5, music(rng))
	if both(asp.Tone{Bass: 6, Treble: 6}, 0.5, music(rng)); both(asp.Tone{Bass: 6, Treble: 6}, 0.5, music(rng)) {
		t.Fatal("a boost changed nothing")
	}
	both(asp.Tone{}, 0.5, music(rng)) // the fade back
	for i := range 3 {
		if !both(asp.Tone{}, 0.5, music(rng)) {
			t.Fatalf("period %d after a boost is not what it was", i)
		}
	}
}

// A boost at full volume stays within the loudest sample the board sends without one, in the first period
// of it as well, and both slots carry the same.
func TestPlainToneBoostNeverPassesTheLoudestSample(t *testing.T) {
	p := plainPlayer(OutputSpeaker, true)
	most := int(limit(full))
	rng := rand.New(rand.NewSource(3))
	buf := make([]byte, period*Channels*2)
	for i := range 40 {
		if i == 5 {
			p.SetTone(asp.Tone{Bass: asp.ToneRange, Treble: asp.ToneRange})
			p.SetAddonTone([]asp.Peak{{FreqHz: 1000, GainDB: 6, Q: 0.3}})
		}
		p.pending = music(rng)
		if i%2 == 0 {
			for j := range p.pending {
				p.pending[j] = math.MaxInt16
			}
		}
		p.fill(buf)
		if got := peakS16(buf); got > most {
			t.Fatalf("period %d reaches %d, past %d", i, got, most)
		}
		for j := 0; j < len(buf); j += 4 {
			if !bytes.Equal(buf[j:j+2], buf[j+2:j+4]) {
				t.Fatalf("period %d: left and right differ", i)
			}
		}
	}
}

// The stage takes in everything the speaker plays: the queue (replies), a track, and a ring.
func TestPlainToneReachesEverySound(t *testing.T) {
	tone := make([]int16, period*Channels)
	for i := range tone {
		tone[i] = int16(3000 * math.Sin(2*math.Pi*93.75*float64(i/Channels)/Rate))
	}
	for name, put := range map[string]func(p *Player, pcm []int16){
		"reply": func(p *Player, pcm []int16) { p.pending = pcm },
		"track": func(p *Player, pcm []int16) { p.bed = pcm },
		"ring":  func(p *Player, pcm []int16) { p.bell = pcm; p.ringing.Store(true) },
	} {
		peak := func(tone0 asp.Tone) int {
			p := plainPlayer(OutputSpeaker, true)
			p.step.Store(VolumeSteps)
			p.bellStep.Store(VolumeSteps)
			p.SetTone(tone0)
			buf := make([]byte, period*Channels*2)
			for range 12 {
				put(p, append([]int16(nil), tone...))
				p.fill(buf)
			}
			top := peakS16(buf)
			// The Panel's ring level is every player's: a quiet period puts it down again.
			p.ringing.Store(false)
			p.fill(buf)
			return top
		}
		if flat, up := peak(asp.Tone{}), peak(asp.Tone{Bass: 6}); float64(up) < 1.7*float64(flat) {
			t.Errorf("%s: %d with bass up, %d without", name, up, flat)
		}
	}
}

// Headphones and a Bluetooth speaker get the sound as it was: the tone is the internal speaker's. And the
// stage adds no delay for a synchronized stream to make up.
func TestPlainToneIsTheInternalSpeakersAlone(t *testing.T) {
	rng := rand.New(rand.NewSource(4))
	a, b := make([]byte, period*Channels*2), make([]byte, period*Channels*2)
	with, without := plainPlayer(OutputHeadphone, true), plainPlayer(OutputHeadphone, false)
	with.SetTone(asp.Tone{Bass: 6})
	for range 3 {
		pcm := music(rng)
		with.pending, without.pending = append([]int16(nil), pcm...), pcm
		with.fill(a)
		without.fill(b)
		if !bytes.Equal(a, b) {
			t.Fatal("the headphones got the speaker's tone")
		}
	}
	p := plainPlayer(OutputSpeaker, true)
	late := p.LateBy()
	p.SetTone(asp.Tone{Bass: 6})
	p.pending = music(rng)
	p.fill(a)
	if p.LateBy() != late {
		t.Errorf("a boost made the path %v late, from %v", p.LateBy(), late)
	}
}

// Bass and Treble are there where the driver tuning is or the board has the stage, and only there: a new
// board without a tuning starts without them.
func TestToneIsAvailableOnlyWhereItWorks(t *testing.T) {
	if got, want := ToneAvailable(), DriverTuning || ToneWithoutTuning; got != want {
		t.Errorf("available %v, want %v", got, want)
	}
	if ToneWithoutTuning && !layout.Iris() {
		t.Error("this build's default board has the stage without having been listened to")
	}
}
