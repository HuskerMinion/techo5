package subband

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The Echo 2nd gen's set is told apart by its weights file, and its file runs beam, microphone,
// band, tap with real and imaginary side by side. These tests build files of that shape whose
// numbers say where they belong, so a reading that lands any coefficient in the wrong place fails
// without needing the vendor's own.

func radarGeometry(t *testing.T) geometry {
	t.Helper()
	for _, g := range known {
		if g.weightsFile == "coefs_FBFV2_4micsSq_8beams_idnr_m15_lowLatency.cfg" {
			return g
		}
	}
	t.Fatal("no Echo 2nd gen geometry")
	return geometry{}
}

// writeRadarSet writes a window and a weights file in the Echo 2nd gen's layout, with each
// coefficient made by value(beam, mic, band, tap).
func writeRadarSet(t *testing.T, value func(beam, mic, band, tap int) complex64) string {
	t.Helper()
	g := radarGeometry(t)
	dir := t.TempDir()

	var win strings.Builder
	for n := range g.WindowLen {
		fmt.Fprintf(&win, "%g,\n", math.Sin(math.Pi*(float64(n)+0.5)/float64(g.WindowLen)))
	}
	var w strings.Builder
	w.WriteString("/* synthetic */\n")
	for beam := range g.Beams {
		for mic := range g.Inputs() {
			for band := range g.Bands {
				for tap := range g.Taps {
					v := value(beam, mic, band, tap)
					fmt.Fprintf(&w, "%g,\n%g,\n", real(v), imag(v))
				}
			}
		}
	}
	for name, text := range map[string]string{g.windowFile: win.String(), g.weightsFile: w.String()} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestRadarSetIsChosenByItsFile(t *testing.T) {
	dir := writeRadarSet(t, func(beam, mic, band, tap int) complex64 { return 0 })
	w, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if w.g.weightsFile != radarGeometry(t).weightsFile {
		t.Fatalf("loaded %s for an Echo 2nd gen's files", w.Name())
	}
	if w.Inputs() != 4 || w.Beams() != 8 || w.Bands() != 128 {
		t.Fatalf("%d inputs, %d beams, %d bands", w.Inputs(), w.Beams(), w.Bands())
	}
}

func TestRadarLayoutIsBeamMicBandTap(t *testing.T) {
	// Small integers are exact in float32 and in the text, so every coefficient can carry its own
	// coordinates: the real part the beam and microphone, the imaginary part the band and tap.
	dir := writeRadarSet(t, func(beam, mic, band, tap int) complex64 {
		return complex(float32(beam*4+mic), float32(band*4+tap))
	})
	w, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	for beam := range w.g.Beams {
		for band := range w.g.Bands {
			for tap := range w.g.Taps {
				for mic, got := range w.weight(band, beam, tap) {
					want := complex(float32(beam*4+mic), float32(band*4+tap))
					if got != want {
						t.Fatalf("beam %d mic %d band %d tap %d read as %v, want %v", beam, mic, band, tap, got, want)
					}
				}
			}
		}
	}
}

// Only the four microphones AFE.cfg selects, channels 0, 1, 3 and 4 of the array, may reach the
// output, and the file's second input is channel 1.
func TestRadarHearsChannelsZeroOneThreeFour(t *testing.T) {
	dir := writeRadarSet(t, func(beam, mic, band, tap int) complex64 {
		if mic == 1 && tap == 0 && band > 0 {
			return 1
		}
		return 0
	})
	w, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	for ch := range arrayMics {
		frame := make([][]int16, arrayMics)
		for m := range frame {
			frame[m] = make([]int16, 16*testFrame)
		}
		for i := range frame[ch] {
			frame[ch][i] = int16(8000 * math.Sin(2*math.Pi*1000*float64(i)/16000))
		}

		var peak int16
		for _, v := range w.New().Mix(frame) {
			peak = max(peak, v, -v)
		}
		if heard := peak > 100; heard != (ch == 1) {
			t.Errorf("channel %d alone: output peak %d", ch, peak)
		}
	}
}

// TestVendorRadarBeamsFaceTheirWay drives the Echo 2nd gen's own weights with a source walked round
// the array and asks where each beam answers loudest. They come out 45 degrees apart and in order,
// beam b facing about 105 - 45b degrees in the array's own bearings (directionTest's: mic 0 at 108
// degrees). The vendor counts from somewhere else; only the spacing and the order are theirs.
//
//	ECHOLOCAL_VENDOR_DIR=<copy of an Echo 2nd gen's /vendor/etc/audio-algorithms> \
//	    go test ./internal/lib/subband/ -run VendorRadar -v
func TestVendorRadarBeamsFaceTheirWay(t *testing.T) {
	w := vendorWeights(t)
	if w.g.weightsFile != radarGeometry(t).weightsFile {
		t.Skipf("%s is not an Echo 2nd gen's set", w.Name())
	}

	const steps = 72
	peak := make([]float64, w.Beams())
	loud := make([]float64, w.Beams())
	quiet := make([]float64, w.Beams())
	for j := range quiet {
		quiet[j] = math.MaxFloat64
	}
	winners := map[int]bool{}
	for step := range steps {
		bearing := float64(step) * 360 / steps
		b := w.New()
		b.Mix(planeWave(bearing*math.Pi/180, 32*testFrame))

		best := 0
		for j, e := range b.energy {
			e := float64(e)
			if e > loud[j] {
				loud[j], peak[j] = e, bearing
			}
			quiet[j] = min(quiet[j], e)
			if e > float64(b.energy[best]) {
				best = j
			}
		}
		winners[best] = true
	}

	for j := range w.Beams() {
		want := math.Mod(105-45*float64(j)+720, 360)
		off := math.Abs(math.Mod(peak[j]-want+540, 360) - 180)
		t.Logf("beam %d  loudest at %3.0f deg (expected %3.0f)  front/back %4.1f dB", j, peak[j], want,
			10*math.Log10(loud[j]/quiet[j]))
		if off > 25 {
			t.Errorf("beam %d faces %.0f degrees, %.0f off its place", j, peak[j], off)
		}
		if 10*math.Log10(loud[j]/quiet[j]) < 10 {
			t.Errorf("beam %d barely steers", j)
		}
	}
	if len(winners) != w.Beams() {
		t.Errorf("%d of %d beams ever win", len(winners), w.Beams())
	}
}
