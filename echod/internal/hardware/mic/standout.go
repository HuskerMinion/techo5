package mic

import (
	"math"
	"sync"
	"sync/atomic"
	"time"
)

// How far what was just said stood out from the room, for deciding which of several devices that heard
// the same wake word heard it best (feature/nearest).
//
// It is measured against this device's own floor rather than full scale, so a device with hotter
// microphones, or one in a louder room, does not win for that alone; and in the leveler's band, where a
// voice is and the ring's whine and the room's hum are not. It is taken before the noise reduction, which
// would lower the floor and so make a device that has it on stand out more for nothing.
//
// It runs only while something has asked for it: while nearest device answers is on, which it is by
// default, with or without a house word to take part with. What it costs is a band filter and a sum on
// each frame.
type standout struct {
	on atomic.Bool

	// fresh asks the reader to forget what it learned, at its next frame: the floor and the filter are
	// the reader's alone, so nothing else may clear them.
	fresh atomic.Bool

	// The reader's own: the band filter, the floor in that band, and how far each block of frames
	// stood over it.
	lp    [levelPoles]float32
	hp    float32
	floor float32
	sum   float64
	n     int
	held  bool // the last frame was one of a hold (add)

	mu     sync.Mutex
	blocks [standoutBlocks]float32 // dB over the floor, newest at at-1
	at     int
	filled bool
}

const (
	// standoutBlock is how much is averaged into one reading: long enough that a click or a single
	// plosive does not decide it, short enough to land inside the word.
	standoutBlock = 5 // frames, 100 ms

	// standoutBlocks is how far back the readings go: the longest wake word and then some.
	standoutBlocks = 20 // 2 s

	// standoutMax is the most anything stands out, in dB: more than any voice over any room.
	standoutMax = 90

	// The floor here goes this far under quietest, and never under quietestLimit: 2 sample steps at the
	// default gain, -84.3 dBFS. A voice a few meters from a Dot 4 or a Pop is under quietest's 16 steps in this
	// band, so every device scored 0 and the name decided who answered (#1415).
	//
	// It stops there, and not at the room's own floor (roomQuietest), for two reasons. The frames are whole
	// steps, and the rounding of a room quieter than that is a few tenths of one: a floor in it would measure
	// how a board rounds. And the score is over the device's own room, so every dB the floor may fall is a dB
	// more for a device in a silent room next door over the one spoken to, beside a fan. Where two quiet rooms
	// both rest on it, the louder voice wins, which is the nearer device.
	standoutUnderQuietestDB = 18.0
)

var (
	standoutLP = float32(1 - math.Exp(-2*math.Pi*levelHighHz/Rate))
	standoutHP = float32(1 - math.Exp(-2*math.Pi*levelLowHz/Rate))
)

