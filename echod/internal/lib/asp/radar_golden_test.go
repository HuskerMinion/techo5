package asp

import (
	"encoding/binary"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"sort"
	"testing"
)

// The Echo 2nd gen's chain against renders of a reference model of the vendor's, kept outside
// this repository. Both the tuning and the renders are the vendor's to keep, so nothing of either is
// here: the test runs only where ASP_RADAR_DIR names a copy of a unit's audio-algorithms directory and
// ASP_RADAR_GOLDEN a directory of renders made from it.
//
// Each case is a signal, the volume it plays at (and where it changes, on a 384-sample frame), and
// what the reference makes of it after the user EQ and the FIR, after the parametric EQ and at the end
// of the chain. A stereo case's files are interleaved and go through Linked, whose channels share their
// dynamics; a case with user EQ levels sets them through the listener's control first.

type goldenCase struct {
	Schedule [][2]int `json:"schedule"`
	Frame    int      `json:"frame"`
	Channels int      `json:"channels"`
	UserEQ   []int    `json:"user_eq"`
}

// setLevels sets the user EQ's bands to these levels (bass, mid, treble) directly: the reference
// renders set the middle band too, which TECHO5 offers no control for.
func setLevels(c *Chain, levels []int) {
	u := c.tuning.user
	ls := make([]int, len(levels))
	for i, l := range levels {
		ls[i] = u.level(float64(l))
	}
	c.tone = newUserLevels(ls, 0, u, Rate)
}

// deinterleave splits interleaved samples into channels.
func deinterleave(x []float32, n int) [][]float32 {
	out := make([][]float32, n)
	for i, v := range x {
		out[i%n] = append(out[i%n], v)
	}
	return out
}

func readF32(t *testing.T, path string) []float32 {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]float32, len(b)/4)
	for i := range out {
		out[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[i*4:]))
	}
	return out
}

// errorDB is the error's RMS relative to the reference's, and its largest sample in dB of full scale.
func errorDB(got, want []float32) (rms, peak float64) {
	var e2, r2, m float64
	for i := range want {
		d := float64(got[i]) - float64(want[i])
		e2 += d * d
		r2 += float64(want[i]) * float64(want[i])
		m = math.Max(m, math.Abs(d))
	}
	return 10 * math.Log10(e2/r2+1e-30), 20 * math.Log10(m+1e-30)
}

