package media

import (
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/internal/lib/audio"
)

// VoiceRater brings mono speech that arrives in pieces to the rate it plays at: one filter runs through
// all of them, so they join as one signal, where converting each alone would leave a seam at every join.
// It is for one piece of speech, from one goroutine.
type VoiceRater struct {
	rate, to int

	// conv is nil for speech already at to, and for a rate it has no filter for, which is brought over
	// a piece at a time.
	conv *audio.Converter

	// lag is how much of the filter's delay is still to be dropped from the front. in and out count
	// samples taken and handed on, to end on the length the speech has.
	lag     int
	in, out int64
}

// NewVoiceRater is for mono speech at rate, which has to be one speech is believed to be at. It is
// brought to the rate to, or for 0 to the one speech at rate plays at (SpeechRate), which keeps the band
// it was made with.
func NewVoiceRater(rate, to int) (*VoiceRater, error) {
	if err := checkWAV(1, rate); err != nil {
		return nil, err
	}
	v := &VoiceRater{rate: rate, to: to}
	if to == 0 {
		v.to = SpeechRate(rate)
	}
	if rate != v.to {
		if v.conv = audio.NewConverter(rate, v.to, 1); v.conv != nil {
			v.lag = v.conv.Delay()
		} else if to == 0 {
			v.to = speaker.VoiceRate // no filter to go up through, as streamWAV has it
		}
	}
	return v, nil
}

// Rate is what the speech is brought to.
func (v *VoiceRater) Rate() int { return v.to }

// Run is the next piece at Rate. It can be empty, for a piece shorter than the filter.
func (v *VoiceRater) Run(in []int16) []int16 {
	if v.conv == nil {
		return toRate(in, v.rate, v.to)
	}
	v.in += int64(len(in))
	return v.trim(v.conv.Run(in, nil))
}

// Finish is the last of the speech, which the filter was still holding.
func (v *VoiceRater) Finish() []int16 {
	if v.conv == nil || v.in == 0 {
		return nil
	}
	tail := v.trim(v.conv.Run(make([]int16, v.conv.Delay()*v.rate/v.to+2), nil))
	if over := v.out - v.in*int64(v.to)/int64(v.rate); over > 0 {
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
