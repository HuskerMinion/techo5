// Package aec removes the echo of what a device is playing from what its microphone hears, given a
// reference of the playback.
//
// It is a normalized least-mean-squares adaptive filter: it learns the path from the speaker back
// into the microphone and subtracts its prediction. The path has to be reasonably stationary, so the
// microphone it runs on should be a fixed one rather than the output of a beamformer that steers.
//
// The reference must be sample-aligned with the microphone. Hardware that gives a loopback on the
// capture stream satisfies this by construction; a reference taken from the playback side does not,
// and would need its own delay estimation and drift tracking first.
//
// This package is deliberately standalone: nothing outside the standard library, so it can be lifted
// out and used elsewhere.
package aec

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"sync/atomic"

	"github.com/HuskerMinion/techo5/echod/internal/lib/vec"
)

const (
	// full is int16 full scale. Samples are normalized on the way in so the constants below are
	// absolute levels rather than depending on the caller's units.
	full = 32768

	// quiet is the mean square per tap below which the reference counts as silence, about -60 dBFS.
	// Adapting then would fit the filter to whatever the microphone hears on its own, which is the
	// one thing it must never learn.
	quiet = 1e-6

	// reg keeps the step bounded when the reference is only just above quiet.
	reg = 1e-6

	// erleTau is the averaging length of the reported ERLE, in samples.
	erleTau = ERLETau

	// refreshEvery recomputes the running reference power from scratch, in multiples of the filter
	// length. Maintaining it incrementally is what keeps a step O(taps) rather than O(taps) twice,
	// but the error in a float32 accumulator grows without a periodic reset.
	refreshEvery = 16

	// dtdAlpha is the per-sample smoothing factor for the double-talk detector's power and
	// cross-correlation estimates (time constant 128 samples, 8 ms at 16 kHz). That is fast enough
	// to catch a near-end onset before the filter weights move far, while smoothing over individual
	// zero-crossings.
	dtdAlpha = 1.0 / 128.0

	// dtdHangover is how many samples adaptation stays frozen after double talk ends (100 ms at
	// 16 kHz), bridging brief pauses between syllables so near-end speech does not perturb the
	// weights mid-utterance.
	dtdHangover = 1600

	// dtdCorrSq is the squared normalized cross-correlation (pDY² / (pD·pY)) below which a
	// converged filter treats the microphone as containing near-end speech and freezes adaptation.
	// Normalized cross-correlation is invariant to speaker volume changes (d = k·y still yields 1.0),
	// whereas independent near-end speech pulls it down to P_echo / (P_echo + P_near).
	dtdCorrSq = 0.65

	// dtdConvergeCorrSq, dtdConvergeRatio, dtdConvergeDwell, and dtdBroadbandRatio are what a
	// filter must reach before its echo estimate is trusted to detect double talk: strong positive
	// correlation and at least ~6 dB of echo removed sustained for 100 ms while the reference is
	// broadband (a 4-tap linear predictor at lags 4, 8, 12, 16 leaves at least 8% residual energy).
	// Any one- or two-tone chime (such as 660 + 880 Hz) is predicted to under 1% residual and
	// therefore never latches converged with narrowband weights.
	dtdConvergeCorrSq = 0.80
	dtdConvergeRatio  = 0.25
	dtdConvergeDwell  = 1600
	dtdBroadbandRatio = 0.08

	// dtdGainDropRatio is the fraction of the converged echo-path gain (sY / sX) below which a
	// held-off filter concludes its echo estimate collapsed (for example, broadband playback after
	// a narrowband chord) and unlatches converged after dtdDivergeLimit samples. During genuine
	// double talk, y = w*x is independent of near-end speech so sY/sX stays near convGain.
	dtdGainDropRatio = 0.15

	// dtdEstQuiet is the minimum smoothed echo-estimate power (-60 dBFS) required before a
	// converged filter counts low correlation toward double talk, preventing phrase onsets (during
	// acoustic delay) and phrase endings (decaying into room noise) from tripping dtdHold.
	dtdEstQuiet = 1e-6

	// dtdOnsetSamples is how many consecutive low-correlation samples (8 ms at 16 kHz, matching the
	// EMA time constant) a converged filter requires before asserting dtdHold, rejecting brief
	// onset mismatches while error-power step scaling already bounds updates during those samples.
	dtdOnsetSamples = 128

	// dtdMaxColdGainSq is the microphone-to-reference power ratio above which adaptation freezes
	// immediately: +26 dB (400x power), giving ~2 dB headroom for 8 ms power fluctuations over
	// high-gain physical coupling up to +24 dB while still immediately blocking #484 quiet-ref /
	// loud-near-end double talk (+28 to +44 dB) before the filter has learned the room.
	dtdMaxColdGainSq = 400.0

	// dtdColdStepGainSq is the error-to-reference power ratio above which an unconverged (or
	// NoHold) filter scales its step size down inversely with error power until the filter shows
	// it is learning real echo: +9 dB (8x power). That keeps weight growth tightly bounded on
	// uncorrelated near-end speech even below dtdMaxColdGainSq, while high-coupling echo lifts
	// the bound smoothly as mic-to-estimate correlation proves the signal is echo.
	dtdColdStepGainSq = 8.0

	// dtdColdEchoMinCorrSq and dtdColdEchoCorrSq define the squared mic-to-estimate correlation
	// ramp over which an unconverged filter lifts its cold-start step bound from dtdColdStepGainSq
	// up to c.pD (full Mu, still clamping sudden spikes above pD). From zero weights on pure echo,
	// normalized correlation grows independently of step size and crosses this band within ~10 ms
	// even while throttled; uncorrelated near-end speech stays below dtdColdEchoMinCorrSq and
	// remains tightly throttled.
	dtdColdEchoMinCorrSq = 0.06
	dtdColdEchoCorrSq    = 0.18

	// dtdSlowAlpha is the smoothing factor for the slow error-to-estimate correlation used to
	// distinguish an echo path change from double talk (time constant 4096 samples, 256 ms at
	// 16 kHz). Averaging over several hundred milliseconds averages out the zero-mean cross-term
	// of independent near-end speech while tracking persistent over-subtraction after a path shift.
	dtdSlowAlpha = 1.0 / 4096.0

	// dtdPathChangeCorrSq is the squared negative correlation (sEY² / (sE·sY)) between the error
	// and the echo estimate above which a frozen, converged filter concludes the echo path changed.
	// During genuine double talk on a converged filter, e = s is uncorrelated with y (E[e·y] = 0)
	// regardless of near-end speech loudness; after a partial or full echo path change where the
	// old path weakens, e = d - y is systematically negatively correlated with y.
	dtdPathChangeCorrSq = 0.15

	// dtdDivergeLimit is how many samples persistent negative error-to-estimate correlation must
	// hold (250 ms at 16 kHz) before dropping the converged latch so the filter re-learns at full
	// speed.
	dtdDivergeLimit = 4000

	// dtdHoldMuScale is the reduced step-size factor used while a converged filter is held off and
	// microphone power is within plausible echo range of the reference. It lets the filter slowly
	// track path changes that preserve the old path intact (where E[e·y] = 0), while error-power
	// step scaling keeps double-talk weight misadjustment tightly bounded.
	dtdHoldMuScale = 1.0 / 16.0

	// dtdEps guards correlation and step-scaling denominators against zero and denormals.
	dtdEps = 1e-12

	// dtdFlush zeroes decaying EMA accumulators before they drift into float64 subnormals on ARM.
	dtdFlush = 1e-30
)