func TestRadarAgainstReference(t *testing.T) {
	dir, gold := os.Getenv("ASP_RADAR_DIR"), os.Getenv("ASP_RADAR_GOLDEN")
	if dir == "" || gold == "" {
		t.Skip("ASP_RADAR_DIR and ASP_RADAR_GOLDEN name a unit's tuning and the reference's renders")
	}
	tu, err := LoadSet(dir, Radar)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(gold, "cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases map[string]goldenCase
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(cases))
	for n := range cases {
		names = append(names, n)
	}
	sort.Strings(names)

	for _, name := range names {
		gc := cases[name]
		in := readF32(t, filepath.Join(gold, name+".in.f32"))
		stages := map[string][]float32{
			"fir": readF32(t, filepath.Join(gold, name+".fir.f32")),
			"peq": readF32(t, filepath.Join(gold, name+".peq.f32")),
			"out": readF32(t, filepath.Join(gold, name+".out.f32")),
		}
		got := map[string][]float32{"fir": nil, "peq": nil, "out": nil}

		nch := max(gc.Channels, 1)
		l, err := tu.Linked(gc.Frame, nch)
		if err != nil {
			t.Fatal(err)
		}
		if gc.UserEQ != nil {
			for _, c := range l.chains {
				setLevels(c, gc.UserEQ)
			}
		}
		changes := map[int]int{}
		for _, s := range gc.Schedule {
			changes[s[0]] = s[1]
		}
		chans := deinterleave(in, nch)
		frames := len(chans[0])
		blk := make([][]float32, nch)
		for c := range blk {
			blk[c] = make([]float32, gc.Frame)
		}
		tap := func(st string) {
			for i := range gc.Frame {
				for c := range nch {
					got[st] = append(got[st], blk[c][i])
				}
			}
		}
		for k, p := 0, 0; p < frames; k, p = k+1, p+gc.Frame {
			if v, ok := changes[k]; ok {
				l.Volume(float64(v) / 100)
			}
			for c, ch := range l.chains {
				clear(blk[c])
				copy(blk[c], chans[c][p:])
				ch.tone.process(blk[c])
				ch.fir.process(blk[c])
			}
			tap("fir")
			for c, ch := range l.chains {
				for _, f := range ch.peq {
					for i, v := range blk[c] {
						blk[c][i] = f.step(v)
					}
				}
			}
			tap("peq")
			l.dyn.processN(blk)
			for c, ch := range l.chains {
				ch.trimOut(blk[c])
			}
			tap("out")
		}

		for _, st := range []string{"fir", "peq", "out"} {
			rms, peak := errorDB(got[st][:len(in)], stages[st])
			t.Logf("%-22s %-3s error: RMS %7.1f dB re reference, peak %7.1f dBFS", name, st, rms, peak)
			if rms > -60 {
				t.Errorf("%s %s: RMS error %.1f dB, want under -60 dB", name, st, rms)
			}
		}

		// A single-channel case through a plain Chain too: what the speaker builds on the Echo 2nd
		// gen, which plays its one driver from one chain.
		if nch == 1 {
			c, err := tu.Chain(gc.Frame)
			if err != nil {
				t.Fatal(err)
			}
			if gc.UserEQ != nil {
				setLevels(c, gc.UserEQ)
			}
			var out []float32
			one := make([]float32, gc.Frame)
			for k, p := 0, 0; p < len(in); k, p = k+1, p+gc.Frame {
				if v, ok := changes[k]; ok {
					c.Volume(float64(v) / 100)
				}
				clear(one)
				copy(one, in[p:])
				c.Process(one)
				out = append(out, one...)
			}
			rms, peak := errorDB(out[:len(in)], stages["out"])
			t.Logf("%-22s out error through Chain: RMS %7.1f dB re reference, peak %7.1f dBFS", name, rms, peak)
			if rms > -60 {
				t.Errorf("%s through Chain: RMS error %.1f dB, want under -60 dB", name, rms)
			}
		}

		// The speaker runs the chain on 1024-sample periods, which take the partitioned convolution
		// (partitioned.go) where the reference's 384-sample frames take the plain one. The filter and
		// the parametric EQ are exact at any block size, so at a volume that does not change they are
		// checked through it too; the compressor's output is not, as a period that is not whole
		// milliseconds is delayed through its queue.
		if len(gc.Schedule) != 1 || nch != 1 {
			continue
		}
		c, err := tu.Chain(1024)
		if err != nil {
			t.Fatal(err)
		}
		if gc.UserEQ != nil {
			setLevels(c, gc.UserEQ)
		}
		c.Volume(float64(gc.Schedule[0][1]) / 100)
		var fir, peq []float32
		big := make([]float32, 1024)
		for p := 0; p < len(in); p += len(big) {
			clear(big)
			copy(big, in[p:])
			c.tone.process(big)
			c.fir.process(big)
			fir = append(fir, big...)
			for _, f := range c.peq {
				for i, v := range big {
					big[i] = f.step(v)
				}
			}
			peq = append(peq, big...)
		}
		for st, y := range map[string][]float32{"fir": fir, "peq": peq} {
			rms, peak := errorDB(y[:len(in)], stages[st])
			t.Logf("%-22s %-3s error at 1024: RMS %7.1f dB re reference, peak %7.1f dBFS", name, st, rms, peak)
			if rms > -60 {
				t.Errorf("%s %s at 1024-sample periods: RMS error %.1f dB, want under -60 dB", name, st, rms)
			}
		}
	}
}
