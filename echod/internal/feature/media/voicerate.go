package media

import (
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/internal/lib/audio"
)

// VoiceRater is ToVoiceRate for mono speech that arrives in pieces: one filter runs through all of
// them, so they join as one signal, where converting each alone would leave a seam at every join. It is
// for one piece of speech, from one goroutine.
type VoiceRater struct {
	rate int

	// conv is nil for speech already at speaker.VoiceRate, and for a rate it has no filter for, which
	// is brought over a piece at a time.
	conv *audio.Converter

	// lag is how much of the filter's delay is still to be dropped from the front. in and out count
	// samples taken and handed on, to end on the length the speech has.
	lag     int
	in, out int64
}

// NewVoiceRater is for mono speech at rate, which has to be one speech is believed to be at.
func NewVoiceRater(rate int) (*VoiceRater, error) {
	if err := checkWAV(1, rate); err != nil {
		return nil, err
	}
	v := &VoiceRater{rate: rate}
	if rate != speaker.VoiceRate {
		if v.conv = audio.NewConverter(rate, speaker.VoiceRate, 1); v.conv != nil {
			v.lag = v.conv.Delay()
		}
	}
	return v, nil
}

// Run is the next piece at speaker.VoiceRate. It can be empty, for a piece shorter than the filter.
func (v *VoiceRater) Run(in []int16) []int16 {
	if v.conv == nil {
		return toVoiceRate(in, v.rate)
	}
	v.in += int64(len(in))
	return v.trim(v.conv.Run(in, nil))
}

// Finish is the last of the speech, which the filter was still holding.
func (v *VoiceRater) Finish() []int16 {
	if v.conv == nil || v.in == 0 {
		return nil
	}
	tail := v.trim(v.conv.Run(make([]int16, v.conv.Delay()*v.rate/speaker.VoiceRate+2), nil))
	if over := v.out - v.in*speaker.VoiceRate/int64(v.rate); over > 0 {
		tail = tail[:max(0, len(tail)-int(over))]
	}
	return tail
}

func (v *VoiceRater) trim(out []int16) []int16 {
	d := min(v.lag, len(out))
	v.lag -= d
	out = out[d:]
	v.out += int64(len(out))
	return out
}
