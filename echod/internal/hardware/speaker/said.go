package speaker

import (
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/audio"
)

// SaidLength is how much of a reply Said keeps.
const SaidLength = 2500 * time.Millisecond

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
