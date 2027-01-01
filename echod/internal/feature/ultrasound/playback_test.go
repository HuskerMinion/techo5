package ultrasound

import (
	"encoding/binary"
	"math"
	"math/rand"
	"testing"
	"time"
)

// played is a still room, three microphones at 96 kHz, with the speaker playing music: the tone as
// every microphone hears it modulated in level by the music's bass (60, 110 and 150 Hz) by depth, as
// the speaker playing both at once does; nothing moves.
func played(hz int, seconds, depth float64, seed int64) []byte {
	const ch = 6
	n := int(seconds * testRate)
	out := make([]byte, n*ch*4)
	rng := rand.New(rand.NewSource(seed))
	tone := math.Pow(10, -30.0/20)
	noise := math.Pow(10, -70.0/20)
	for i := range n {
		t := float64(i) / testRate
		bass := 0.5*math.Sin(2*math.Pi*60*t) + 0.3*math.Sin(2*math.Pi*110*t+1) + 0.2*math.Sin(2*math.Pi*150*t+2)
		for m := range 3 {
			v := tone*(1+depth*bass)*math.Cos(2*math.Pi*float64(hz)*t+float64(m)) + noise*rng.NormFloat64()
			binary.LittleEndian.PutUint32(out[(i*ch+m)*4:], uint32(int32(v*(1<<31-1))))
		}
	}
	return out
}

// Music modulating the tone reads as movement on every microphone, far over the most sensitive
// threshold: neither the vote nor any sensitivity can tell it from somebody walking, which is why
// readings taken while the speaker plays are let go (playback).
func TestMusicOnTheToneReadsAsMovement(t *testing.T) {
	rs := readings(t, 40000, played(40000, 4, 0.05, 9))
	if len(rs) < 20 {
		t.Fatalf("%d readings out of four seconds", len(rs))
	}
	d := detector{threshold: thresholdFor(1)}
	now := time.Unix(0, 0)
	took := false
	low := math.Inf(1)
	for _, r := range rs {
		for _, m := range r.mics {
			low = min(low, m)
		}
		now = now.Add(64 * time.Millisecond)
		took = d.take(r, now) || took
	}
	t.Logf("music at 5%% on the tone: every microphone reads at least %.1f dB", low)
	if !took || low < thresholdFor(1) {
		t.Fatalf("music on the tone reads as a still room (down to %.1f dB): the gate would not be needed", low)
	}
}

// Readings do not count while the speaker plays, nor for afterPlayback after it stops, and count
// again from then.
func TestPlaybackLetsReadingsGo(t *testing.T) {
	var g playback
	t0 := time.Unix(100, 0)
	if !g.measurable(t0, false) {
		t.Fatal("a quiet speaker leaves nothing to measure")
	}
	if g.measurable(t0.Add(time.Second), true) || !g.on {
		t.Fatal("a reading taken while the speaker plays counts")
	}
	stop := t0.Add(10 * time.Second)
	if g.measurable(stop, true) {
		t.Fatal("a reading taken while the speaker plays counts")
	}
	if g.measurable(stop.Add(afterPlayback-time.Millisecond), false) || g.on {
		t.Fatal("a reading counts before afterPlayback is over")
	}
	if !g.measurable(stop.Add(afterPlayback), false) {
		t.Fatal("readings do not count again after afterPlayback")
	}
}

// What the detector does around playback, as the listener drives it: movement before the music is
// held for the hold and then let go though music would read as movement throughout, and readings
// after it count again.
func TestMotionLetsGoWhileTheSpeakerPlays(t *testing.T) {
	d := detector{threshold: thresholdFor(50)}
	var g playback
	move := reading{carrier: 60, motion: 20, mics: []float64{20, 20, 20}}
	still := reading{carrier: 60, motion: 1, mics: []float64{1, 1, 1}}
	music := reading{carrier: 60, motion: 26, mics: []float64{26, 26, 26}}
	now := time.Unix(0, 0)
	feed := func(r reading, playing bool) bool {
		now = now.Add(64 * time.Millisecond)
		was := g.on
		if !g.measurable(now, playing) {
			if g.on && !was {
				d.forget()
			}
			return d.motion(now)
		}
		return d.take(r, now)
	}
	for range 3 {
		feed(move, false)
	}
	if !d.motion(now) {
		t.Fatal("movement before the music was not seen")
	}
	start := now
	for now.Sub(start) < hold+5*time.Second {
		feed(music, true)
	}
	if d.motion(now) {
		t.Fatal("Motion held on through the music past the hold")
	}
	for range 2 * ofBlocks {
		if feed(still, false) {
			t.Fatal("Motion came on in a still room after the music")
		}
	}
	at := now
	for now.Sub(at) < afterPlayback+time.Second {
		feed(move, false)
	}
	if !d.motion(now) {
		t.Fatal("movement after the music was not seen")
	}
}
