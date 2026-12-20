package asp

import (
	"math"
	"os"
	"path/filepath"
	"testing"
)

// identityIIR is a DEQ/VolEQ file of four pass-through biquads, in readIIR's format.
const identityIIR = `{"Coefficients":[
	0,0,0,0,
	0,0,0,0,
	1,1,1,1,
	0,0,0,0,
	0,0,0,0
]}`

// crossoverCfg is a Crossover_Singleton_* file: five four-section groups, the first being the one
// readCrossover takes. kind is LOW_PASS (woofer) or HIGH_PASS (tweeter).
func crossoverCfg(kind string, fc int) string {
	group := func() string {
		s := ""
		// Two sections of the pass (a 4th-order Linkwitz-Riley) and a 20 Hz subsonic high pass, then a
		// BYPASS to fill the group to four.
		for i := 0; i < 2; i++ {
			s += `{"FilterType":"` + kind + `","Fc":` + itoa(fc) + `,"Q":0.707,"GaindB":0},`
		}
		s += `{"FilterType":"HIGH_PASS","Fc":20,"Q":0.707,"GaindB":0},`
		s += `{"FilterType":"BYPASS","Fc":20,"Q":0.707,"GaindB":0}`
		return s
	}
	defs := group()
	for i := 0; i < 4; i++ { // four more input-channel groups, ignored
		defs += "," + group()
	}
	return `{"Bypass":false,"NumBiquads":20,"Biquad Definitions":[` + defs + `]}`
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	if neg {
		b = append([]byte{'-'}, b...)
	}
	return string(b)
}

// afeLaser is a minimal AFE.cfg with the two limiter groups laser's loader reads.
const afeLaser = `{
  "Multiband Limiter LR": {
    "Bypass": false, "Num Bands": 2, "Num Channels": 2,
    "FilterBank FC": [400],
    "Input Volume": [0.0, 0.0], "Hold Time": [8.0, 8.0],
    "Release Time": [2.0, 2.0], "Threshold": [-3.0, -3.0], "LookAhead Time": 2.0
  },
  "Full Band Limiter LR": {
    "Bypass": false, "InputVolume_dB": 0.0, "Threshold_dB": -1.0,
    "LookAhead_ms": 2, "HoldTime_ms": 24, "ReleaseTime_ms": 4, "Enable Excursion Limiter": false
  },
  "Multiband Limiter Woofer": {
    "Bypass": false, "Num Bands": 2, "Num Channels": 1,
    "FilterBank FC": [500, 7500],
    "Input Volume": [0.0, 0.0], "Hold Time": [8.0, 8.0],
    "Release Time": [2.0, 2.0], "Threshold": [-4.0, -3.0], "LookAhead Time": 2.0
  },
  "Full Band Limiter Woofer": {
    "Bypass": false, "InputVolume_dB": 0.0, "Threshold_dB": -0.5,
    "LookAhead_ms": 2, "HoldTime_ms": 24, "ReleaseTime_ms": 4, "Enable Excursion Limiter": false
  }
}`

func writeLaserFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i <= 10; i++ {
		n := "VolEQ_" + itoa(i) + "0.cfg"
		if i == 10 {
			n = "VolEQ_100.cfg"
		}
		write(n, identityIIR)
	}
	write("DEQ_Left.cfg", identityIIR)
	write("DEQ_Right.cfg", identityIIR)
	write("DEQ_Woofer.cfg", identityIIR)
	write("Crossover_Singleton_Left.cfg", crossoverCfg("HIGH_PASS", 1600))
	write("Crossover_Singleton_Right.cfg", crossoverCfg("HIGH_PASS", 1600))
	write("Crossover_Singleton_Woofer.cfg", crossoverCfg("LOW_PASS", 1600))
	write("AFE.cfg", afeLaser)
	return dir
}