// Config is how a Canceller is set up.
type Config struct {
	// Taps is the filter length in samples, so the echo tail it can reach is Taps/rate seconds. It
	// has to cover the delay through the playback and capture hardware as well as the acoustics.
	Taps int

	// Mu is how fast it adapts, between 0 and 2, where larger converges sooner and tracks a changing
	// room better at the cost of more misadjustment. 0.3 is a reasonable default.
	Mu float64

	// NoHold disables the converged double-talk freeze, keeping only the step-size bound and
	// loud-near-end freeze. Use it on a short tail filter running behind another canceller (such as
	// Freq), where the upstream filter's convergence looks like a sudden loss of correlation.
	NoHold bool
}

// Canceller is one microphone's filter. It is stateful and streaming: frames have to be given to it
// in order, and it is not safe for concurrent use. SetAdapting and Adapting are the exception, so
// that the switch can be thrown from whatever goroutine noticed somebody talking.
type Canceller struct {
	mu       float32
	taps     int
	invN     float64
	quietPow float32
	regPow   float32
	noHold   bool

	// w is the filter. hist holds the reference twice over, so the Taps most recent samples are
	// always one contiguous slice ending at at+taps.
	w    []float32
	hist []float32
	at   int

	// pow is the sum of squares of the current window, maintained incrementally.
	pow   float32
	since int

	// adapting is atomic because it is the one field a caller changes from elsewhere. The
	// conversation turns learning off the moment it starts listening to somebody, from its own
	// goroutine, while the capture loop is reading it once per sample in step.
	adapting atomic.Bool

	sumD, sumE float64

	// Double-talk detector state (reader goroutine only): fast smoothed powers of the reference,
	// microphone, echo estimate and error, plus their cross-correlation; slower error-to-estimate
	// statistics for distinguishing echo path changes from double talk; a 4-tap linear predictor
	// on the reference (only run while unconverged) to reject narrowband chimes; onset/hangover
	// counters, convergence dwell counter and latch, and a divergence counter.
	pX, pD, pY, pE, pDY float64
	sX, sY, sE, sEY     float64
	predW               [4]float64
	pPredE              float64
	convGain            float64
	convGainAge         int
	dtdBad              int
	dtdHold             int
	convergeCount       int
	converged           bool
	diverged            int
	mutedFrame          bool // the frame being processed is all zeros (a muted mic)

	out []int16
}

