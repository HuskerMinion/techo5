package asp

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// donutDir is a directory in the shape of the Echo Dot 3rd gen's: six filters of the Echo 2nd gen's
// length that pass the signal as it is, a compressor that leaves a quiet signal alone, the throttling
// compressors beside it, and a user EQ of the vendor's shape.
func donutDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	taps := make([]string, tapsRadar)
	for i := range taps {
		taps[i] = "0.0"
	}
	taps[0] = "1.0"
	write := func(name string, b []byte) {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, b := range Donut.EQ {
		write(b.Name, []byte(strings.Join(taps, ",\n")))
	}
	m, err := json.Marshal(testMBCL())
	if err != nil {
		t.Fatal(err)
	}
	write(Donut.MBCL, m)
	for _, f := range []string{"MBCL_throttling_400mW.cfg", "MBCL_throttling_200mW.cfg", "MBCL_throttling_100mW.cfg"} {
		write(f, m)
	}
	writeUserEQ(t, dir, userEQFile(nil))
	return dir
}

// The Dot 3's directory holds the Dot 2's file names, so SetFor takes it for the Dot 2's, whose
// 1024-tap filters it does not have: the board asks for its set by name, and that loads.
func TestTheDot3LoadsItsOwnSet(t *testing.T) {
	dir := donutDir(t)
	if set, ok := SetFor(dir); !ok || set.Name != "dot" {
		t.Fatalf("SetFor took the Dot 3's files for %q", set.Name)
	}
	if _, err := Load(dir); err == nil {
		t.Error("the Dot 3's 2048-tap filters loaded as the Dot 2's 1024-tap tuning")
	}
	tun, err := VendorSet(dir, "donut")
	if err != nil {
		t.Fatal(err)
	}
	if tun.Name() != "donut" {
		t.Errorf("loaded %q, want donut", tun.Name())
	}
	if own, err := tun.UserEQ(); !own {
		t.Errorf("the Dot 3's user EQ did not load: %v", err)
	}
	if len(tun.filters) != 6 {
		t.Errorf("%d filters, want the six of AFE.cfg's Volume Boundary", len(tun.filters))
	}
	if _, err := tun.Chain(1024); err != nil {
		t.Fatal(err)
	}
}

// The six filters go by AFE.cfg's Volume Boundary: [ 50, 60, 70, 80, 90, 100 ].
func TestTheDot3sVolumePicksItsFilter(t *testing.T) {
	d := &Tuning{set: Donut}
	for _, c := range []struct {
		of   float64
		want int
	}{
		{0, 0}, {0.5, 0}, {0.55, 1}, {0.6, 1}, {0.7, 2}, {0.8, 3}, {0.9, 4}, {0.95, 5}, {1, 5},
	} {
		if got := d.Bucket(c.of); got != c.want {
			t.Errorf("at %.0f%% the Dot 3 uses filter %d, want %d", c.of*100, got, c.want)
		}
	}
}

// A Dot 2's 1024-tap filters are not the Dot 3's.
func TestADot3RefusesShortFilters(t *testing.T) {
	dir := donutDir(t)
	short := strings.Repeat("0.0,\n", tapsLong-1) + "0.0"
	if err := os.WriteFile(filepath.Join(dir, Donut.EQ[0].Name), []byte(short), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSet(dir, Donut); err == nil {
		t.Fatal("1024-tap filters loaded as the Dot 3's tuning")
	}
}

// A quiet tone through filters that pass it and a compressor that leaves it alone comes out as it went
// in: the Dot 3's chain has no parametric EQ and no trim of the Echo 2nd gen's. Bass lifts the low end
// over where it was flat, through the vendor's own user EQ.
func TestTheDot3ChainRunsItsOwnStages(t *testing.T) {
	tun, err := LoadSet(donutDir(t), Donut)
	if err != nil {
		t.Fatal(err)
	}
	tone := func(hz float64, tn Tone) float64 {
		const block = 1024
		c, err := tun.Chain(block)
		if err != nil {
			t.Fatal(err)
		}
		c.SetTone(tn)
		c.Volume(1)
		x := make([]float32, block*40)
		for i := range x {
			x[i] = float32(0.01 * math.Sin(2*math.Pi*hz*float64(i)/Rate))
		}
		in := rmsDB(x)
		for i := 0; i < len(x); i += block {
			c.Process(x[i : i+block])
		}
		return rmsDB(x) - in
	}
	if got := tone(1000, Tone{}); math.Abs(got) > 0.3 {
		t.Errorf("1 kHz came out %+.2f dB, want as it went in", got)
	}
	if flat, bass := tone(100, Tone{}), tone(100, Tone{Bass: 6}); bass-flat < 3 {
		t.Errorf("100 Hz with Bass at +6 came out %+.2f dB over flat, want lifted", bass-flat)
	}
}

// The Dot 3's AFE.cfg gives its tables one after the other, the VoIP table first, and the music table is
// the one read; the AVL's copy of it further down is not mistaken for it.
func TestTheDot3sMusicTableIsRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "AFE.cfg")
	cfg := `{ "Noise Dependent Volume Control": {
		"bypass" : true,
		//
		// Volume curves
		//
		"voip_volTab" : [ -200, -38, -34, -2 ],
		"music_volTab" : [ -200, -55, -50, 0 ],
		"TTS_volTab" : [ -200, -42, -42, -6 ]
	},
	"Automatic Volume Leveling": { "AVL_music_volTab" : [ -200, -1, -1, -1 ] } }`
	if err := os.WriteFile(path, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := readVolumeTable(path); !slices.Equal(got, []float64{-200, -55, -50, 0}) {
		t.Errorf("readVolumeTable = %v, want the music table", got)
	}
}
