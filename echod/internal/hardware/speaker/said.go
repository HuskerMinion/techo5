package speaker

import (
	"math"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/audio"
)

// SaidLength is how much of a reply Said keeps. A near miss of the stop word can be looked at 3 seconds
// into a reply for words in its first one, which 2.5 seconds no longer had (#1219). As it is kept, 4
// seconds are 384 kB.
const SaidLength = 4 * time.Second

const (
	saidLen    = int(SaidLength * Rate / time.Second)
	saidFactor = 3 // Rate to the microphones' 16 kHz
	saidTaps   = 96
)

// said is the last of what replies and announcements played, for the detector: a near miss of the stop
// word over a reply may be the reply's own words (#1219). It is kept in memory only, as mono at Rate,
// because a copy is all the write loop has time for; the work is Said's, on the rare near miss.
//
// It is a stretch of time, not of audio: the silence between two chunks of a reply is kept as silence,
// since a pause is part of what makes words sound like another.
type said struct {
	mu    sync.Mutex
	buf   []int16 // saidLen samples, made with the first reply
	at    int     // where the next sample goes
	n     int     // samples held, zero with nothing said lately
	quiet int     // samples of silence since the last audio
}

// note takes one period of the queue as it goes out, interleaved stereo and shorter than a period where
// the queue ran dry. voice is whether the queue is a reply's or an announcement's: anything else is
// silence here, and so is a period with nothing queued. Called only from the write loop.
func (s *said) note(chunk []int16, voice bool) {
	if !voice {
		chunk = nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(chunk) == 0 && s.n == 0 {
		return
	}
	if s.buf == nil {
		s.buf = make([]int16, saidLen)
	}
	frames := len(chunk) / Channels
	for i := range period {
		var v int16
		if i < frames {
			v = int16((int(chunk[i*Channels]) + int(chunk[i*Channels+1])) / 2)
		}
		s.buf[s.at] = v
		if s.at++; s.at == saidLen {
			s.at = 0
		}
	}
	s.n = min(s.n+period, saidLen)
	if frames > 0 {
		s.quiet = 0
	} else if s.quiet += period; s.quiet >= saidLen {
		s.n, s.quiet = 0, 0 // nothing but silence is left
	}
}

// last is what is held, oldest first, nil with nothing said lately.
func (s *said) last() []int16 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.n == 0 {
		return nil
	}
	out := make([]int16, 0, s.n)
	if from := s.at - s.n; from < 0 {
		out = append(out, s.buf[saidLen+from:]...)
		return append(out, s.buf[:s.at]...)
	}
	return append(out, s.buf[s.at-s.n:s.at]...)
}

// Said is the last SaidLength of the reply or announcement playing, as it was before the volume and the
// tuning: mono at 16 kHz, the microphones' rate, or nil with none said in that time. The newest of it is
// still on its way out (Latency).
func (p *Player) Said() []int16 {
	in := p.said.last()
	if in == nil {
		return nil
	}
	dec := audio.NewDecimator(saidFactor, saidTaps)
	out := make([]int16, 0, len(in)/saidFactor+1)
	for _, v := range in {
		if y, ok := dec.Push(float32(v)); ok {
			out = append(out, int16(max(-32768, min(y, 32767))))
		}
	}
	return out
}

const (
	// levelSpan is how much of the reply SaidLevel weighs: long enough to be steady through a vowel, short
	// enough that syllables stay apart.
	levelSpan = Rate * 50 / 1000

	// levelLead is how far ahead of the sound the level is read: what the ring's easing takes to follow it.
	levelLead = 60 * time.Millisecond

	// levelQuiet and levelLoud are the ends of the scale, as RMS in dB of full scale: a reply's quiet
	// sounds and its stressed vowels.
	levelQuiet = -42.0
	levelLoud  = -14.0
)

// level is how loud the stretch of the reply ending `ago` samples before the newest is, 0 to 1.
func (s *said) level(ago int) float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.n < ago+levelSpan {
		return 0
	}
	sum := 0.0
	for i := range levelSpan {
		v := float64(s.buf[(s.at-ago-1-i+2*saidLen)%saidLen])
		sum += v * v
	}
	if sum == 0 {
		return 0
	}
	db := 10 * math.Log10(sum/float64(levelSpan)/(32768*32768))
	return max(0, min(1, (db-levelQuiet)/(levelLoud-levelQuiet)))
}

// SaidLevel is how loud the reply or announcement is at the moment it is heard, 0 to 1, whatever the
// volume: what a light that moves with the voice follows. What the card still holds is not counted
// (Latency), save the levelLead a light needs to be there on the word. A Bluetooth speaker's own delay is not known.
func (p *Player) SaidLevel() float64 {
	ago := int((p.Latency() - levelLead) * Rate / time.Second)
	return p.said.level(max(0, min(ago, saidLen-levelSpan)))
}
