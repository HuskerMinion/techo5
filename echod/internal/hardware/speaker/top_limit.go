package speaker

import (
	"encoding/binary"
	"math"
)

const (
	// radarTopLimitStep is the lowest effective output volume step at which the Echo 2nd gen's
	// sustained-output limiter engages: steps 29 and 30 only, leaving steps 0 to 28 untouched.
	radarTopLimitStep = VolumeSteps - 1

	// topLimitCeilingDB is the sustained RMS ceiling in dBFS on radar at steps 29 and 30: -9 dBFS
	// RMS (0.3548 linear RMS, holding a steady 0 dBFS sine wave to -6 dBFS peak = 0.5018, or 25%
	// of full-scale electrical power). This cancels both asp.Radar's +3 dB OutputTrim after the
	// vendor MBCL limiter and the 2 to 3 dB that steps 29 and 30 add above step 28, keeping steady
	// full-scale output no louder than step 28 while leaving quiet audio, speech, and short
	// full-scale transients untouched.
	topLimitCeilingDB = -9.0

	// topLimitBlock is how many samples the limiter averages per gain update: 32 samples (0.67 ms
	// at 48 kHz), which divides every board's playback period evenly (1024, 768, 960) and keeps the
	// square root out of the per-sample loop on 32-bit ARM.
	topLimitBlock = 32

	// topLimitRMSS, topLimitAttackS, and topLimitReleaseS are the detector and gain-smoother time
	// constants in seconds. A symmetric 20 ms RMS integrator measures true mean-square power at
	// every frequency without bass bias and lets short full-scale transients (up to ~5 ms) pass
	// below the ceiling untouched; a 10 ms gain attack catches an 80 ms steady tone well before the
	// amplifier supply rail sags; a 250 ms release matches the vendor limiter's 180 to 400 ms
	// release range and switches out smoothly with no click when volume drops to step 28.
	topLimitRMSS     = 0.020
	topLimitAttackS  = 0.010
	topLimitReleaseS = 0.250

	// topLimitIdleGain is how close to unity gain must release before snapping to exact 1.0
	// (< 0.001 dB, under 3 LSBs of 16-bit audio), and topLimitIdleEnv is the floor below which a
	// decaying RMS envelope snaps to zero so the limiter becomes a zero-cost bypass once quiet.
	topLimitIdleGain = 1 - 1e-4
	topLimitIdleEnv  = 1e-12
)

var (
	topLimitCeiling   = math.Pow(10, topLimitCeilingDB/20)
	topLimitCeilingSq = topLimitCeiling * topLimitCeiling

	topLimitRMSCo = smoothCo(topLimitBlock, topLimitRMSS)
	topLimitAttCo = smoothCo(topLimitBlock, topLimitAttackS)
	topLimitRelCo = smoothCo(topLimitBlock, topLimitReleaseS)

	// topLimitStep is the lowest effective output step at which the sustained-output limiter
	// engages on this board, or 0 for no board limiter. Set by the Echo 2nd gen's paths
	// (paths_dot.go) and read on each period so tests can select the board directly.
	topLimitStep = func() int { return 0 }
)

// smoothCo is the per-sub-block coefficient of a one-pole filter with time constant tauS seconds.
func smoothCo(samples int, tauS float64) float64 {
	return 1 - math.Exp(-float64(samples)/(float64(Rate)*tauS))
}

// topLimiter holds loud, steady speaker output under topLimitCeiling without clipping short peaks
// or adding look-ahead latency. The zero value is ready to use (bypassed at unity gain); only the
// write loop touches it.
type topLimiter struct {
	env float64 // symmetric exponential moving average of sample power (mean square)
	cut float64 // current attenuation 1 - gain, in [0, 1); 0 is unity gain
}

// idle reports whether the limiter is completely settled at unity gain with zero detector state.
func (l *topLimiter) idle() bool { return l.cut == 0 && l.env == 0 }

// reset clears the detector and restores unity gain immediately, used when audio leaves the
// internal speaker (headphones or external sink).
func (l *topLimiter) reset() { l.env, l.cut = 0, 0 }

// step advances the RMS detector and gain smoother over n samples of mean-square power pow and
// returns the gain at the start (g0) and end (g1) of the sub-block.
func (l *topLimiter) step(pow float64, n int, active bool) (g0, g1 float64) {
	rmsCo, attCo, relCo := topLimitRMSCo, topLimitAttCo, topLimitRelCo
	if n != topLimitBlock {
		rmsCo = smoothCo(n, topLimitRMSS)
		attCo = smoothCo(n, topLimitAttackS)
		relCo = smoothCo(n, topLimitReleaseS)
	}

	if active {
		l.env += rmsCo * (pow - l.env)
	} else {
		l.env -= rmsCo * l.env
	}
	if l.env < topLimitIdleEnv {
		l.env = 0
	}

	target := 1.0
	if active && l.env > topLimitCeilingSq {
		target = topLimitCeiling / math.Sqrt(l.env)
	}

	g0 = 1 - l.cut
	if target < g0 {
		g1 = g0 + attCo*(target-g0)
	} else {
		g1 = g0 + relCo*(target-g0)
		if target == 1 && g1 >= topLimitIdleGain {
			g1 = 1
		}
	}
	l.cut = 1 - g1
	return g0, g1
}

// processFloat limits a normalized mono float32 block in place. When active is false and the
// limiter has already released to unity, it returns immediately without touching x.
func (l *topLimiter) processFloat(x []float32, active bool) {
	if !active && l.idle() {
		return
	}
	for off := 0; off < len(x); off += topLimitBlock {
		blk := x[off:min(off+topLimitBlock, len(x))]
		var sum float32
		if active {
			for _, v := range blk {
				sum += v * v
			}
		}
		g0, g1 := l.step(float64(sum)/float64(len(blk)), len(blk), active)
		if g0 == 1 && g1 == 1 {
			continue
		}
		step := float32((g1 - g0) / float64(len(blk)))
		g := float32(g0)
		for j, v := range blk {
			g += step
			blk[j] = v * g
		}
	}
}

// processS16Stereo limits an interleaved stereo S16_LE block in place, used when the untuned path
// runs at the top steps on radar or while releasing across silence after playback stops.
func (l *topLimiter) processS16Stereo(buf []byte, active bool) {
	if !active && l.idle() {
		return
	}
	frames := len(buf) / (Channels * 2)
	for off := 0; off < frames; off += topLimitBlock {
		n := min(topLimitBlock, frames-off)
		var sum int64
		if active {
			base := off * Channels * 2
			for j := range n {
				p := base + j*4
				lf := int64(int16(binary.LittleEndian.Uint16(buf[p:])))
				rf := int64(int16(binary.LittleEndian.Uint16(buf[p+2:])))
				sum += lf*lf + rf*rf
			}
		}
		pow := float64(sum) / (float64(n) * Channels * full * full)
		g0, g1 := l.step(pow, n, active)
		if g0 == 1 && g1 == 1 {
			continue
		}
		step := float32((g1 - g0) / float64(n))
		g := float32(g0)
		base := off * Channels * 2
		for j := range n {
			g += step
			p := base + j*4
			lv := float32(int16(binary.LittleEndian.Uint16(buf[p:]))) * g
			rv := float32(int16(binary.LittleEndian.Uint16(buf[p+2:]))) * g
			binary.LittleEndian.PutUint16(buf[p:], uint16(clamp16(lv)))
			binary.LittleEndian.PutUint16(buf[p+2:], uint16(clamp16(rv)))
		}
	}
}
