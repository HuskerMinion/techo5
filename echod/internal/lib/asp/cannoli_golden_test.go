package asp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"testing"
)

// The Echo Dot 5th gen's chain against renders of a reference model of the vendor's (outside this
// repository), as TestRadarAgainstReference does for the Echo 2nd gen: it runs only where
// ASP_CANNOLI_DIR names a copy of a unit's audio-algorithms directory and ASP_CANNOLI_GOLDEN a
// directory of renders made from it. Every case is stereo, interleaved, through Linked, with the
// volume level and the thermal state changing on 384-sample frames.

type cannoliCase struct {
	Frame   int      `json:"frame"`
	Volume  [][2]int `json:"volume"`
	Thermal [][2]int `json:"thermal"`
}

func cannoliCases(t *testing.T) (string, string, map[string]cannoliCase) {
	dir, gold := os.Getenv("ASP_CANNOLI_DIR"), os.Getenv("ASP_CANNOLI_GOLDEN")
	if dir == "" || gold == "" {
		t.Skip("ASP_CANNOLI_DIR and ASP_CANNOLI_GOLDEN name a unit's tuning and the reference's renders")
	}
	b, err := os.ReadFile(filepath.Join(gold, "cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]cannoliCase{}
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	return dir, gold, cases
}

func TestCannoliAgainstReference(t *testing.T) {
	dir, gold, cases := cannoliCases(t)
	names := make([]string, 0, len(cases))
	for n := range cases {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, name := range names {
		c := cases[name]
		t.Run(name, func(t *testing.T) {
			tun, err := LoadSet(dir, Cannoli)
			if err != nil {
				t.Fatal(err)
			}
			l, err := tun.Linked(c.Frame, 2)
			if err != nil {
				t.Fatal(err)
			}
			in := deinterleave(readF32(t, filepath.Join(gold, name+".in.f32")), 2)
			want := deinterleave(readF32(t, filepath.Join(gold, name+".out.f32")), 2)
			got := [][]float32{make([]float32, len(in[0])), make([]float32, len(in[0]))}
			vol, hot := map[int]int{}, map[int]int{}
			for _, e := range c.Volume {
				vol[e[0]] = e[1]
			}
			for _, e := range c.Thermal {
				hot[e[0]] = e[1]
			}
			for k := 0; k*c.Frame < len(in[0]); k++ {
				if v, ok := vol[k]; ok {
					l.Volume(float64(v) / 100)
				}
				if s, ok := hot[k]; ok {
					l.Throttle(s)
				}
				blk := [][]float32{got[0][k*c.Frame : (k+1)*c.Frame], got[1][k*c.Frame : (k+1)*c.Frame]}
				copy(blk[0], in[0][k*c.Frame:])
				copy(blk[1], in[1][k*c.Frame:])
				l.Process(blk)
			}
			for ch := range 2 {
				rms, peak := errorDB(got[ch], want[ch])
				t.Logf("channel %d: error %.1f dB RMS, peak %.1f dBFS", ch, rms, peak)
				if rms > -100 || peak > -90 {
					t.Errorf("channel %d is %.1f dB RMS (%.1f dBFS peak) off the reference", ch, rms, peak)
				}
			}
		})
	}
}

// TestCannoliReframesTheSpeakersBlocks runs a case in the speaker's own blocks, which are not a
// multiple of the vendor's frame: the result is the reference's, 256 samples later.
func TestCannoliReframesTheSpeakersBlocks(t *testing.T) {
	dir, gold, _ := cannoliCases(t)
	const block, lag = 1024, 256
	tun, err := LoadSet(dir, Cannoli)
	if err != nil {
		t.Fatal(err)
	}
	l, err := tun.Linked(block, 2)
	if err != nil {
		t.Fatal(err)
	}
	in := deinterleave(readF32(t, filepath.Join(gold, "bursts_v100.in.f32")), 2)
	want := deinterleave(readF32(t, filepath.Join(gold, "bursts_v100.out.f32")), 2)
	n := len(in[0]) / block * block
	got := [][]float32{make([]float32, n), make([]float32, n)}
	copy(got[0], in[0])
	copy(got[1], in[1])
	l.Volume(1)
	for k := 0; k < n; k += block {
		l.Process([][]float32{got[0][k : k+block], got[1][k : k+block]})
	}
	for ch := range 2 {
		for i := range lag {
			if got[ch][i] != 0 {
				t.Fatalf("channel %d sample %d is %g before the delay is through", ch, i, got[ch][i])
			}
		}
		rms, peak := errorDB(got[ch][lag:], want[ch][:n-lag])
		t.Logf("channel %d: error %.1f dB RMS, peak %.1f dBFS", ch, rms, peak)
		if rms > -100 {
			t.Errorf("channel %d is %.1f dB RMS off the reference, %d samples on", ch, rms, lag)
		}
	}
}

// TestCannoliUnitUserEQ loads the unit's own user EQ: its cookbook shelves are ones the chain knows.
func TestCannoliUnitUserEQ(t *testing.T) {
	dir, _, _ := cannoliCases(t)
	tun, err := LoadSet(dir, Cannoli)
	if err != nil {
		t.Fatal(err)
	}
	if own, err := tun.UserEQ(); !own || err != nil {
		t.Fatalf("the unit's user EQ: own %v, %v", own, err)
	}
}
