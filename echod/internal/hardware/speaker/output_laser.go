//go:build laser

package speaker

import (
	"encoding/binary"
	"log/slog"
	"math"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/asp"
)

// The Echo 4th gen (laser) carries three drivers on two TAS5805M amplifiers across a four-channel
// eTDM2 frame (the device tree forces etdm2-out to 4 ch / 96 kHz / 32-bit, two codecs
// tas5805m_1/tas5805m_2): amplifier A (interconnect O04/O05) drives the two tweeters, amplifier B
// (O06/O07) the woofer.
//
// The engine mixes in stereo (Channels). Rather than thread a channel count through the whole
// pipeline, laser opens the DLM multichannel front end at hwOutChannels and expandOutput turns each
// stereo period into the four-channel frame, right before the upsampler (so it runs at Rate, which is
// what the vendor tuning is designed for). It does this through the vendor's own three-driver tuning
// (lib/asp LaserTuning: the Crossover_Singleton_*, DEQ_* and the two limiter groups out of AFE.cfg),
// so the drivers are crossed over and driver-EQ'd and the woofer is held off its excursion by the
// limiter, as Fire OS runs them. When the vendor files are not on the unit yet (nothing adopted into
// the store or vendor path), it falls back to a plain 350 Hz Linkwitz-Riley crossover so the woofer
// still plays, untuned.
const hwOutChannels = 4

// LaserMultiDriver tells the shared player to set up the three-driver vendor tuning, and never the
// generic single-driver one.
const LaserMultiDriver = true

// laserTune is the loaded vendor tuning, or nil when its files are not on the unit (then the fallback
// crossover plays). One playback goroutine runs, so a single instance is enough.
var laserTune *asp.LaserTuning

// laser holds the processing buffers reused each period.
var laser struct {
	l, r, tL, tR, w []float32
	out             []byte
}

// laserSetup loads the vendor tuning from the unit's store or vendor path. Called once at start; it
// returns whether the tuning is in use (false means the fallback crossover plays).
func laserSetup() bool {
	for _, dir := range tuningDirs {
		t, err := asp.LoadLaserTuning(dir, period)
		if err == nil {
			laserTune = t
			slog.Info("laser three-driver vendor tuning loaded", "dir", dir, "driver_eq", t.DriverFiles())
			return true
		}
		slog.Info("laser vendor tuning not in this path", "dir", dir, "err", err)
	}
	slog.Warn("laser vendor tuning unavailable; playing with the plain crossover")
	return false
}

// laserActive reports whether the vendor tuning is driving the output.
func laserActive() bool { return laserTune != nil }

// laserSetVolume tells the tuning the dial position (a fraction of full volume) and how hot the unit
// is, so it picks its Volume Dependent EQ and the limiters follow.
func laserSetVolume(share float64, heat int) {
	if laserTune != nil {
		laserTune.Volume(share)
		laserTune.Throttle(heat)
	}
}

// laserDelayNS is the vendor tuning's own latency (the limiters' look-ahead and re-framing) in
// nanoseconds, for the software echo reference's timing.
func laserDelayNS() int64 {
	if laserTune == nil {
		return 0
	}
	return int64(laserTune.Delay(period)) * int64(time.Second) / int64(Rate)
}

// resetOutput clears the output stage's filter and limiter state; called when the stream (re)opens.
func resetOutput() {
	if laserTune != nil {
		laserTune.Reset()
		return
	}
	for i := range xover.woof {
		xover.woof[i].reset()
		xover.hpL[i].reset()
		xover.hpR[i].reset()
	}
}

func putS16(b []byte, v float64) {
	if v > 32767 {
		v = 32767
	} else if v < -32768 {
		v = -32768
	}
	binary.LittleEndian.PutUint16(b, uint16(int16(math.Round(v))))
}