// New builds a Canceller.
func New(cfg Config) (*Canceller, error) {
	if cfg.Taps <= 0 {
		return nil, fmt.Errorf("aec: taps must be positive, got %d", cfg.Taps)
	}
	if cfg.Mu <= 0 || cfg.Mu >= 2 {
		return nil, fmt.Errorf("aec: mu must be between 0 and 2, got %v", cfg.Mu)
	}

	c := &Canceller{
		mu:       float32(cfg.Mu),
		taps:     cfg.Taps,
		invN:     1.0 / float64(cfg.Taps),
		quietPow: quiet * float32(cfg.Taps),
		regPow:   reg * float32(cfg.Taps),
		noHold:   cfg.NoHold,
		w:        make([]float32, cfg.Taps),
		hist:     make([]float32, 2*cfg.Taps),
	}
	c.adapting.Store(true)
	return c, nil
}

// ErrLength is returned when the microphone and reference frames are not the same length.
var ErrLength = errors.New("aec: mic and ref must be the same length")

// Process subtracts the echo from one frame and returns what is left. The returned slice is reused
// on the next call.
func (c *Canceller) Process(mic, ref []int16) ([]int16, error) {
	if len(mic) != len(ref) {
		return nil, ErrLength
	}

	if cap(c.out) < len(mic) {
		c.out = make([]int16, len(mic))
	}
	c.out = c.out[:len(mic)]

	// A frame of exact zeros is a muted mic (a software cut or a mute switch). The filter still steps
	// through it so its reference history keeps pace, but holds its weights from the first such frame
	// (step's own pD check would take tens of milliseconds, adapting toward e = -y meanwhile), and the
	// frame is handed on as silence: its output would be the echo estimate, the playback itself.
	c.mutedFrame = !slices.ContainsFunc(mic, func(v int16) bool { return v != 0 })
	for i := range mic {
		e := c.step(float32(ref[i])/full, float32(mic[i])/full)

		v := e * full
		switch {
		case v > math.MaxInt16:
			v = math.MaxInt16
		case v < math.MinInt16:
			v = math.MinInt16
		}
		c.out[i] = int16(v)
	}
	if c.mutedFrame {
		clear(c.out)
	}
	return c.out, nil
}

