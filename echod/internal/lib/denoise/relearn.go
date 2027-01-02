package denoise

import "math"

// Noise that starts after the opening frames.
//
// The noise estimate only follows frames within vad of it, so that speech does not raise it. A fan or an
// air conditioner that comes on later is further over it than that from its first frame, was taken for
// speech for as long as it ran, and nothing of it was taken out.
//
// What tells it from speech is that it does not let up. Over each stretch of steadyBlocks blocks, the
// quietest block is what the room does not go below. Where that is over the estimate, and most of the
// stretch is close to it, the quietest block is the room's noise now. Speech fails both: it pauses, and
// its level moves far more. Music mostly fails the second. What never lets up, a held chord, is learned as a
// fan is, and a voice over it is kept as it is over a fan. A mistake does not last, since frames under the
// estimate lower it again, by about 9 dB a second.
const (
	// blockFrames is a block, 100 ms of hops: longer than a syllable's dip, shorter than a pause.
	blockFrames = 10

	// steadyBlocks is a stretch, 10 seconds.
	steadyBlocks = 100

	// steadyWithin is how close to the quietest block, in dB, half of the stretch has to be.
	steadyWithin = 6.0
)

// steady is the stretch being looked at. Spectra are the lower half, the rest mirroring it.
type steady struct {
	sum    []float64 // the block being added up, per bin
	total  float64   // and its power over every bin
	frames int

	quietest []float64 // the quietest block's mean frame
	blocks   []float64 // each block's mean power
}

func newSteady(bins int) steady {
	return steady{sum: make([]float64, bins), quietest: make([]float64, bins),
		blocks: make([]float64, 0, steadyBlocks)}
}

func (s *steady) reset() {
	clear(s.sum)
	s.total, s.frames = 0, 0
	s.blocks = s.blocks[:0]
}

// add takes a frame, its power, and the power of the noise estimate, and returns the noise to hold from
// here on when a stretch has just ended that was steady noise over the estimate, or nil. What it returns
// is good until the next add.
func (s *steady) add(spectrum []complex64, power, held float64) []float64 {
	for k, c := range spectrum {
		s.sum[k] += binPower(c)
	}
	s.total += power
	if s.frames++; s.frames < blockFrames {
		return nil
	}

	mean := s.total / blockFrames
	quietest := true
	for _, b := range s.blocks {
		if b <= mean {
			quietest = false
			break
		}
	}
	if quietest {
		for k, v := range s.sum {
			s.quietest[k] = v / blockFrames
		}
	}
	s.blocks = append(s.blocks, mean)
	clear(s.sum)
	s.total, s.frames = 0, 0
	if len(s.blocks) < steadyBlocks {
		return nil
	}

	least := s.blocks[0]
	for _, b := range s.blocks {
		least = min(least, b)
	}
	near, within := 0, least*math.Pow(10, steadyWithin/10)
	for _, b := range s.blocks {
		if b <= within {
			near++
		}
	}
	s.blocks = s.blocks[:0]
	if least < held*math.Pow(10, vad/10) || near < steadyBlocks/2 {
		return nil
	}
	return s.quietest
}
