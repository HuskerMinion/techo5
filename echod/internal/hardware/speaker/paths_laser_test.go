//go:build dot && cannoli && brownie && laser

package speaker

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/lib/asp"
)

// The card is DLM, four slots at 96 kHz, with Fire OS's routes, and DL2 taken off the amplifiers.
func TestLaserPlaysThroughDLM(t *testing.T) {
	f := formatFor(OutputSpeaker)
	if f.rate != 96000 || f.chans() != 4 || PlaybackDevice != 0 {
		t.Errorf("rate %d, %d channels, device %d", f.rate, f.chans(), PlaybackDevice)
	}
	want := []kctl{
		{name: "O20 I22 Switch", level: 0}, {name: "O21 I23 Switch", level: 0},
		{name: "O04 I22 Switch", level: 1}, {name: "O05 I23 Switch", level: 1},
		{name: "O06 I24 Switch", level: 1}, {name: "O07 I25 Switch", level: 1},
		{name: "O04 I40 Switch", level: 0}, {name: "O05 I41 Switch", level: 0},
	}
	if !slices.EqualFunc(f.open, want, func(a, b kctl) bool { return a.name == b.name && a.level == b.level }) {
		t.Errorf("routes %v", f.open)
	}
	slots, plain := boardSplit()
	if !slices.Equal(slots, []int{0, 1, 2, -1}) || plain == nil || plain.Drivers() != 3 {
		t.Errorf("slots %v", slots)
	}
}

// The jack is plain stereo at 48 kHz, the most its codec takes, with the drivers' 96 kHz back end off.
func TestTheLaserJackPlaysPlainStereoAt48kHz(t *testing.T) {
	f := formatFor(OutputHeadphone)
	if f.rate != 48000 || f.chans() != Channels || f.bits != Bits {
		t.Errorf("rate %d, %d channels, %d bits", f.rate, f.chans(), f.bits)
	}
	if f.same(formatFor(OutputSpeaker)) {
		t.Error("the jack does not open the device again")
	}
	got := map[string]int32{}
	for _, c := range f.open {
		got[c.name] = c.level
	}
	for name, want := range map[string]int32{
		"O04 I22 Switch": 0, "O05 I23 Switch": 0, "O06 I24 Switch": 0, "O07 I25 Switch": 0,
		"O20 I22 Switch": 1, "O21 I23 Switch": 1,
	} {
		if v, ok := got[name]; !ok || v != want {
			t.Errorf("%s = %d (written %v), want %d", name, v, ok, want)
		}
	}
	for _, out := range []Output{OutputSpeaker, OutputHeadphone} {
		for _, r := range formatFor(out).open {
			for _, c := range initSequence {
				if c.name == r.name && c.level != r.level {
					t.Errorf("initSequence undoes %s, which is the %s format's", c.name, out)
				}
			}
		}
	}
}

// Fire OS's headphone path, the mute let go last; leaving it, the mute first. The speaker takes it down.
func TestTheLaserJackPathOrder(t *testing.T) {
	names := func(seq []kctl) (n []string) {
		for _, c := range seq {
			n = append(n, fmt.Sprintf("%s=%d", c.name, c.level))
		}
		return n
	}
	on := []string{"Line_InOut_Mute=1", "LineIn_Power_Enable=0", "LineOut_Gain_Enable=0", "LineOut_Enable=1", "LineOut_Direction_Select=1", "Line_InOut_Mute=0"}
	off := []string{"Line_InOut_Mute=1", "LineOut_Enable=0", "LineIn_Power_Enable=0"}
	if got := names(pathSequence[OutputHeadphone]); !slices.Equal(got, on) {
		t.Errorf("jack: %v", got)
	}
	if got := names(pathSequence[OutputSpeaker]); !slices.Equal(got, off) || !slices.Equal(names(headphoneOff), off) {
		t.Errorf("speaker: %v", got)
	}
}