// step is one sample: predict the echo, subtract it, and move the filter toward what was left.
func (c *Canceller) step(x, d float32) float32 {
	n := c.taps

	old := c.hist[c.at]
	c.hist[c.at] = x
	c.hist[c.at+n] = x
	c.pow += x*x - old*old

	c.at++
	if c.at == n {
		c.at = 0
	}

	win := c.hist[c.at : c.at+n]

	c.since++
	if c.since >= n*refreshEvery {
		c.since = 0
		c.pow = vec.SumSquares(win)
	}

	// The dot and the AddScaled below are the whole cost of the filter, which is why they go through
	// SIMD. Hand unrolling them in Go measured no faster than plain loops on a Cortex-A53.
	y := vec.Dot(c.w, win)
	e := d - y

	xf, df, yf, ef := float64(x), float64(d), float64(y), float64(e)
	x2, d2, y2, e2 := xf*xf, df*df, yf*yf, ef*ef
	c.pX += dtdAlpha * (x2 - c.pX)
	c.pD += dtdAlpha * (d2 - c.pD)
	c.pY += dtdAlpha * (y2 - c.pY)
	c.pE += dtdAlpha * (e2 - c.pE)
	c.pDY += dtdAlpha * (df*yf - c.pDY)
	if c.pX < dtdFlush {
		c.pX = 0
	}
	if c.pD < dtdFlush {
		c.pD = 0
	}
	if c.pY < dtdFlush {
		c.pY = 0
	}
	if c.pE < dtdFlush {
		c.pE = 0
	}
	if c.pDY > -dtdFlush && c.pDY < dtdFlush {
		c.pDY = 0
	}

	// A converged filter on a silent mic (muted or blocked) during playback holds still and keeps
	// none of the frame in its statistics, as with no playback: adapting toward e = -y would shrink the
	// weights to nothing (stalled near 0 dB once the echo came back), and e = -y in the slow sums
	// would read as a path change when the mic comes back.
	// A muted frame holds whatever the filter's state: it carries no echo to learn from.
	silent := c.mutedFrame || (c.converged && c.pD <= quiet)
	if c.pow > c.quietPow && !silent {
		// Compare microphone power against the larger of the fast-smoothed reference power (same
		// 8 ms time scale as pD, avoiding dilution on transients) and the window average (which spans
		// the acoustic delay after a short burst).
		pRef := max(c.pX, float64(c.pow)*c.invN)
		loudNear := c.pD > dtdMaxColdGainSq*pRef

		if c.noHold {
			if c.adapting.Load() && !loudNear {
				mu := float64(c.mu)
				errScale := max(c.pE, 0.1*e2)
				if limit := dtdColdStepGainSq * pRef; errScale > limit {
					mu *= limit / errScale
				}
				g := float32(mu) * e / (c.pow + c.regPow)
				vec.AXPY(c.w, g, win)
			}
		} else {
			c.sX += dtdSlowAlpha * (x2 - c.sX)
			c.sY += dtdSlowAlpha * (y2 - c.sY)
			c.sE += dtdSlowAlpha * (e2 - c.sE)
			c.sEY += dtdSlowAlpha * (ef*yf - c.sEY)
			if c.sX < dtdFlush {
				c.sX = 0
			}
			if c.sY < dtdFlush {
				c.sY = 0
			}
			if c.sE < dtdFlush {
				c.sE = 0
			}
			if c.sEY > -dtdFlush && c.sEY < dtdFlush {
				c.sEY = 0
			}

			dy2 := c.pDY * c.pDY
			dp := c.pD * c.pY
			posCorr := c.pDY > 0 && c.pD > dtdEps && c.pY > dtdEps

			broadband := false
			if !c.converged {
				broadband = true
				if n >= 17 {
					// 4-tap NLMS predictor at lags 4, 8, 12, 16 (well-separated phase for tones).
					px0, px1, px2, px3 := float64(win[n-5]), float64(win[n-9]), float64(win[n-13]), float64(win[n-17])
					pe := xf - (c.predW[0]*px0 + c.predW[1]*px1 + c.predW[2]*px2 + c.predW[3]*px3)
					c.pPredE += dtdAlpha * (pe*pe - c.pPredE)
					if c.pPredE < dtdFlush {
						c.pPredE = 0
					}
					p4 := px0*px0 + px1*px1 + px2*px2 + px3*px3
					if p4 > dtdEps {
						pg := 0.25 * pe / (p4 + 1e-6)
						c.predW[0] += pg * px0
						c.predW[1] += pg * px1
						c.predW[2] += pg * px2
						c.predW[3] += pg * px3
					}
					broadband = c.pPredE >= dtdBroadbandRatio*c.pX
				}

				if broadband && posCorr && dy2 >= dtdConvergeCorrSq*dp && c.pE < dtdConvergeRatio*c.pD {
					if c.convergeCount++; c.convergeCount >= dtdConvergeDwell {
						c.converged = true
						c.convergeCount = 0
						if c.sX > dtdEps {
							c.convGain = c.sY / c.sX
						} else {
							c.convGain = c.pY / pRef
						}
						c.convGainAge = 0
					}
				} else if c.convergeCount > 0 {
					c.convergeCount--
				}
			}

			if loudNear {
				c.dtdHold = dtdHangover
				c.dtdBad = 0
			} else if c.converged {
				lowCorr := c.pY > dtdEstQuiet && c.pD > quiet && (!posCorr || dy2 < dtdCorrSq*dp)
				if lowCorr {
					if c.dtdHold > 0 {
						c.dtdHold = dtdHangover
					} else if c.dtdBad++; c.dtdBad >= dtdOnsetSamples {
						c.dtdHold = dtdHangover
						c.dtdBad = 0
					}
				} else {
					c.dtdBad = 0
					if c.dtdHold > 0 {
						c.dtdHold--
					} else if c.pD > quiet {
						// Not while the mic is silent (muted or blocked): the filter holds still
						// then, and a gain taken from no echo would mean nothing. A zero estimate
						// would also switch the gain-collapse check off for good.
						if c.convGainAge++; c.convGainAge >= 1024 {
							c.convGainAge = 0
							if c.sX > dtdEps && c.sY > dtdEps {
								c.convGain = c.sY / c.sX
							}
						}
					}
				}
			} else if c.dtdHold > 0 {
				c.dtdHold--
			}

			// A converged filter held off by a path change systematically over-subtracts the old path,
			// producing a persistent negative correlation between the error and the echo estimate, or
			// (after a narrowband sound) sees its echo-estimate gain collapse on broadband playback.
			// Genuine double talk adds independent near-end speech, leaving E[e*y] near zero and sY/sX
			// unchanged.
			pathChanged := c.sE > dtdEps && c.sY > dtdEps && c.sEY < 0 &&
				c.sEY*c.sEY > dtdPathChangeCorrSq*c.sE*c.sY
			gainCollapsed := c.convGain > 0 && c.sX > dtdEps && c.sY < dtdGainDropRatio*c.convGain*c.sX
			if c.converged && c.dtdHold > 0 && !loudNear && (pathChanged || gainCollapsed) {
				if c.diverged++; c.diverged >= dtdDivergeLimit {
					c.converged = false
					c.convergeCount = 0
					c.convGain = 0
					c.convGainAge = 0
					c.dtdHold = 0
					c.dtdBad = 0
					c.diverged = 0
				}
			} else if c.diverged > 0 {
				c.diverged--
			}

			if c.adapting.Load() && !loudNear {
				var mu float64
				if c.dtdHold == 0 {
					mu = float64(c.mu)
					errScale := max(c.pE, 0.1*e2)
					// A converged filter with no echo estimate left (pY at zero) has nothing to scale
					// its step by, so it takes the cold-start cap rather than a full, unchecked step.
					if c.converged && c.pY > dtdEps {
						if errScale > c.pY {
							mu *= c.pY / errScale
						}
					} else if limit := dtdColdStepGainSq * pRef; errScale > limit {
						mu *= c.coldStepScale(limit, errScale, dy2, dp, broadband && posCorr)
					}
				} else if c.converged && c.pY > dtdEps {
					mu = float64(c.mu) * dtdHoldMuScale
					errScale := max(c.pE, 0.1*e2)
					if errScale > c.pY {
						mu *= c.pY / errScale
					}
				}
				if mu > 0 {
					g := float32(mu) * e / (c.pow + c.regPow)
					vec.AXPY(c.w, g, win)
				}
			}
		}
	} else {
		c.dtdBad = 0
		if c.dtdHold > 0 {
			c.dtdHold--
		}
		if c.diverged > 0 {
			c.diverged--
		}
	}

	// A held filter on a silent mic must not hand on e = -y, its echo estimate (the playback
	// itself), so it hands on whichever is smaller, e or the mic: soft echo and the first samples
	// after the mic comes back are still cancelled while the 8 ms average catches up. Process
	// silences a frame of exact zeros outright.
	if silent && e2 > d2 {
		e, e2 = d, d2
	}
	c.sumD = c.sumD*(1-1.0/erleTau) + d2
	c.sumE = c.sumE*(1-1.0/erleTau) + e2
	if c.sumD < dtdFlush {
		c.sumD = 0
	}
	if c.sumE < dtdFlush {
		c.sumE = 0
	}

	return e
}