// runTone drives a stereo sine of amplitude amp at hz through t and returns the RMS of each driver.
func runTone(t *LaserTuning, hz, amp float64, blocks, block int) (tL, tR, w float64) {
	l := make([]float32, block)
	r := make([]float32, block)
	oL := make([]float32, block)
	oR := make([]float32, block)
	oW := make([]float32, block)
	var sL, sR, sW float64
	var n int
	ph := 0.0
	d := 2 * math.Pi * hz / Rate
	skip := 4 // let the limiter look-ahead and filters settle
	for b := 0; b < blocks; b++ {
		for i := range l {
			v := float32(amp * math.Sin(ph))
			l[i], r[i] = v, v
			ph += d
		}
		t.Process(l, r, oL, oR, oW)
		if b < skip {
			continue
		}
		for i := range oW {
			sL += float64(oL[i]) * float64(oL[i])
			sR += float64(oR[i]) * float64(oR[i])
			sW += float64(oW[i]) * float64(oW[i])
			n++
		}
	}
	rms := func(s float64) float64 { return math.Sqrt(s / float64(n)) }
	return rms(sL), rms(sR), rms(sW)
}

func TestLaserTuningCrossover(t *testing.T) {
	const block = 256
	tun, err := LoadLaserTuning(writeLaserFixture(t), block)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if f := tun.DriverFiles(); f[0] != "DEQ_Left.cfg" || f[2] != "DEQ_Woofer.cfg" {
		t.Errorf("driver files = %v", f)
	}

	// A low tone belongs to the woofer, a high tone to the tweeters: the crossover is at 1600 Hz.
	_, _, wLow := runTone(tun, 100, 0.2, 60, block)
	tun.Reset()
	tLHigh, _, wHigh := runTone(tun, 8000, 0.2, 60, block)
	if wLow < 0.05 {
		t.Errorf("100 Hz woofer RMS %.4f too low; crossover not passing bass to the woofer", wLow)
	}
	if wLow < 10*wHigh {
		t.Errorf("woofer RMS at 100 Hz (%.4f) should be well above 8 kHz (%.4f)", wLow, wHigh)
	}
	if tLHigh < 0.05 {
		t.Errorf("8 kHz tweeter RMS %.4f too low; crossover not passing treble to the tweeters", tLHigh)
	}
	// Bass should barely reach the tweeters.
	tLLow, _, _ := func() (float64, float64, float64) { tun.Reset(); return runTone(tun, 100, 0.2, 60, block) }()
	if tLLow > wLow {
		t.Errorf("100 Hz should favour the woofer (%.4f) over the tweeter (%.4f)", wLow, tLLow)
	}
}

func TestLaserTuningWooferLimited(t *testing.T) {
	const block = 256
	tun, err := LoadLaserTuning(writeLaserFixture(t), block)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	// A full-scale low tone must be held under the woofer full-band ceiling (-0.5 dB ~ 0.944), with a
	// little headroom for the band limiter and margin.
	l := make([]float32, block)
	r := make([]float32, block)
	oL := make([]float32, block)
	oR := make([]float32, block)
	oW := make([]float32, block)
	ph, d := 0.0, 2*math.Pi*120/Rate
	var peak float32
	for b := 0; b < 120; b++ {
		for i := range l {
			v := float32(math.Sin(ph))
			l[i], r[i] = v, v
			ph += d
		}
		tun.Process(l, r, oL, oR, oW)
		if b < 8 {
			continue
		}
		for _, v := range oW {
			if v < 0 {
				v = -v
			}
			if v > peak {
				peak = v
			}
		}
	}
	if peak > 0.98 {
		t.Errorf("woofer peak %.4f exceeded the limiter ceiling", peak)
	}
	if peak < 0.5 {
		t.Errorf("woofer peak %.4f implausibly low; the limiter should pass a full-scale tone near its ceiling", peak)
	}
}

func TestLaserTuningVolumeAndReset(t *testing.T) {
	const block = 256
	tun, err := LoadLaserTuning(writeLaserFixture(t), block)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	// Selecting every volume bucket and resetting must not panic.
	for _, of := range []float64{0.05, 0.1, 0.35, 0.8, 1.0} {
		tun.Volume(of)
	}
	tun.Throttle(2)
	tun.Throttle(0)
	tun.Reset()
	l := make([]float32, block)
	oL := make([]float32, block)
	oR := make([]float32, block)
	oW := make([]float32, block)
	tun.Process(l, l, oL, oR, oW)
}