func TestTheLaserDetectsTheJack(t *testing.T) {
	old := jackState
	t.Cleanup(func() { jackState = old })
	jackState = filepath.Join(t.TempDir(), "accdet_plugged")
	if DetectOutput() != OutputSpeaker {
		t.Error("no switch to read is not the speaker")
	}
	for in, want := range map[string]Output{"0\n": OutputSpeaker, "1\n": OutputHeadphone, "": OutputSpeaker} {
		if err := os.WriteFile(jackState, []byte(in), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := DetectOutput(); got != want {
			t.Errorf("%q: %s, want %s", in, got, want)
		}
	}
}

// The jack's curve is the same row through the audio policy's headset curve.
func TestTheLaserJackCurve(t *testing.T) {
	checkLaserCurve(t, laserJackCurve, [][2]float64{{1, -49.5}, {33, -33.5}, {66, -17}, {100, 0}})
}

// The curve is the board's music row through the audio policy's default speaker curve.
func TestTheLaserCurveIsItsOwnRow(t *testing.T) {
	checkLaserCurve(t, laserCurve, [][2]float64{{1, -58}, {20, -40}, {60, -17}, {100, 0}})
}

func checkLaserCurve(t *testing.T, curve [VolumeSteps + 1]float64, pts [][2]float64) {
	t.Helper()
	for s, idx := range builtinMusicRows["laser"] {
		want := float64(mute)
		if idx >= 1 {
			for k := 1; k < len(pts); k++ {
				if float64(idx) <= pts[k][0] {
					a, b := pts[k-1], pts[k]
					want = a[1] + (float64(idx)-a[0])*(b[1]-a[1])/(b[0]-a[0])
					break
				}
			}
		}
		if got := curve[s]; math.Abs(got-want) > 0.006 {
			t.Errorf("step %d (index %d): %g dB, want %.2f", s, idx, got, want)
		}
	}
}

// stereoTone is a period of a tone on both channels at level, as fill leaves it for the card.
func stereoTone(hz, level float64, at int) []byte {
	b := make([]byte, period*Channels*2)
	for j := range period {
		v := int16(level * full * math.Sin(2*math.Pi*hz*float64(at+j)/Rate))
		binary.LittleEndian.PutUint16(b[j*4:], uint16(v))
		binary.LittleEndian.PutUint16(b[j*4+2:], uint16(v))
	}
	return b
}

// slotRMS is each slot's level in dB of full scale, from the card's periods.
func slotRMS(periods [][]byte, channels int) []float64 {
	sum := make([]float64, channels)
	n := 0
	for _, p := range periods {
		for i := 0; i+2*channels <= len(p); i += 2 * channels {
			for c := range channels {
				v := float64(int16(binary.LittleEndian.Uint16(p[i+2*c:]))) / full
				sum[c] += v * v
			}
			n++
		}
	}
	out := make([]float64, channels)
	for c := range out {
		out[c] = 10 * math.Log10(sum[c]/float64(n)+1e-30)
	}
	return out
}

// Untuned, the crossover alone splits the band: bass to the woofer, treble to the tweeters, and the
// fourth slot silent.
func TestTheLaserUntunedSplitsTheBand(t *testing.T) {
	p := New()
	if p.split != nil {
		t.Skip("this machine has a tuning where the speaker looks")
	}
	for _, c := range []struct {
		hz          float64
		loud, quiet []int
	}{{100, []int{2}, []int{0, 1}}, {8000, []int{0, 1}, []int{2}}} {
		var out [][]byte
		for k := range 20 {
			out = append(out, p.spreadDrivers(stereoTone(c.hz, 0.1, k*period), 4, false, nil))
		}
		rms := slotRMS(out[10:], 4)
		for _, l := range c.loud {
			for _, q := range c.quiet {
				if rms[l]-rms[q] < 30 {
					t.Errorf("%g Hz: slot %d at %.1f dB, slot %d at %.1f", c.hz, l+1, rms[l], q+1, rms[q])
				}
			}
		}
		if rms[3] > -200 {
			t.Errorf("%g Hz: the fourth slot at %.1f dB", c.hz, rms[3])
		}
	}
}

// A tuning laid out as the Echo 4th gen's (testdata/laser-tuning, flat but for made-up crossovers and
// limiters, or the unit's own where ASP_LASER_DIR names a copy of its audio-algorithms): a period of music
// goes through it to the drivers, and the card gets the drivers rather than the crossover alone, also after
// the tuning is switched off and on again.
func TestTheLaserTunedPeriodReachesTheDrivers(t *testing.T) {
	dir := os.Getenv("ASP_LASER_DIR")
	if dir == "" {
		dir = filepath.Join("testdata", "laser-tuning")
	}
	tun, err := asp.LoadSet(dir, asp.Laser)
	if err != nil {
		t.Fatal(err)
	}
	p := New()
	p.attachTuning(tun)
	if p.split == nil || !p.hasTuning() || p.tuneDelay <= 0 {
		t.Fatalf("the tuning did not attach: split %v, delay %v", p.split != nil, p.tuneDelay)
	}
	p.on.Store(true)
	p.outNow.Store(OutputSpeaker)
	p.SetVolume(VolumeSteps / 2)
	buf := make([]byte, period*Channels*2)
	// play sends n periods of a tone on the given sides (0 left, 1 right) and returns what the card gets.
	play := func(hz float64, n int, sides []int, reset int) [][]byte {
		var out [][]byte
		for k := range n {
			if k == reset {
				p.SetASP(false)
				p.SetASP(true)
			}
			tone := stereoTone(hz, 0.3, k*period)
			samples := make([]int16, period*Channels)
			for i := range samples {
				if slices.Contains(sides, i%Channels) {
					samples[i] = int16(binary.LittleEndian.Uint16(tone[i*2:]))
				}
			}
			p.mu.Lock()
			p.pending = append(p.pending, samples...) // Play drops it without a device
			p.mu.Unlock()
			p.driven = false
			p.fill(buf)
			if !p.driven {
				t.Fatal("a tuned period did not go through the split")
			}
			out = append(out, p.spreadDrivers(buf, 4, true, nil))
		}
		return out
	}
	rms := slotRMS(play(100, 30, []int{0, 1}, 10)[15:], 4)
	if rms[2] < -40 || rms[2]-rms[0] < 20 || rms[2]-rms[1] < 20 {
		t.Errorf("100 Hz tuned: slots at %.1f dB", rms)
	}
	// Each side stays its own through the tuning: one side alone plays on its own tweeter only.
	for side := range 2 {
		rms = slotRMS(play(8000, 30, []int{side}, -1)[15:], 4)
		if rms[side] < -40 || rms[side]-rms[1-side] < 20 {
			t.Errorf("8 kHz on side %d alone, tuned: slots at %.1f dB", side+1, rms)
		}
	}
}

// The idle gate reaches both amplifiers, the tweeters' and the woofer's, for a sleep and for a wake, and
// one that fails does not keep the other from being written.
func TestTheLaserIdleGateMovesBothAmplifiers(t *testing.T) {
	type write struct {
		addr uint8
		play bool
	}
	var got []write
	var failing uint8
	was, wasGlob := ampSetAt, brownieMAX98396Glob
	ampSetAt = func(addr uint8, play bool) error {
		got = append(got, write{addr, play})
		if addr == failing {
			return errors.New("no answer")
		}
		return nil
	}
	brownieMAX98396Glob = filepath.Join(t.TempDir(), "none")
	t.Cleanup(func() { ampSetAt, brownieMAX98396Glob = was, wasGlob })
	if idleGate == nil || !idleGate.set(false) || !idleGate.set(true) {
		t.Fatal("the gate did not move the amplifiers")
	}
	if want := []write{{0x2c, false}, {0x2d, false}, {0x2c, true}, {0x2d, true}}; !slices.Equal(got, want) {
		t.Errorf("the gate wrote %v, want %v", got, want)
	}
	for _, failing = range []uint8{0x2c, 0x2d} {
		got = nil
		if idleGate.set(true) {
			t.Errorf("a wake with %#02x failing counted as made", failing)
		}
		if len(got) != 2 {
			t.Errorf("with %#02x failing the gate wrote %v", failing, got)
		}
	}
}

// Fire OS's line-in path, muted until the end, on the one front end O14 and O15 reach. The microphones'
// routes (O26 to O33) and the speaker's are not in it.
func TestTheLaserLineInPath(t *testing.T) {
	names := func(seq []kctl) (n []string) {
		for _, c := range seq {
			if c.value != "" {
				n = append(n, c.name+"="+c.value)
			} else {
				n = append(n, fmt.Sprintf("%s=%d", c.name, c.level))
			}
		}
		return n
	}
	b := boardLineIn
	if !HasLineIn || b.device != 5 {
		t.Errorf("line in %v, device %d", HasLineIn, b.device)
	}
	for what, tc := range map[string]struct {
		seq  []kctl
		want []string
	}{
		"mute": {b.mute, []string{"Line_InOut_Mute=1"}},
		"up": {b.up, []string{"LineOut_Enable=0", "LineOut_Direction_Select=0",
			"LineIn_Power_Enable=1", "UL3 Mux=Interconn", "O14 I60 Switch=1", "O15 I61 Switch=1",
			"Audio_PGA1_Setting=10dB", "Audio_PGA2_Setting=10dB"}},
		"unmute":  {b.unmute, []string{"Line_InOut_Mute=0"}},
		"quiet":   {b.quiet, []string{"Line_InOut_Mute=1", "LineIn_Power_Enable=0"}},
		"unroute": {b.unroute, []string{"O14 I60 Switch=0", "O15 I61 Switch=0"}},
	} {
		if got := names(tc.seq); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, want %v", what, got, tc.want)
		}
	}
}
