package asp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"testing"
)

// The Echo Dot 4th gen's full-band limiter, with its excursion limiter, against renders of the
// vendor's own (libasp.so's Limiter run in an emulator; outside this repository): it runs only where
// ASP_BROWNIE_DIR names a copy of a unit's audio-algorithms and ASP_BROWNIE_GOLDEN a directory of
// renders made from it. Every case is stereo, interleaved, in 384-sample frames, with the file's
// look-ahead, hold, release and driver model, and the input gain and ceiling the case gives.

type brownieCase struct {
	InputDB     float64 `json:"input_db"`
	ThresholdDB float64 `json:"threshold_db"`
}

func TestBrownieFullbandAgainstReference(t *testing.T) {
	dir, gold := os.Getenv("ASP_BROWNIE_DIR"), os.Getenv("ASP_BROWNIE_GOLDEN")
	if dir == "" || gold == "" {
		t.Skip("ASP_BROWNIE_DIR and ASP_BROWNIE_GOLDEN name a unit's tuning and the reference's renders")
	}
	l, err := readLimits(filepath.Join(dir, Cannoli.Limits))
	if err != nil {
		t.Fatal(err)
	}
	f := l.Fullband
	if !f.Excursion {
		t.Fatal("the tuning's full-band limiter has no excursion limiter")
	}
	b, err := os.ReadFile(filepath.Join(gold, "cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]brownieCase{}
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(cases))
	for n := range cases {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, name := range names {
		c := cases[name]
		t.Run(name, func(t *testing.T) {
			lim := newBlockLimiter(2, vendorFrame, Rate, c.InputDB, c.ThresholdDB, f.LookAheadMs, f.HoldMs, f.ReleaseMs)
			lim.drive(f.Model1, f.Model2, f.ThresholdMM, f.FullScaleMM)
			in := deinterleave(readF32(t, filepath.Join(gold, name+".in.f32")), 2)
			want := deinterleave(readF32(t, filepath.Join(gold, name+".out.f32")), 2)
			got := [][]float32{append([]float32(nil), in[0]...), append([]float32(nil), in[1]...)}
			for k := 0; k+vendorFrame <= len(got[0]); k += vendorFrame {
				lim.frame([][]float32{got[0][k : k+vendorFrame], got[1][k : k+vendorFrame]})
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