// expandOutput turns an interleaved S16 stereo period (at Rate) into the four-channel S16 frame the
// laser card wants. With the vendor tuning loaded it renders the three drivers through it; otherwise
// it falls back to the plain crossover.
func expandOutput(in []byte, rate int) []byte {
	if laserTune == nil {
		return expandOutputFallback(in, rate)
	}
	const inFrame = 2 * Channels // S16 stereo: 4 bytes a frame
	frames := len(in) / inFrame
	if cap(laser.l) < frames {
		laser.l = make([]float32, frames)
		laser.r = make([]float32, frames)
		laser.tL = make([]float32, frames)
		laser.tR = make([]float32, frames)
		laser.w = make([]float32, frames)
	}
	l, r := laser.l[:frames], laser.r[:frames]
	tL, tR, w := laser.tL[:frames], laser.tR[:frames], laser.w[:frames]
	const scale = 1.0 / 32768
	for f := 0; f < frames; f++ {
		l[f] = float32(int16(binary.LittleEndian.Uint16(in[f*inFrame:]))) * scale
		r[f] = float32(int16(binary.LittleEndian.Uint16(in[f*inFrame+2:]))) * scale
	}
	laserTune.Process(l, r, tL, tR, w)
	need := frames * 2 * hwOutChannels
	if cap(laser.out) < need {
		laser.out = make([]byte, need)
	}
	laser.out = laser.out[:need]
	for f := 0; f < frames; f++ {
		o := f * 2 * hwOutChannels
		putS16(laser.out[o:], float64(tL[f])*32768)   // ch0 -> O04 tweeter L
		putS16(laser.out[o+2:], float64(tR[f])*32768) // ch1 -> O05 tweeter R
		putS16(laser.out[o+4:], float64(w[f])*32768)  // ch2 -> O06 woofer
		putS16(laser.out[o+6:], float64(w[f])*32768)  // ch3 -> O07 woofer
	}
	return laser.out
}

// --- Fallback: a plain crossover for when the vendor tuning is not on the unit. ---

// crossoverHz is where the woofer hands over to the tweeters in the fallback crossover.
const crossoverHz = 350.0

// biquad is one second-order section, transposed direct form II.
type biquad struct{ b0, b1, b2, a1, a2, z1, z2 float64 }

func (q *biquad) reset() { q.z1, q.z2 = 0, 0 }

func (q *biquad) step(x float64) float64 {
	y := q.b0*x + q.z1
	q.z1 = q.b1*x - q.a1*y + q.z2
	q.z2 = q.b2*x - q.a2*y
	return y
}

func butterLow(fc, fs float64) biquad {
	k := math.Tan(math.Pi * fc / fs)
	n := 1 / (1 + math.Sqrt2*k + k*k)
	return biquad{b0: k * k * n, b1: 2 * k * k * n, b2: k * k * n, a1: 2 * (k*k - 1) * n, a2: (1 - math.Sqrt2*k + k*k) * n}
}

func butterHigh(fc, fs float64) biquad {
	k := math.Tan(math.Pi * fc / fs)
	n := 1 / (1 + math.Sqrt2*k + k*k)
	return biquad{b0: n, b1: -2 * n, b2: n, a1: 2 * (k*k - 1) * n, a2: (1 - math.Sqrt2*k + k*k) * n}
}

var xover struct {
	fs       float64
	woof     [2]biquad
	hpL, hpR [2]biquad
	out      []byte
}

func expandOutputFallback(in []byte, rate int) []byte {
	fs := float64(rate)
	if xover.fs != fs {
		lp, hp := butterLow(crossoverHz, fs), butterHigh(crossoverHz, fs)
		xover.woof = [2]biquad{lp, lp}
		xover.hpL = [2]biquad{hp, hp}
		xover.hpR = [2]biquad{hp, hp}
		xover.fs = fs
	}
	const inFrame = 2 * Channels
	frames := len(in) / inFrame
	need := frames * 2 * hwOutChannels
	if cap(xover.out) < need {
		xover.out = make([]byte, need)
	}
	xover.out = xover.out[:need]
	for f := 0; f < frames; f++ {
		l := float64(int16(binary.LittleEndian.Uint16(in[f*inFrame:])))
		r := float64(int16(binary.LittleEndian.Uint16(in[f*inFrame+2:])))
		tl := xover.hpL[1].step(xover.hpL[0].step(l))
		tr := xover.hpR[1].step(xover.hpR[0].step(r))
		wv := xover.woof[1].step(xover.woof[0].step((l + r) * 0.5))
		o := f * 2 * hwOutChannels
		putS16(xover.out[o:], tl)
		putS16(xover.out[o+2:], tr)
		putS16(xover.out[o+4:], wv)
		putS16(xover.out[o+6:], wv)
	}
	return xover.out
}
