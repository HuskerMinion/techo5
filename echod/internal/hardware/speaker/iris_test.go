//go:build dot && iris

package speaker

import (
	"encoding/binary"
	"math"
	"slices"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/lib/asp"
)

// irisGain is what the EQ does to a tone at hz, in dB.
func irisGain(hz float64) float64 {
	const n = Rate // a second
	const level = 8000
	buf := make([]byte, n*4)
	for i := range n {
		v := uint16(int16(level * math.Sin(2*math.Pi*hz*float64(i)/Rate)))
		binary.LittleEndian.PutUint16(buf[i*4:], v)
		binary.LittleEndian.PutUint16(buf[i*4+2:], v)
	}
	newIrisEQ().processS16(buf)
	var sum float64
	for i := n / 2; i < n; i++ { // past the filters' start
		v := float64(int16(binary.LittleEndian.Uint16(buf[i*4:])))
		sum += v * v
	}
	return 20 * math.Log10(math.Sqrt(sum/(n/2))/(level/math.Sqrt2))
}

// The EQ never lifts anything over full scale, and takes the speaker's resonance at 2 kHz well down.
func TestIrisEQ(t *testing.T) {
	kHz := irisGain(1000)
	for _, hz := range []float64{100, 300, 450, 1000, 2000, 2800, 4200, 6000, 12000} {
		if g := irisGain(hz); g > 0 {
			t.Errorf("%v Hz is lifted by %.1f dB", hz, g)
		}
	}
	if notch := irisGain(2000); notch > kHz-10 {
		t.Errorf("2 kHz is at %.1f dB, want it 10 dB or more under 1 kHz's %.1f", notch, kHz)
	}
}

// Bass and Treble reach the speaker, and full scale with both up still comes out of the EQ under full scale.
func TestIrisTone(t *testing.T) {
	level := func(hz, amp float64, tone asp.Tone) (rms float64, peak int) {
		p := plainPlayer(OutputSpeaker, ToneWithoutTuning)
		p.SetTone(tone)
		p.volume.Store(math.Float32bits(1))
		eq, buf := newIrisEQ(), make([]byte, period*Channels*2)
		var sum float64
		for n := range 40 {
			pcm := make([]int16, period*Channels)
			for i := range period {
				v := int16(amp * math.Sin(2*math.Pi*hz*float64(n*period+i)/Rate))
				pcm[2*i], pcm[2*i+1] = v, v
			}
			p.pending = pcm
			p.fill(buf)
			eq.processS16(buf)
			peak = max(peak, peakS16(buf))
			if n < 20 { // the filters' start, and the fade to the tone
				continue
			}
			for i := range period {
				v := float64(int16(binary.LittleEndian.Uint16(buf[i*4:])))
				sum += v * v
			}
		}
		return 10 * math.Log10(sum), peak
	}
	for _, c := range []struct {
		hz       float64
		up, down asp.Tone
	}{{80, asp.Tone{Bass: 6}, asp.Tone{Bass: -6}}, {12000, asp.Tone{Treble: 6}, asp.Tone{Treble: -6}}} {
		flat, _ := level(c.hz, 3000, asp.Tone{})
		up, _ := level(c.hz, 3000, c.up)
		down, _ := level(c.hz, 3000, c.down)
		if up < flat+3 || down > flat-3 {
			t.Errorf("%v Hz: %.1f dB up and %.1f dB down, want 3 or more each way", c.hz, up-flat, down-flat)
		}
		if _, peak := level(c.hz, 32767, asp.Tone{Bass: 6, Treble: 6}); peak >= 32767 {
			t.Errorf("%v Hz at full scale reaches %d", c.hz, peak)
		}
	}
}

func TestIrisEQKeepsSilence(t *testing.T) {
	buf := make([]byte, 4096)
	newIrisEQ().processS16(buf)
	if slices.ContainsFunc(buf, func(b byte) bool { return b != 0 }) {
		t.Error("silence did not stay silent")
	}
}

func TestIrisClampS16(t *testing.T) {
	for v, want := range map[float32]int16{40000: 32767, -40000: -32768, 12.7: 12} {
		if got := clampS16(v); got != want {
			t.Errorf("clampS16(%v) = %d, want %d", v, got, want)
		}
	}
}

// irisFakeAmp is the amplifier's registers; it is in the state it is told to be in, unless stuck.
type irisFakeAmp struct {
	regs   map[uint8]uint8
	states []uint8 // what was written to DEVICE_CTRL_2
	stuck  bool
}

func (a *irisFakeAmp) ReadReg(reg uint8) (uint8, error) { return a.regs[reg], nil }

func (a *irisFakeAmp) WriteReg(reg, val uint8) error {
	a.regs[reg] = val
	if reg == ampCtrl2 {
		a.states = append(a.states, val)
		if !a.stuck {
			a.regs[ampPowerState] = val & ampStateMask
		}
	}
	return nil
}

// The amplifier goes to sleep and back by way of Hi-Z, keeps the register's other bits, is left alone where
// it is there already, and one that does not get to Play is an error.
func TestIrisAmpStates(t *testing.T) {
	const other = 0x10
	amp := &irisFakeAmp{regs: map[uint8]uint8{ampCtrl2: other | ampDeepSleep}}
	for _, play := range []bool{true, true, false} {
		if err := irisSetState(amp, play); err != nil {
			t.Fatal(err)
		}
	}
	want := []uint8{other | ampHiZ, other | ampPlay, other | ampHiZ, other | ampDeepSleep}
	if !slices.Equal(amp.states, want) {
		t.Errorf("states written % x, want % x", amp.states, want)
	}
	if err := irisSetState(&irisFakeAmp{regs: map[uint8]uint8{}, stuck: true}, true); err == nil {
		t.Error("an amplifier that never reached Play was not an error")
	}
}
