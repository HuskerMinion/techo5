package speaker

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/asp"
)

func withTopLimitStep(t *testing.T, step int) {
	t.Helper()
	was := topLimitStep
	topLimitStep = func() int { return step }
	t.Cleanup(func() { topLimitStep = was })
}

// syntheticRadarTuning builds an asp.Radar tuning in a temporary directory: flat 2048-tap FIRs,
// bypassed PEQ/UserEQ, a 4-band vendor MBCL with a -3 dBFS full-band limiter, and asp.Radar's
// +3 dB OutputTrim.
func syntheticRadarTuning(t *testing.T) *asp.Tuning {
	return syntheticRadarTuningWithGain(t, 0)
}

// syntheticRadarTuningWithGain is syntheticRadarTuning with MBCL inVol set to inVolDB dB, used to
// model asp.Radar's real passband lift (~+8.7 dB in EQ_100/MBCL) on mid-level inputs like call rings.
func syntheticRadarTuningWithGain(t *testing.T, inVolDB float64) *asp.Tuning {
	t.Helper()
	dir := t.TempDir()

	taps := make([]string, asp.Radar.Taps)
	for i := range taps {
		taps[i] = "0.0"
	}
	taps[0] = "1.0"
	firText := []byte(strings.Join(taps, ",\n"))
	for _, b := range asp.Radar.EQ {
		if err := os.WriteFile(filepath.Join(dir, b.Name), firText, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	peq := []byte(`{"Bypass": true, "Biquad Definitions": []}`)
	if err := os.WriteFile(filepath.Join(dir, asp.Radar.PEQ), peq, 0o600); err != nil {
		t.Fatal(err)
	}
	userEQ := []byte(`{"Bypass": true}`)
	if err := os.WriteFile(filepath.Join(dir, asp.Radar.UserEQ), userEQ, 0o600); err != nil {
		t.Fatal(err)
	}
	mbcl := []byte(fmt.Sprintf(`{
		"Bypass": false,
		"PreFilterBypass": true,
		"inVol": %g,
		"NumBands": 4,
		"FilterBank FC": [70, 500, 3000],
		"Bands Definition": [
			{"comp_ratio": 20, "comp_thresh": -50, "comp_gainMin": -40, "lim_thresh": -3, "lim_release": 200},
			{"comp_ratio": 1, "comp_thresh": 0, "comp_gainMin": -40, "lim_thresh": -3, "lim_release": 200},
			{"comp_ratio": 1, "comp_thresh": 0, "comp_gainMin": -40, "lim_thresh": -3, "lim_release": 200},
			{"comp_ratio": 1, "comp_thresh": 0, "comp_gainMin": -40, "lim_thresh": -3, "lim_release": 200}
		],
		"Full-band limiter": {"lim_thresh": -3, "lim_release": 200}
	}`, inVolDB))
	if err := os.WriteFile(filepath.Join(dir, asp.Radar.MBCL), mbcl, 0o600); err != nil {
		t.Fatal(err)
	}

	tun, err := asp.LoadSet(dir, asp.Radar)
	if err != nil {
		t.Fatalf("asp.LoadSet(Radar): %v", err)
	}
	return tun
}

// newTestRadarPlayer returns a Player wired to the internal speaker with a synthetic asp.Radar
// tuning and VolumeCurves.xml so step 30 drives pre=0 dB into the chain on every build tag.
func newTestRadarPlayer(t *testing.T, tuned bool) *Player {
	return newTestRadarPlayerWithGain(t, tuned, 0)
}

func newTestRadarPlayerWithGain(t *testing.T, tuned bool, inVolDB float64) *Player {
	t.Helper()
	withVolumeFiles(t, testVolumeFile(t, VolumeSteps+1))
	p := &Player{pb: toneCapPlayback{}, out: OutputSpeaker}
	p.outNow.Store(OutputSpeaker)
	p.SetResampling(config.ResampleSinc)
	p.on.Store(tuned)
	p.attachTuning(syntheticRadarTuningWithGain(t, inVolDB))
	return p
}

// periodsForMs returns the number of playback periods needed to cover at least ms milliseconds,
// regardless of the board build's period size (768, 960, or 1024).
func periodsForMs(ms int) int {
	frames := Rate * ms / 1000
	return (frames + period - 1) / period
}

// drainFilled pumps Player.fill until all queues are empty plus extraPeriods (to flush tuning
// look-ahead delay) and returns the rendered left-channel samples.
func drainFilled(p *Player, extraPeriods int) []int16 {
	buf := make([]byte, period*Channels*2)
	var out []int16
	for {
		p.mu.Lock()
		empty := len(p.pending) == 0 && len(p.bed) == 0 && len(p.under) == 0 && len(p.bell) == 0
		p.mu.Unlock()
		if empty {
			break
		}
		p.fill(buf)
		out = append(out, pcmLeft(buf)...)
	}
	for range extraPeriods {
		p.fill(buf)
		out = append(out, pcmLeft(buf)...)
	}
	return out
}

// firstLoudSample returns the index of the first sample exceeding threshold, or -1.
func firstLoudSample(samples []int16, threshold int) int {
	for i, s := range samples {
		if abs(int(s)) > threshold {
			return i
		}
	}
	return -1
}

// maxWindowRMS returns the largest RMS across sliding windows of win samples stepping by hop.
func maxWindowRMS(samples []int16, win, hop int) float64 {
	best := 0.0
	for off := 0; off+win <= len(samples); off += hop {
		if r := rmsS16(samples[off : off+win]); r > best {
			best = r
		}
	}
	return best
}

func writeSineWAV(t *testing.T, path string, ms int, freq, amp float64) {
	t.Helper()
	frames := Rate * ms / 1000
	var b bytes.Buffer
	b.WriteString("RIFF")
	_ = binary.Write(&b, binary.LittleEndian, uint32(36+frames*2))
	b.WriteString("WAVEfmt ")
	_ = binary.Write(&b, binary.LittleEndian, uint32(16))
	_ = binary.Write(&b, binary.LittleEndian, uint16(1))
	_ = binary.Write(&b, binary.LittleEndian, uint16(1))
	_ = binary.Write(&b, binary.LittleEndian, uint32(Rate))
	_ = binary.Write(&b, binary.LittleEndian, uint32(Rate*2))
	_ = binary.Write(&b, binary.LittleEndian, uint16(2))
	_ = binary.Write(&b, binary.LittleEndian, uint16(16))
	b.WriteString("data")
	_ = binary.Write(&b, binary.LittleEndian, uint32(frames*2))
	for i := range frames {
		s := clamp16(float32(amp * math.MaxInt16 * math.Sin(2*math.Pi*freq*float64(i)/Rate)))
		_ = binary.Write(&b, binary.LittleEndian, s)
	}
	if err := os.WriteFile(path, b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

// stereoSine generates frames of interleaved stereo S16_LE sine starting at sample offset start.
func stereoSine(start, frames int, freq, amp float64) []int16 {
	out := make([]int16, frames*Channels)
	for i := range frames {
		v := clamp16(float32(amp * math.MaxInt16 * math.Sin(2*math.Pi*freq*float64(start+i)/Rate)))
		out[i*Channels] = v
		out[i*Channels+1] = v
	}
	return out
}

// stereoCos generates frames of interleaved stereo S16_LE cosine starting at sample offset start.
func stereoCos(start, frames int, freq, amp float64) []int16 {
	out := make([]int16, frames*Channels)
	for i := range frames {
		v := clamp16(float32(amp * math.MaxInt16 * math.Cos(2*math.Pi*freq*float64(start+i)/Rate)))
		out[i*Channels] = v
		out[i*Channels+1] = v
	}
	return out
}

// pcmLeft unpacks the left channel from an interleaved stereo S16_LE buffer.
func pcmLeft(buf []byte) []int16 {
	n := len(buf) / (Channels * 2)
	out := make([]int16, n)
	for i := range n {
		out[i] = int16(binary.LittleEndian.Uint16(buf[i*4:]))
	}
	return out
}

// rmsS16 returns the normalized RMS of mono S16 samples relative to full (32768).
func rmsS16(samples []int16) float64 {
	var sum float64
	for _, s := range samples {
		f := float64(s) / full
		sum += f * f
	}
	return math.Sqrt(sum / float64(len(samples)))
}

// rmsFloat returns the RMS of normalized float32 samples.
func rmsFloat(samples []float32) float64 {
	var sum float64
	for _, s := range samples {
		f := float64(s)
		sum += f * f
	}
	return math.Sqrt(sum / float64(len(samples)))
}

// fillSteady feeds periods of a steady sine into p.pending and returns the final period's left
// channel once both the tuning chain and the sustained-output limiter have settled.
func fillSteady(p *Player, periodsCount int, freq, amp float64) []int16 {
	buf := make([]byte, period*Channels*2)
	var last []int16
	for k := range periodsCount {
		p.pending = stereoSine(k*period, period, freq, amp)
		p.fill(buf)
		last = pcmLeft(buf)
	}
	return last
}

type sineSource struct {
	freq float64
	amp  float64
}

func (s sineSource) Render(at uint64, out []int16) {
	frames := len(out) / Channels
	for i := range frames {
		v := clamp16(float32(s.amp * math.MaxInt16 * math.Sin(2*math.Pi*s.freq*float64(at+uint64(i))/Rate)))
		out[i*Channels] = v
		out[i*Channels+1] = v
	}
}

// Steady 0 dBFS input at steps 29 and 30 on radar is held to topLimitCeiling (-9 dBFS RMS) on
// both midband and low-frequency signals, across every output path and source lane, landing no
// louder than what step 28 produces without the limiter.
func TestTopLimiterSteadyZeroDBFSHeldToCeiling(t *testing.T) {
	settle := periodsForMs(500)
	measure := periodsForMs(100)
	const measureFrames = Rate / 10 // 4800 frames (100 ms): exact integer cycles of 100 Hz (10) and 880 Hz (88)

	// Direct check on processFloat and processS16Stereo at midband (880 Hz) and bass (100 Hz).
	// Measure over an exact 100 ms window so fractional-cycle truncation does not bias 100 Hz on
	// 768-sample (1.6-cycle) or 1024-sample (2.13-cycle) builds.
	for _, freq := range []float64{100, 880} {
		var lf topLimiter
		blk := make([]float32, period)
		gotF := make([]float32, 0, measure*period)
		for k := range settle + measure {
			for i := range blk {
				blk[i] = float32(math.Sin(2 * math.Pi * freq * float64(k*period+i) / Rate))
			}
			lf.processFloat(blk, true)
			if k >= settle {
				gotF = append(gotF, blk...)
			}
		}
		if got := rmsFloat(gotF[:measureFrames]); math.Abs(got-topLimitCeiling) > topLimitCeiling*0.03 {
			t.Errorf("processFloat %g Hz: settled RMS = %.4f, want %.4f (±3%%)", freq, got, topLimitCeiling)
		}

		var ls topLimiter
		buf := make([]byte, period*Channels*2)
		gotS := make([]int16, 0, measure*period)
		for k := range settle + measure {
			for i := range period {
				v := clamp16(float32(math.MaxInt16 * math.Sin(2*math.Pi*freq*float64(k*period+i)/Rate)))
				binary.LittleEndian.PutUint16(buf[i*4:], uint16(v))
				binary.LittleEndian.PutUint16(buf[i*4+2:], uint16(v))
			}
			ls.processS16Stereo(buf, true)
			if k >= settle {
				gotS = append(gotS, pcmLeft(buf)...)
			}
		}
		if got := rmsS16(gotS[:measureFrames]); math.Abs(got-topLimitCeiling) > topLimitCeiling*0.03 {
			t.Errorf("processS16Stereo %g Hz: settled RMS = %.4f, want %.4f (±3%%)", freq, got, topLimitCeiling)
		}
	}

	// End-to-end through Player.fill with asp.Radar (FIR + MBCL -3 dBFS + +3 dB OutputTrim).
	withTopLimitStep(t, radarTopLimitStep)

	p28 := newTestRadarPlayer(t, true)
	p28.SetVolume(28)
	rms28 := rmsS16(fillSteady(p28, settle, 880, 1.0))

	for _, step := range []int{29, 30} {
		p := newTestRadarPlayer(t, true)
		p.SetVolume(step)
		got := rmsS16(fillSteady(p, settle, 880, 1.0))
		if math.Abs(got-topLimitCeiling) > topLimitCeiling*0.04 {
			t.Errorf("tuned step %d: settled RMS = %.4f, want %.4f (±4%%)", step, got, topLimitCeiling)
		}
		if got > rms28 {
			t.Errorf("tuned step %d: settled RMS %.4f exceeded step 28 RMS %.4f", step, got, rms28)
		}
	}

	// Every source lane at step 30 (bed music, Source.Render, bell raising step over quiet media,
	// and call underlay) must be held to the same ceiling.
	checkLane := func(name string, run func(p *Player, buf []byte, k int)) {
		t.Helper()
		p := newTestRadarPlayer(t, true)
		p.SetVolume(30)
		buf := make([]byte, period*Channels*2)
		var last []int16
		for k := range settle {
			run(p, buf, k)
			last = pcmLeft(buf)
		}
		if got := rmsS16(last); math.Abs(got-topLimitCeiling) > topLimitCeiling*0.04 {
			t.Errorf("lane %s at step 30: settled RMS = %.4f, want %.4f (±4%%)", name, got, topLimitCeiling)
		}
	}
	checkLane("bed", func(p *Player, buf []byte, k int) {
		p.bed = stereoSine(k*period, period, 880, 1.0)
		p.fill(buf)
	})
	checkLane("source", func(p *Player, buf []byte, k int) {
		p.Attach(sineSource{freq: 880, amp: 1.0})
		p.written.Store(uint64(k * period))
		p.fill(buf)
	})
	checkLane("under", func(p *Player, buf []byte, k int) {
		p.under = stereoSine(k*period, period, 880, 1.0)
		p.fill(buf)
	})
	checkLane("bell_over_quiet_media", func(p *Player, buf []byte, k int) {
		p.SetVolume(15)
		p.bellStep.Store(30)
		p.ringing.Store(true)
		p.bell = stereoSine(k*period, period, 880, 1.0)
		p.fill(buf)
	})
}

// The limiter engages only on radar's internal speaker at steps 29 and 30; steps 28 and below,
// other boards, headphones, and Bluetooth sinks are completely untouched.
func TestTopLimiterEngagedOnlyAtSteps29And30OnRadar(t *testing.T) {
	const settlePeriods = 25

	// Below step 29 on radar: bit-for-bit identical to no limiter at all.
	for _, step := range []int{15, 25, 27, 28} {
		withTopLimitStep(t, radarTopLimitStep)
		pRadar := newTestRadarPlayer(t, true)
		pRadar.SetVolume(step)
		gotRadar := fillSteady(pRadar, settlePeriods, 880, 1.0)
		if !pRadar.topLim.idle() {
			t.Errorf("radar step %d: topLim did not stay idle (env=%g cut=%g)", step, pRadar.topLim.env, pRadar.topLim.cut)
		}

		withTopLimitStep(t, 0)
		pOther := newTestRadarPlayer(t, true)
		pOther.SetVolume(step)
		gotOther := fillSteady(pOther, settlePeriods, 880, 1.0)

		for i := range gotRadar {
			if gotRadar[i] != gotOther[i] {
				t.Fatalf("step %d sample %d: radar %d != other %d", step, i, gotRadar[i], gotOther[i])
			}
		}
	}

	// Other boards (topLimitStep == 0) at steps 29 and 30: unlimited and idle.
	withTopLimitStep(t, 0)
	for _, step := range []int{29, 30} {
		p := newTestRadarPlayer(t, true)
		p.SetVolume(step)
		got := rmsS16(fillSteady(p, settlePeriods, 880, 1.0))
		if !p.topLim.idle() {
			t.Errorf("other board step %d: topLim was not idle", step)
		}
		if got < topLimitCeiling*1.5 {
			t.Errorf("other board step %d: RMS = %.4f, expected unlimited well above %.4f", step, got, topLimitCeiling)
		}
	}

	// Headphones and Bluetooth sink on radar at step 30: never limited.
	withTopLimitStep(t, radarTopLimitStep)
	pHP := newTestRadarPlayer(t, true)
	pHP.out = OutputHeadphone
	pHP.outNow.Store(OutputHeadphone)
	pHP.SetVolume(30)
	_ = fillSteady(pHP, settlePeriods, 880, 1.0)
	if !pHP.topLim.idle() {
		t.Error("radar headphones at step 30 engaged the speaker limiter")
	}

	pBT := newTestRadarPlayer(t, true)
	pBT.sink.Store(&sinkState{})
	pBT.SetVolume(30)
	_ = fillSteady(pBT, settlePeriods, 880, 1.0)
	if !pBT.topLim.idle() {
		t.Error("radar Bluetooth sink at step 30 engaged the speaker limiter")
	}
}

// Quiet content below the RMS ceiling and short full-scale transients pass through untouched,
// keeping speech clarity and musical dynamics intact.
func TestTopLimiterLeavesTransientsAndQuietContentUnchanged(t *testing.T) {
	const settlePeriods = 25

	// Quiet steady sine at step 30 on radar: bit-for-bit identical to unlimited.
	withTopLimitStep(t, radarTopLimitStep)
	pQuiet := newTestRadarPlayer(t, true)
	pQuiet.SetVolume(30)
	gotQuiet := fillSteady(pQuiet, settlePeriods, 880, 0.15)

	withTopLimitStep(t, 0)
	pRef := newTestRadarPlayer(t, true)
	pRef.SetVolume(30)
	wantQuiet := fillSteady(pRef, settlePeriods, 880, 0.15)
	for i := range gotQuiet {
		if gotQuiet[i] != wantQuiet[i] {
			t.Fatalf("quiet content sample %d: got %d, want %d unchanged", i, gotQuiet[i], wantQuiet[i])
		}
	}

	// Short full-scale 0 dBFS transient (4 ms sine burst = 192 samples) from silence: completely
	// unchanged by both processFloat and processS16Stereo.
	const burst = 4 * Rate / 1000
	var lf topLimiter
	xf := make([]float32, period)
	wantF := make([]float32, period)
	for i := range burst {
		v := float32(math.Sin(2 * math.Pi * 1000 * float64(i) / Rate))
		xf[i], wantF[i] = v, v
	}
	lf.processFloat(xf, true)
	for i := range xf {
		if xf[i] != wantF[i] {
			t.Fatalf("float transient sample %d: got %g, want %g unchanged", i, xf[i], wantF[i])
		}
	}

	var ls topLimiter
	xs := make([]byte, period*Channels*2)
	wantS := make([]byte, len(xs))
	for i := range burst {
		v := clamp16(float32(math.MaxInt16 * math.Sin(2*math.Pi*1000*float64(i)/Rate)))
		binary.LittleEndian.PutUint16(xs[i*4:], uint16(v))
		binary.LittleEndian.PutUint16(xs[i*4+2:], uint16(v))
	}
	copy(wantS, xs)
	ls.processS16Stereo(xs, true)
	for i := range xs {
		if xs[i] != wantS[i] {
			t.Fatalf("s16 transient byte %d: got %d, want %d unchanged", i, xs[i], wantS[i])
		}
	}

	// Short full-scale 2 ms transient sitting on top of -14 dBFS RMS background stays untouched.
	var lb topLimiter
	const bgAmp = 0.28 // -11 dBFS peak, -14 dBFS RMS
	bg := make([]float32, period)
	for k := range 15 {
		for i := range bg {
			bg[i] = float32(bgAmp * math.Sin(2*math.Pi*500*float64(k*period+i)/Rate))
		}
		lb.processFloat(bg, true)
	}
	const hit = 2 * Rate / 1000
	origHit := make([]float32, hit)
	for i := range bg {
		bg[i] = float32(bgAmp * math.Sin(2*math.Pi*500*float64(i)/Rate))
	}
	for i := range hit {
		v := float32(math.Sin(2 * math.Pi * 1000 * float64(i) / Rate))
		bg[i], origHit[i] = v, v
	}
	lb.processFloat(bg, true)
	for i := range hit {
		if bg[i] != origHit[i] {
			t.Fatalf("transient over background sample %d: got %g, want %g unchanged", i, bg[i], origHit[i])
		}
	}

	// Short 3 ms full-scale burst through the full tuned Player.fill chain at step 30: unchanged.
	runBurst := func(limitStep int) []int16 {
		withTopLimitStep(t, limitStep)
		p := newTestRadarPlayer(t, true)
		p.SetVolume(30)
		buf := make([]byte, period*Channels*2)
		var out []int16
		p.pending = stereoSine(0, 3*Rate/1000, 1000, 1.0)
		for range 4 {
			p.fill(buf)
			out = append(out, pcmLeft(buf)...)
		}
		return out
	}
	gotBurst := runBurst(radarTopLimitStep)
	wantBurst := runBurst(0)
	if peak := tonePeak(gotBurst); peak < 25000 {
		t.Fatalf("3 ms burst peaked at %d, expected near full scale", peak)
	}
	for i := range gotBurst {
		if gotBurst[i] != wantBurst[i] {
			t.Fatalf("tuned 3 ms burst sample %d: got %d, want %d unchanged", i, gotBurst[i], wantBurst[i])
		}
	}
}

// Switching across the step 28/29 boundary (engaging, disengaging, and toggling mid-release) must
// never produce a step discontinuity or click, and disengaging releases cleanly back to idle.
func TestTopLimiterSwitchesCleanlyWithoutDiscontinuity(t *testing.T) {
	// 750 Hz (Rate/64) cosine peaks at +1.0 on sample 0 of every period on all builds (period is
	// 768, 960, or 1024 — all multiples of 64), so an abrupt gain jump at a period boundary would
	// create a ~0.5 FS (~16000 int16) cliff.
	const freq = float64(Rate) / 64
	naturalMax := 2 * math.Sin(math.Pi/64) // ~0.09814 per sample

	// Direct float check: off -> on -> off -> on -> off.
	var lim topLimiter
	var prev float32
	hasPrev := false
	sampleIdx := 0
	runPhase := func(name string, active bool, periodsCount int) {
		t.Helper()
		blk := make([]float32, period)
		for range periodsCount {
			for i := range blk {
				blk[i] = float32(math.Cos(2 * math.Pi * freq * float64(sampleIdx+i) / Rate))
			}
			sampleIdx += period
			lim.processFloat(blk, active)
			for i, v := range blk {
				if hasPrev {
					if diff := math.Abs(float64(v - prev)); diff > naturalMax*1.2 {
						t.Fatalf("%s sample %d: delta %.5f exceeds smooth bound %.5f (click/discontinuity)",
							name, i, diff, naturalMax*1.2)
					}
				}
				prev, hasPrev = v, true
			}
		}
	}
	runPhase("step28_before", false, 5)
	runPhase("engage_29", true, periodsForMs(500))
	runPhase("disengage_28_partial", false, 3)
	runPhase("reengage_30", true, periodsForMs(400))
	runPhase("disengage_28_full", false, periodsForMs(3000))
	if !lim.idle() {
		t.Errorf("limiter did not return to idle after release (env=%g cut=%g)", lim.env, lim.cut)
	}

	// End-to-end through tuned Player.fill: 28 -> 29 -> 30 -> 28 (full release).
	withTopLimitStep(t, radarTopLimitStep)
	p := newTestRadarPlayer(t, true)
	buf := make([]byte, period*Channels*2)
	maxDeltaAllowed := int(math.Ceil(naturalMax * full * 1.4)) // ~4500 vs ~16000 for a click

	var prevS int16
	hasPrevS := false
	offset := 0
	// Warm up the tuning chain at step 28 so the initial 0 -> cos(0)=+1 step edge clears
	// vendorMBCL's ~1000-sample look-ahead delay before continuity checks start.
	p.SetVolume(28)
	for range periodsForMs(200) {
		p.pending = stereoCos(offset, period, freq, 1.0)
		offset += period
		p.fill(buf)
		warm := pcmLeft(buf)
		prevS, hasPrevS = warm[len(warm)-1], true
	}

	runSteps := func(label string, step, periodsCount int) []int16 {
		t.Helper()
		p.SetVolume(step)
		var last []int16
		for range periodsCount {
			p.pending = stereoCos(offset, period, freq, 1.0)
			offset += period
			p.fill(buf)
			last = pcmLeft(buf)
			for i, s := range last {
				if hasPrevS {
					if d := abs(int(s) - int(prevS)); d > maxDeltaAllowed {
						t.Fatalf("%s (step %d) sample %d: delta %d exceeds %d (click/discontinuity)",
							label, step, i, d, maxDeltaAllowed)
					}
				}
				prevS, hasPrevS = s, true
			}
		}
		return last
	}

	before28 := runSteps("steady_28", 28, periodsForMs(200))
	at29 := runSteps("switch_28_to_29", 29, periodsForMs(500))
	at30 := runSteps("switch_29_to_30", 30, periodsForMs(400))
	after28 := runSteps("switch_30_to_28", 28, periodsForMs(3000))

	if rms := rmsS16(at29); math.Abs(rms-topLimitCeiling) > topLimitCeiling*0.04 {
		t.Errorf("step 29 settled RMS = %.4f, want %.4f", rms, topLimitCeiling)
	}
	if rms := rmsS16(at30); math.Abs(rms-topLimitCeiling) > topLimitCeiling*0.04 {
		t.Errorf("step 30 settled RMS = %.4f, want %.4f", rms, topLimitCeiling)
	}
	if !p.topLim.idle() {
		t.Errorf("after returning to step 28, topLim did not settle to idle (env=%g cut=%g)", p.topLim.env, p.topLim.cut)
	}
	if got, want := rmsS16(after28), rmsS16(before28); math.Abs(got-want) > 0.01 {
		t.Errorf("after returning to step 28, RMS = %.4f, want %.4f as before limiting", got, want)
	}
}

// The limiter allocates nothing per period on either path, keeping GC pressure off radar's write
// loop.
func TestTopLimiterZeroAllocs(t *testing.T) {
	var lf topLimiter
	xf := make([]float32, period)
	for i := range xf {
		xf[i] = 0.8
	}
	if n := testing.AllocsPerRun(20, func() { lf.processFloat(xf, true) }); n != 0 {
		t.Errorf("processFloat allocated %g times per period", n)
	}

	var ls topLimiter
	buf := make([]byte, period*Channels*2)
	for i := range period {
		binary.LittleEndian.PutUint16(buf[i*4:], uint16(26000))
		binary.LittleEndian.PutUint16(buf[i*4+2:], uint16(26000))
	}
	if n := testing.AllocsPerRun(20, func() { ls.processS16Stereo(buf, true) }); n != 0 {
		t.Errorf("processS16Stereo allocated %g times per period", n)
	}
}

// Sources that never pass through tone()'s radarTonePeak cap — call rings played by PlayVoice, an
// owner's raw ClipIntercomRing.OwnSamples played by Play, the diagnostics VoiceSweep played by
// PlayVoice, and overlapping capped tones summing in Overlay/Bell — all pass through Player.fill
// and are held to topLimitCeiling at steps 29 and 30 on radar while staying unlimited on other
// boards.
func TestTopLimiterHoldsUncappedSourcesAtSteps29And30(t *testing.T) {
	const (
		winFrames    = Rate / 10  // 100 ms RMS measurement window
		hopFrames    = Rate / 100 // 10 ms hop
		settleFrames = 150 * Rate / 1000
	)
	capLimit := int(math.Round(radarTonePeak * math.MaxInt16))
	extra := periodsForMs(50)

	settledPeakRMS := func(t *testing.T, out []int16) float64 {
		t.Helper()
		start := firstLoudSample(out, 100)
		if start < 0 || start+settleFrames+winFrames > len(out) {
			t.Fatalf("rendered output too short after audio onset (len=%d, start=%d)", len(out), start)
		}
		return maxWindowRMS(out[start+settleFrames:], winFrames, hopFrames)
	}

	// 1. Call ring: 2 s steady 16 kHz ring at 9000/32767 (0.27 FS) played via PlayVoice under
	// RoleCall (matching feature/phone/call.go ringCycles playing bellRing/chimeRing).
	t.Run("call_ring", func(t *testing.T) {
		const ringFrames = 2 * VoiceRate
		ring := make([]int16, ringFrames)
		for i := range ring {
			tm := float64(i) / VoiceRate
			env := math.Min(1, math.Min(float64(i), float64(ringFrames-i))/float64(VoiceRate/100))
			v := 0.5*math.Sin(2*math.Pi*660*tm) + 0.5*math.Sin(2*math.Pi*880*tm)
			ring[i] = int16(9000 * env * v)
		}

		withTonePeakCap(t, radarTonePeak)

		run := func(limitStep, mediaStep, callOff int) (queuedPeak int, peakRMS float64, idle bool) {
			withTopLimitStep(t, limitStep)
			// 10 dB MBCL input gain models asp.Radar's real passband lift (~+8.7 dB in EQ_100/MBCL
			// plus midband boost) so a 0.27 FS call ring exceeds topLimitCeiling before limiting.
			p := newTestRadarPlayerWithGain(t, true, 10)
			p.SetVolume(mediaStep)
			p.SetLaneOffsets(0, callOff)
			p.SetRole(RoleCall)
			p.PlayVoice(ring)
			p.mu.Lock()
			queuedPeak = tonePeak(p.pending)
			p.mu.Unlock()
			out := drainFilled(p, extra)
			return queuedPeak, settledPeakRMS(t, out), p.topLim.idle()
		}

		cases := []struct {
			name      string
			mediaStep int
			callOff   int
		}{
			{"step_29", 29, 0},
			{"step_30", 30, 0},
			{"call_offset_to_30_over_media_20", 20, 10},
		}
		for _, tc := range cases {
			qPeak, unlim, unlimIdle := run(0, tc.mediaStep, tc.callOff)
			if qPeak <= capLimit {
				t.Fatalf("%s: PlayVoice call ring peaked at %d, expected uncapped above %d", tc.name, qPeak, capLimit)
			}
			if !unlimIdle {
				t.Errorf("%s: non-radar player engaged topLim", tc.name)
			}
			if unlim < topLimitCeiling*1.15 {
				t.Fatalf("%s: unlimited call ring RMS = %.4f, expected above %.4f", tc.name, unlim, topLimitCeiling*1.15)
			}

			_, lim, _ := run(radarTopLimitStep, tc.mediaStep, tc.callOff)
			if lim > topLimitCeiling*1.05 {
				t.Errorf("%s: radar call ring RMS = %.4f, want <= %.4f", tc.name, lim, topLimitCeiling*1.05)
			}
			if lim < topLimitCeiling*0.90 {
				t.Errorf("%s: radar call ring RMS = %.4f, over-attenuated below %.4f", tc.name, lim, topLimitCeiling*0.90)
			}
		}
	})

	// 2. Owner's own ring: raw full-scale ClipIntercomRing.OwnSamples() played through Play under
	// RoleCall (matching feature/phone/call.go ownRing / ringCyclesCustom).
	t.Run("own_ring_full_scale", func(t *testing.T) {
		dir := ownSounds(t)
		writeSineWAV(t, filepath.Join(dir, "intercom_ring.wav"), 1000, 880, 1.0)

		withTonePeakCap(t, radarTonePeak)
		mono := ClipIntercomRing.OwnSamples()
		if len(mono) == 0 {
			t.Fatal("ClipIntercomRing.OwnSamples returned empty")
		}
		if peak := tonePeak(mono); peak < 30000 {
			t.Fatalf("OwnSamples peaked at %d, expected near full scale uncapped", peak)
		}
		custom := make([]int16, len(mono)*Channels)
		for i, s := range mono {
			custom[i*Channels] = s
			custom[i*Channels+1] = s
		}

		run := func(limitStep, mediaStep, callOff int) (peakRMS float64, idle bool) {
			withTopLimitStep(t, limitStep)
			p := newTestRadarPlayer(t, true)
			p.SetVolume(mediaStep)
			p.SetLaneOffsets(0, callOff)
			p.SetRole(RoleCall)
			p.Play(custom)
			out := drainFilled(p, extra)
			return settledPeakRMS(t, out), p.topLim.idle()
		}

		cases := []struct {
			name      string
			mediaStep int
			callOff   int
		}{
			{"step_29", 29, 0},
			{"step_30", 30, 0},
			{"call_offset_to_30_over_media_15", 15, 15},
		}
		for _, tc := range cases {
			unlim, unlimIdle := run(0, tc.mediaStep, tc.callOff)
			if !unlimIdle {
				t.Errorf("%s: non-radar player engaged topLim", tc.name)
			}
			if unlim < topLimitCeiling*1.5 {
				t.Fatalf("%s: unlimited own ring RMS = %.4f, expected well above %.4f", tc.name, unlim, topLimitCeiling*1.5)
			}

			lim, _ := run(radarTopLimitStep, tc.mediaStep, tc.callOff)
			if lim > topLimitCeiling*1.05 {
				t.Errorf("%s: radar own ring RMS = %.4f, want <= %.4f", tc.name, lim, topLimitCeiling*1.05)
			}
			if lim < topLimitCeiling*0.94 {
				t.Errorf("%s: radar own ring RMS = %.4f, over-attenuated below %.4f", tc.name, lim, topLimitCeiling*0.94)
			}
		}
	})

	// 3. Diagnostics 'Test playback': VoiceSweep() (0.5 FS, 300-7000 Hz) played via PlayVoice
	// (matching feature/diag/diag.go playback).
	t.Run("diagnostics_voice_sweep", func(t *testing.T) {
		sweep := VoiceSweep()
		withTonePeakCap(t, radarTonePeak)

		run := func(limitStep, step int, inVolDB float64) (queuedPeak int, peakRMS float64, idle bool) {
			withTopLimitStep(t, limitStep)
			p := newTestRadarPlayerWithGain(t, true, inVolDB)
			p.SetVolume(step)
			p.PlayVoice(sweep)
			p.mu.Lock()
			queuedPeak = tonePeak(p.pending)
			p.mu.Unlock()
			out := drainFilled(p, extra)
			return queuedPeak, settledPeakRMS(t, out), p.topLim.idle()
		}

		cases := []struct {
			name    string
			step    int
			inVolDB float64
		}{
			{"step_30_flat_fir", 30, 0},
			{"step_29_radar_lift", 29, 6},
		}
		for _, tc := range cases {
			qPeak, unlim, unlimIdle := run(0, tc.step, tc.inVolDB)
			if qPeak <= capLimit {
				t.Fatalf("%s: PlayVoice(VoiceSweep) peaked at %d, expected uncapped above %d", tc.name, qPeak, capLimit)
			}
			if !unlimIdle {
				t.Errorf("%s: non-radar player engaged topLim", tc.name)
			}
			if unlim < topLimitCeiling*1.2 {
				t.Fatalf("%s: unlimited VoiceSweep RMS = %.4f, expected above %.4f", tc.name, unlim, topLimitCeiling*1.2)
			}

			_, lim, _ := run(radarTopLimitStep, tc.step, tc.inVolDB)
			if lim > topLimitCeiling*1.05 {
				t.Errorf("%s: radar VoiceSweep RMS = %.4f, want <= %.4f", tc.name, lim, topLimitCeiling*1.05)
			}
			if lim < topLimitCeiling*0.92 {
				t.Errorf("%s: radar VoiceSweep RMS = %.4f, over-attenuated below %.4f", tc.name, lim, topLimitCeiling*0.92)
			}
		}
	})

	// 4. Overlapping capped tones summing in Overlay (rapid Vol+ taps 28->30) and across the
	// Overlay/Bell mix.
	t.Run("overlapped_tones_overlay_and_bell", func(t *testing.T) {
		withTonePeakCap(t, radarTonePeak)
		if single := tonePeak(tone(ToneVolume[0], toneLevel)); single == 0 || single > capLimit {
			t.Fatalf("single capped ToneVolume peaked at %d, want within (0, %d]", single, capLimit)
		}

		// Rapid Vol+ taps stepping 28 -> 29 -> 30 -> 30 sum four capped 0.15 FS ToneVolume notes
		// in Overlay to 0.60 FS. Even within an 80 ms burst, topLim pulls the tail down to the ceiling.
		runRapidVol := func(limitStep int) (queuedPeak int, tailRMS float64, idle bool) {
			withTopLimitStep(t, limitStep)
			p := newTestRadarPlayer(t, true)
			p.SetVolume(28)
			p.Chime(toneLevel, ToneVolume...)
			p.SetVolume(29)
			p.Chime(toneLevel, ToneVolume...)
			p.SetVolume(30)
			p.Chime(toneLevel, ToneVolume...)
			p.Chime(toneLevel, ToneVolume...)
			p.mu.Lock()
			queuedPeak = tonePeak(p.pending)
			p.mu.Unlock()
			out := drainFilled(p, extra)
			start := firstLoudSample(out, 100)
			lo, hi := start+55*Rate/1000, start+72*Rate/1000
			if start < 0 || hi > len(out) {
				t.Fatalf("rapid Vol+ output too short (len=%d, start=%d)", len(out), start)
			}
			return queuedPeak, rmsS16(out[lo:hi]), p.topLim.idle()
		}

		qPeak, unlimVol, unlimIdle := runRapidVol(0)
		if qPeak <= 3*capLimit {
			t.Fatalf("overlapped ToneVolume peaked at %d, expected > %d from Overlay sum", qPeak, 3*capLimit)
		}
		if !unlimIdle {
			t.Error("non-radar rapid Vol+ engaged topLim")
		}
		if unlimVol < topLimitCeiling*1.5 {
			t.Fatalf("unlimited rapid Vol+ tail RMS = %.4f, expected well above %.4f", unlimVol, topLimitCeiling*1.5)
		}
		_, limVol, _ := runRapidVol(radarTopLimitStep)
		if limVol > topLimitCeiling*1.08 {
			t.Errorf("radar rapid Vol+ tail RMS = %.4f, want <= %.4f", limVol, topLimitCeiling*1.08)
		}
		if limVol < topLimitCeiling*0.92 {
			t.Errorf("radar rapid Vol+ tail RMS = %.4f, over-attenuated below %.4f", limVol, topLimitCeiling*0.92)
		}

		// Sustained overlap across Overlay and Bell: individually capped 0.15 FS notes summed in
		// Overlay + Bell (and in Bell alone at step 30 over quiet media) are held to topLimitCeiling.
		longNote := Note{Freq: 880, Ms: 400}
		runMix := func(limitStep, mediaStep int, bellOnly bool) (peakRMS float64, idle bool) {
			withTopLimitStep(t, limitStep)
			p := newTestRadarPlayer(t, true)
			p.SetVolume(mediaStep)
			if bellOnly {
				for range 4 {
					p.Bell(30, 0.6, longNote)
				}
			} else {
				p.Chime(toneLevel, longNote)
				p.Chime(toneLevel, longNote)
				p.Bell(mediaStep, 0.6, longNote)
				p.Bell(mediaStep, 0.6, longNote)
			}
			out := drainFilled(p, extra)
			return settledPeakRMS(t, out), p.topLim.idle()
		}

		mixCases := []struct {
			name      string
			mediaStep int
			bellOnly  bool
		}{
			{"overlay_plus_bell_step_29", 29, false},
			{"overlay_plus_bell_step_30", 30, false},
			{"overlapped_bell_30_over_media_15", 15, true},
		}
		for _, tc := range mixCases {
			unlim, unlimIdle := runMix(0, tc.mediaStep, tc.bellOnly)
			if !unlimIdle {
				t.Errorf("%s: non-radar mix engaged topLim", tc.name)
			}
			if unlim < topLimitCeiling*1.25 {
				t.Fatalf("%s: unlimited overlapped tones RMS = %.4f, expected above %.4f", tc.name, unlim, topLimitCeiling*1.25)
			}

			lim, _ := runMix(radarTopLimitStep, tc.mediaStep, tc.bellOnly)
			if lim > topLimitCeiling*1.05 {
				t.Errorf("%s: radar overlapped tones RMS = %.4f, want <= %.4f", tc.name, lim, topLimitCeiling*1.05)
			}
			if lim < topLimitCeiling*0.94 {
				t.Errorf("%s: radar overlapped tones RMS = %.4f, over-attenuated below %.4f", tc.name, lim, topLimitCeiling*0.94)
			}
		}
	})
}
