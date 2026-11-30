// Package agc levels the audio a turn sends to Home Assistant's speech-to-text, so a request arrives at
// the level the pipeline's own auto gain aims for from its first syllable (#817).
//
// The microphones are leveled once already, for everything that listens (hardware/mic, Microphone
// leveling), and Home Assistant levels again when a satellite asks it to. Neither is enough for a
// short request. The device's leveler serves the wake word as well, so it climbs slowly and aims low;
// Home Assistant's starts over at unity on every run and climbs at most 12 dB a second, so a command
// over in a second is mostly heard before it has caught up. This one runs on what is sent alone, is
// set from the wake word in the turn's history before the request is sent, and carries what it learned
// from one turn to the next.
//
// What it does, per 10 ms block:
//
//   - it follows the room's floor, quick to fall and slow to rise, and takes a block as speech only
//     when it stands well over that floor and over an absolute floor, so a quiet room, a fan or a pause
//     never moves the gain;
//   - on speech it moves the gain toward what brings the block to the target: down within a few
//     blocks, up at a fixed number of dB a second, so it does not pump on every syllable;
//   - it never raises the room's own noise to within noiseUnderDB of the target, and never gives more
//     than MaxGainDB, so a far talker in a noisy room is brought up only as far as the room allows;
//   - and the gain a block gets never takes its loudest sample over PeakDBFS. That part is not
//     smoothed: the gain drops at once for the block that needs it, and comes back at releaseDBPerS.
//
// It costs two passes over each sample and no allocation, which is nothing next to the wake word.
package agc

import "math"

const (
	// PeakDBFS is as close to full scale as a sample is let come. Nothing that leaves here clips.
	PeakDBFS = -1.0

	// MaxGainDB and MinGainDB bound the gain: the most a talker far away is brought up, and the most
	// one leaning over the device is brought down before the peak limit alone decides.
	MaxGainDB = 24.0
	MinGainDB = -12.0

	// TopTargetDBFS is the highest target taken for the speech's average. Speech peaks some 12 to 18
	// dB over its average, so a target above this would have the peak limit, not the target, set the
	// gain on nearly every word.
	TopTargetDBFS = -16.0

	// gateDBFS is the absolute floor under which nothing counts as speech: a quiet room whose own
	// floor sits under the converter's noise is not a talker.
	gateDBFS = -60.0

	// overFloorDB is how far a block has to stand over the room's floor to count as speech, as the
	// device's own leveler judges it (hardware/mic speechOverFloorDB is 12; a little less here, since
	// what reaches this has been leveled already and a far talker stands less far out).
	overFloorDB = 10.0

	// noiseUnderDB is how far under the target the room's floor is kept: the gain is never more than
	// what would bring the floor this close, unless that is less than unity, which is left alone.
	noiseUnderDB = 20.0

	// How fast the gain moves on speech: down with this time constant, up at this many dB a second.
	fallSeconds = 0.05
	riseDBPerS  = 10.0

	// releaseDBPerS is how fast the gain comes back after the peak limit took it down for a block.
	releaseDBPerS = 60.0

	// The floor drops to a quieter block with this time constant, and climbs toward a louder one at
	// this many dB a second: a pause between words is the best look at the room there is, and talking
	// without pause cannot convince it the room got louder. A room that really does, a fan coming on,
	// is followed within seconds.
	floorFallSeconds = 0.2
	floorRiseDBPerS  = 2.0

	// primeWindow is how long one measurement of the history is, in seconds, for Prime.
	primeWindow = 0.1

	fullScale = 32768
)

// TargetFor is the speech level, in dBFS, that a request for auto gain of autoGain asks for, and false
// when it asks for none. It is Home Assistant's own reading of the field (assist_pipeline's audio
// enhancer gives speex autoGain*300 as its level, on a 16-bit scale), capped at TopTargetDBFS.
func TargetFor(autoGain int) (float64, bool) {
	if autoGain <= 0 {
		return 0, false
	}
	db := 20 * math.Log10(float64(autoGain)*300/fullScale)
	return min(db, TopTargetDBFS), true
}

// State is what one turn's leveling hands the next: the gain it ended on and the room's floor. The
// zero State is a fresh start, at unity.
type State struct {
	Gain, Floor float32
}

// AGC levels one stream. It is not safe for concurrent use.
type AGC struct {
	block int // samples in one block

	target, headroom, gate, over, noiseCap float32
	maxGain, minGain                       float32
	fall, riseStep, releaseStep            float32
	floorDown, floorRise                   float32

	gain    float32 // where the gain is heading, from speech
	applied float32 // the gain the last block got, which the next ramps from
	floor   float32 // the room's floor, as an RMS; 0 until a block has been heard

	// Clipped counts samples that would have gone past full scale. The peak limit keeps it at zero;
	// it is here so a test can say so.
	Clipped int
}

