//go:build dot && donut

package speaker

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/asp"
)

// The Dot 3 plays its own tuning, asked for by name; the Echo Input's line out, a speaker of the
// owner's, plays untuned (techo5-dot#73).
func TestTheDot3PlaysItsOwnTuning(t *testing.T) {
	if DriverTuning == layout.Cupcake() {
		t.Errorf("DriverTuning %v on board %q", DriverTuning, layout.Board)
	}
	if tuningSet == nil || tuningSet.Name != asp.Donut.Name {
		t.Fatalf("tuningSet %v, want the Dot 3's", tuningSet)
	}
	curve, ok := firstCurves[asp.Donut.Name]
	if !ok {
		t.Fatal("no curve in front of the Dot 3's tuning")
	}
	if curve[0] > mute || curve[1] != -55 || curve[VolumeSteps] != 0 {
		t.Errorf("curve %v: want mute, then -55 dB up to the vendor's own full volume", curve)
	}
}

// donutTuningDir is a directory in the shape of the Dot 3's: six 2048-tap filters that pass the signal,
// the compressor of syntheticTuningDir, a user EQ of the vendor's shape, and an AFE.cfg with a music
// volume table of table.
func donutTuningDir(t *testing.T, table string) string {
	t.Helper()
	dir := syntheticTuningDir(t)
	coeffs := "1,\n" + strings.Repeat("0,\n", 2047)
	for _, b := range asp.Donut.EQ {
		if err := os.WriteFile(filepath.Join(dir, b.Name), []byte(coeffs), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	user := `{ "Bypass": false, "Biquad Definitions": [
		{ "FilterType": "LOW_SHELF", "Fc": 200, "Q": 0.707, "GaindB": 0 },
		{ "FilterType": "PEAK", "Fc": 2000, "Q": 1.0, "GaindB": 0 },
		{ "FilterType": "HIGH_SHELF", "Fc": 6000, "Q": 0.707, "GaindB": 0 },
		{ "FilterType": "BYPASS", "Fc": 10, "Q": 0.707, "GaindB": 0 } ],
		"NumBands": 3, "LevelRangeMin": -6, "LevelRangeMax": 6, "LevelDefaultStep": 3 }`
	afe := `{ "Noise Dependent Volume Control": { "voip_volTab": [ -200, -38, -2 ], "music_volTab": ` + table + ` } }`
	for name, body := range map[string]string{"UserEQ.cfg": user, "AFE.cfg": afe} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// The volume in front of the Dot 3's tuning is the unit's own music table, read from its AFE.cfg, and
// the built-in copy where the file has none; Bass and Treble go through the vendor's user EQ.
func TestTheDot3sVolumeIsItsOwnTable(t *testing.T) {
	if layout.Cupcake() {
		t.Skip("the Echo Input plays untuned")
	}
	steps := make([]string, VolumeSteps+1)
	want := [VolumeSteps + 1]float64{}
	steps[0], want[0] = "-200", -200
	for s := 1; s <= VolumeSteps; s++ {
		want[s] = float64(-2 * (VolumeSteps - s))
		steps[s] = strconv.Itoa(-2 * (VolumeSteps - s))
	}
	for name, c := range map[string]struct {
		table string
		want  [VolumeSteps + 1]float64
	}{
		"the unit's": {"[" + strings.Join(steps, ", ") + "]", want},
		"built in":   {"[ -200, -1, 0 ]", donutMusicTable},
	} {
		t.Run(name, func(t *testing.T) {
			tun, err := asp.LoadSet(donutTuningDir(t, c.table), *tuningSet)
			if err != nil {
				t.Fatal(err)
			}
			p := newTestPlayer()
			p.attachTuning(tun)
			if !p.hasTuning() {
				t.Fatal("the tuning did not attach")
			}
			if own, err := tun.UserEQ(); !own {
				t.Errorf("Bass and Treble are not the vendor's user EQ: %v", err)
			}
			if p.first == nil || *p.first != c.want {
				t.Errorf("curve in front %v, want %v", p.first, c.want)
			}
			if p.lifted != nil {
				t.Error("Louder top volume lifts the Dot 3, whose top is already the vendor's own")
			}
		})
	}
}

// The speaker plays at 96 kHz 16-bit, as the port's first build did: at 48 kHz the TAS2770 turned the
// top of speech and music into static (techo5-dot#20). The jack plays at 48 kHz in 32-bit containers,
// the only rate its codec takes.
func TestTheSpeakerAndTheJackOpenTheirOwnWays(t *testing.T) {
	if f := formatFor(OutputSpeaker); f.rate != 96000 || f.bits != 16 {
		t.Errorf("speaker: %d Hz %d-bit, want 96000 Hz 16-bit", f.rate, f.bits)
	}
	if f := formatFor(OutputHeadphone); f.rate != 48000 || f.bits != 32 {
		t.Errorf("jack: %d Hz %d-bit, want 48000 Hz 32-bit", f.rate, f.bits)
	}
	if formatFor(OutputSpeaker).same(formatFor(OutputHeadphone)) {
		t.Error("the two outputs open the same way: a move between them would not reopen the device")
	}
}

// The jack's back end is on for the jack and off for the speaker (DL1 will not open at 96 kHz with it
// on), and nothing written at every start or Reopen turns it on under a stream already open.
func TestTheJacksBackEndFollowsTheFormat(t *testing.T) {
	level := func(seq []kctl, name string) (int32, bool) {
		for _, c := range seq {
			if c.name == name {
				return c.level, true
			}
		}
		return 0, false
	}
	const adda, i2s = "INT ADDA O03_O04 Switch", "I2S O03_O04 Switch"
	if v, ok := level(formatFor(OutputSpeaker).open, adda); !ok || v != 0 {
		t.Errorf("speaker: %s = %d (set %v), want 0", adda, v, ok)
	}
	if v, ok := level(formatFor(OutputHeadphone).open, adda); !ok || v != 1 {
		t.Errorf("jack: %s = %d (set %v), want 1", adda, v, ok)
	}
	for _, out := range []Output{OutputSpeaker, OutputHeadphone} {
		if v, ok := level(formatFor(out).open, i2s); !ok || v != 1 {
			t.Errorf("%s: %s = %d (set %v), want 1: DPCM refuses a front end with no back end", out, i2s, v, ok)
		}
	}
	// The amplifier is muted before the jack's 48 kHz stream opens, so the speaker never plays it.
	if v, ok := level(formatFor(OutputHeadphone).open, "PCM Playback Volume"); !ok || v != 0 {
		t.Errorf("jack: PCM Playback Volume = %d (set %v), want 0 before the stream opens", v, ok)
	}
	if _, ok := level(initSequence, adda); ok {
		t.Errorf("initSequence writes %s: it would join a 96 kHz stream already open", adda)
	}
}

// Every format's ring is over the AFE's 36 KB of SRAM, which panics the kernel when the stream starts,
// and within the quiet margin.
func TestEveryRingIsInDRAMAndInsideTheMargin(t *testing.T) {
	for _, out := range []Output{OutputSpeaker, OutputHeadphone} {
		f := formatFor(out)
		frames := period * f.rate / Rate * periods
		bytes := frames * Channels * f.bits / 8
		if bytes <= 36*1024 {
			t.Errorf("%s: ring %d bytes, want over 36 KB", out, bytes)
		}
		if d := time.Duration(frames) * time.Second / time.Duration(f.rate); d > 150*time.Millisecond {
			t.Errorf("%s: ring %v, want 150 ms or less", out, d)
		}
	}
}

// The speaker gets quieter at every step down, and its first step is really quiet: through the TAS2770
// the Dot 2's -33 dB was not (2026-10-25). The top is unity, so the loudest the Dot 3 plays is unchanged.
func TestTheSpeakersCurveFallsAllTheWayToQuiet(t *testing.T) {
	curve := volumeCurves[OutputSpeaker]
	if curve[1] > -50 {
		t.Errorf("step 1 at %v dB, want -50 dB or lower", curve[1])
	}
	if curve[VolumeSteps] != 0 {
		t.Errorf("step %d at %v dB, want 0", VolumeSteps, curve[VolumeSteps])
	}
	for step := 2; step <= VolumeSteps; step++ {
		if curve[step] <= curve[step-1] {
			t.Errorf("step %d at %v dB, not louder than step %d at %v dB", step, curve[step], step-1, curve[step-1])
		}
	}
}