// coldStepScale returns the step-size factor for an unconverged filter whose error power exceeds
// limit, lifting the bound smoothly toward c.pD as positive mic-to-estimate correlation confirms
// learnable echo on a broadband reference.
func (c *Canceller) coldStepScale(limit, errScale, dy2, dp float64, echoCandidate bool) float64 {
	if echoCandidate && c.pE < c.pD && dy2 > dtdColdEchoMinCorrSq*dp {
		r2 := dy2 / dp
		if r2 >= dtdColdEchoCorrSq {
			limit = max(limit, c.pD)
		} else {
			u := (r2 - dtdColdEchoMinCorrSq) / (dtdColdEchoCorrSq - dtdColdEchoMinCorrSq)
			limit = max(limit, u*u*c.pD)
		}
	}
	if errScale > limit {
		return limit / errScale
	}
	return 1
}

// SetAdapting stops or resumes learning while still canceling with what it has. Freezing is what to
// do when someone is talking over the playback: the filter cannot tell their voice from an echo it
// has predicted badly, and would corrupt itself trying to cancel it.
func (c *Canceller) SetAdapting(on bool) { c.adapting.Store(on) }

// Adapting reports whether it is learning.
func (c *Canceller) Adapting() bool { return c.adapting.Load() }

// ERLE is the echo return loss enhancement over roughly the last erleTau samples: how much quieter
// the output is than the microphone was. It measures whatever the filter removed, so it is only
// meaningful while there is playback to remove.
func (c *Canceller) ERLE() float64 {
	if c.sumE <= 0 || c.sumD <= 0 {
		return 0
	}
	return 10 * math.Log10(c.sumD/c.sumE)
}

// Reset forgets the room. Worth doing when playback stops and starts again somewhere acoustically
// different, and necessary if the microphone it is running on changes.
func (c *Canceller) Reset() {
	for i := range c.w {
		c.w[i] = 0
	}
	for i := range c.hist {
		c.hist[i] = 0
	}
	c.at, c.pow, c.since = 0, 0, 0
	c.sumD, c.sumE = 0, 0
	c.pX, c.pD, c.pY, c.pE, c.pDY = 0, 0, 0, 0, 0
	c.sX, c.sY, c.sE, c.sEY = 0, 0, 0, 0
	c.predW = [4]float64{}
	c.pPredE, c.convGain, c.convGainAge = 0, 0, 0
	c.dtdBad, c.dtdHold, c.convergeCount, c.converged, c.diverged = 0, 0, 0, false, 0
}

// Taps is the filter length it was built with.
func (c *Canceller) Taps() int { return c.taps }

// ERLETau is how many samples every canceller here averages its reported ERLE over, for a filter
// built from them that reports its own.
const ERLETau = 8000