// New levels audio at rate toward targetDBFS (TargetFor), starting from from.
func New(rate int, targetDBFS float64, from State) *AGC {
	block := max(rate/100, 1)
	perBlock := float64(block) / float64(rate)
	amp := func(db float64) float32 { return float32(math.Pow(10, db/20)) }
	a := &AGC{
		block:       block,
		target:      amp(targetDBFS) * fullScale,
		headroom:    amp(PeakDBFS) * fullScale,
		gate:        amp(gateDBFS) * fullScale,
		over:        amp(overFloorDB),
		noiseCap:    amp(targetDBFS-noiseUnderDB) * fullScale,
		maxGain:     amp(MaxGainDB),
		minGain:     amp(MinGainDB),
		fall:        float32(1 - math.Exp(-perBlock/fallSeconds)),
		riseStep:    amp(riseDBPerS * perBlock),
		releaseStep: amp(releaseDBPerS * perBlock),
		floorDown:   float32(1 - math.Exp(-perBlock/floorFallSeconds)),
		floorRise:   amp(floorRiseDBPerS * perBlock),
		gain:        1,
	}
	if from.Gain > 0 {
		a.gain = min(max(from.Gain, a.minGain), a.maxGain)
	}
	if from.Floor > 0 {
		a.floor = from.Floor
	}
	a.applied = a.gain
	return a
}

// State is what this stream has learned, for the next one.
func (a *AGC) State() State { return State{Gain: a.gain, Floor: a.floor} }

// GainDB is the gain the last block got, in dB.
func (a *AGC) GainDB() float64 { return 20 * math.Log10(float64(a.applied)) }

// want is the gain that brings speech at rms to the target, within the bounds and the room's.
func (a *AGC) want(rms float32) float32 {
	g := min(max(a.target/rms, a.minGain), a.maxGain)
	return min(g, a.roomCap())
}

// roomCap is the most gain the room's floor allows (noiseUnderDB), never under unity.
func (a *AGC) roomCap() float32 {
	if a.floor <= 0 {
		return a.maxGain
	}
	return max(a.noiseCap/a.floor, 1)
}

// Prime sets the gain from audio heard before the stream starts, the wake word in a turn's history:
// its loudest tenth of a second, if it stands out from its quietest block as speech does, is taken for
// the talker's level, and that quietest block for the room's. It changes nothing in history.
func (a *AGC) Prime(history []int16, rate int) {
	w := max(int(primeWindow*float64(rate)), a.block)
	var loudest float32
	least := float32(math.MaxFloat32)
	for i := 0; i+a.block <= len(history); i += a.block {
		rms, _ := measure(history[i : i+a.block])
		least = min(least, rms)
	}
	for i := 0; i+w <= len(history); i += w / 2 {
		rms, _ := measure(history[i : i+w])
		loudest = max(loudest, rms)
	}
	if loudest == 0 {
		return
	}
	a.floor = max(least, 1)
	if loudest >= a.gate && loudest >= a.floor*a.over {
		a.gain = a.want(loudest)
		a.applied = a.gain
	}
}

// Process levels frame in place, in blocks of 10 ms; a shorter piece at the end is a block of its own.
func (a *AGC) Process(frame []int16) {
	for len(frame) > 0 {
		n := min(len(frame), a.block)
		a.level(frame[:n])
		frame = frame[n:]
	}
}

// measure is a block's RMS and its loudest sample, both on the 16-bit scale.
func measure(b []int16) (rms, peak float32) {
	var sum float32
	var top int32
	for _, s := range b {
		v := float32(s)
		sum += v * v
		top = max(top, int32(s), -int32(s))
	}
	return float32(math.Sqrt(float64(sum / float32(len(b))))), float32(top)
}

func (a *AGC) level(b []int16) {
	rms, peak := measure(b)

	switch {
	case a.floor <= 0:
		a.floor = max(rms, 1)
	case rms < a.floor:
		a.floor += (rms - a.floor) * a.floorDown
	default:
		a.floor = min(rms, a.floor*a.floorRise)
	}
	a.floor = max(a.floor, 1)

	if rms >= a.gate && rms >= a.floor*a.over {
		w := a.want(rms)
		if w < a.gain {
			a.gain += (w - a.gain) * a.fall
		} else {
			a.gain = min(w, a.gain*a.riseStep)
		}
	} else if c := a.roomCap(); a.gain > c {
		// A room that got louder brings the gain down with it, as speech would.
		a.gain += (c - a.gain) * a.fall
	}

	g := a.gain
	if peak > 0 {
		g = min(g, a.headroom/peak)
	}
	g = min(g, a.applied*a.releaseStep)

	// Up is a ramp across the block, so a rising gain makes no step; down is the whole block at once,
	// since a ramp down would start the block at a gain that may take its peak over the limit. Either
	// way no sample gets more than g, and g keeps the block's peak at the limit.
	step := float32(0)
	if g > a.applied {
		step = (g - a.applied) / float32(len(b))
	} else {
		a.applied = g
	}
	gi := a.applied
	for i, s := range b {
		gi += step
		v := float32(s) * gi
		switch {
		case v >= fullScale-1:
			b[i] = fullScale - 1
			a.Clipped++
		case v <= -fullScale:
			b[i] = -fullScale
			a.Clipped++
		case v >= 0:
			b[i] = int16(v + 0.5)
		default:
			b[i] = int16(v - 0.5)
		}
	}
	a.applied = g
}