// add takes one frame of the mix. least is the lowest the floor may go at the analog gain now (standoutLeast).
// held is the microphones cut, or let go of a moment ago (HoldLevel): the floor stays where the room had it,
// since the silence, and the sound of the switch, are not the room. Taken for it, everything would stand out
// from the silence for the minute the floor takes to climb back. Nor does a held frame stand out: the pop of
// an unmute reads near full scale and would win every wake word for the next two seconds. A block is all held
// or not at all, so neither end of a hold carries the pop into a reading or thins out a word.
func (s *standout) add(frame []int16, least float32, held bool) {
	if !s.on.Load() || len(frame) == 0 {
		return
	}
	if s.fresh.Swap(false) {
		s.lp, s.hp, s.floor, s.sum, s.n = [levelPoles]float32{}, 0, 0, 0, 0
	}
	frameDur := float64(len(frame)) / Rate
	down := float32(1 - math.Exp(-frameDur/floorFall.Seconds()))
	up := float32(1 - math.Exp(-frameDur/floorRise.Seconds()))

	if held != s.held {
		s.held, s.sum, s.n = held, 0, 0
		// Settled on this frame's first sample, or the filter would still ring from the pop in the first
		// frame after it.
		for i := range s.lp {
			s.lp[i] = float32(frame[0])
		}
		s.hp = float32(frame[0])
	}

	var band float64
	for _, v := range frame {
		x := float32(v)
		for i := range s.lp {
			s.lp[i] += (x - s.lp[i]) * standoutLP
			x = s.lp[i]
		}
		s.hp += (x - s.hp) * standoutHP
		x -= s.hp
		band += float64(x) * float64(x)
	}
	rms := float32(math.Sqrt(band / float64(len(frame))))
	if !held {
		if s.floor == 0 {
			s.floor = max(rms, least)
		}
		s.floor = follow(s.floor, rms, down, up, least)
	}

	s.sum += band / float64(len(frame))
	s.n++
	if s.n < standoutBlock {
		return
	}
	// Clamped, since a floor of nothing (no least to hold it up) would make anything at all infinitely
	// loud, and an infinity is not a number a claim can carry.
	over := float32(0)
	if mean := math.Sqrt(s.sum / float64(s.n)); !held && s.floor > 0 && mean > float64(s.floor) {
		over = float32(min(20*math.Log10(mean/float64(s.floor)), standoutMax))
	}
	s.sum, s.n = 0, 0

	s.mu.Lock()
	s.blocks[s.at] = over
	s.at = (s.at + 1) % len(s.blocks)
	s.filled = s.filled || s.at == 0
	s.mu.Unlock()
}

// standoutLeast is the lowest the standout's floor may go where the leveler's may go to least.
func standoutLeast(least float32) float32 {
	return max(least*float32(math.Pow(10, -standoutUnderQuietestDB/20)), quietestLimit)
}

// leastNow is the lowest a floor that decides something may go at the analog gain now (quietest).
func (l *leveler) leastNow() float32 { return math.Float32frombits(l.least.Load()) }

// best is the most any reading in the last d stood over the floor, in dB.
func (s *standout) best(d time.Duration) float64 {
	top, _ := s.over(d)
	return top
}

// over is the most any reading in the last d stood over the floor and the average of the readings that
// stood over it at all, both in dB.
func (s *standout) over(d time.Duration) (top, mean float64) {
	want := int(d / (standoutBlock * FrameSamples * time.Second / Rate))
	s.mu.Lock()
	defer s.mu.Unlock()
	have := s.at
	if s.filled {
		have = len(s.blocks)
	}
	want = min(max(want, 1), have)
	var sum float64
	n := 0
	for i := 1; i <= want; i++ {
		v := float64(s.blocks[(s.at-i+len(s.blocks))%len(s.blocks)])
		top = max(top, v)
		if v > 0 {
			sum += v
			n++
		}
	}
	if n > 0 {
		mean = sum / float64(n)
	}
	return top, mean
}

// SetStandout starts or stops measuring how far speech stands out from the room. It takes a moment to
// learn the floor after it starts, so whatever wants it turns it on ahead of needing it. Turned on, it
// starts from nothing: readings from before it was last turned off are about another time.
func (s *Source) SetStandout(on bool) {
	if on && !s.standout.on.Load() {
		s.standout.mu.Lock()
		s.standout.blocks, s.standout.at, s.standout.filled = [standoutBlocks]float32{}, 0, false
		s.standout.mu.Unlock()
		s.standout.fresh.Store(true)
	}
	s.standout.on.Store(on)
}

// Standout is the most that anything in the last d stood out from this device's room, in dB over its own
// floor; zero while it is not being measured.
func (s *Source) Standout(d time.Duration) float64 {
	if !s.standout.on.Load() {
		return 0
	}
	return s.standout.best(d)
}

// StandoutMean is how far, on average, the word in the last d stood out from this device's room, in dB
// over its own floor, so mic gain and room noise do not count; NaN while it is not being measured, so a
// claim says it has no mean rather than a mean of 0. It is steadier than Standout, which one lucky block
// can move.
func (s *Source) StandoutMean(d time.Duration) float64 {
	if !s.standout.on.Load() {
		return math.NaN()
	}
	_, mean := s.standout.over(d)
	return mean
}
