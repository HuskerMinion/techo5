//go:build dot && !donut && !cannoli && !lidar && !iris && !octave

package mic

import (
	"math"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/echoref"
)

// The numbers in these tests are the Echo Dot 2's as measured (near_levels_dot.go): a quiet room at
// -72.6 dBFS, a voice 1 to 2 m off at -52 to -57, the speaker's echo 34 dB under the reference, and the
// log lines of #948 from our unit (2026-12-11) and the reporter's.
const (
	dotRoomDBFS     = -72.6
	dotCouplingDB   = -34.0
	dotVoiceDBFS    = -55.0
	dotStep5RefDBFS = -45.0
)

// dotOwnSpeaker puts the test on the Echo Dot 2's own speaker with the card's loopback, whatever ran
// before it, and skips it on an Echo 2nd gen, which keeps the generic levels.
func dotOwnSpeaker(t *testing.T) {
	t.Helper()
	if layout.Radar() {
		t.Skip("an Echo 2nd gen keeps the generic levels")
	}
	was := echoref.InUse()
	echoref.Use(false)
	LongEchoPath = nil
	t.Cleanup(func() { echoref.Use(was); LongEchoPath = nil })
}

func msToDB(ms float64) float64 { return 10 * math.Log10(ms/(fullScale*fullScale)) }

// dbSum is the level of two uncorrelated sounds together.
func dbSum(a, b float64) float64 { return 10 * math.Log10(math.Pow(10, a/10)+math.Pow(10, b/10)) }

// The levels at the default gain are -70 dBFS least voice, -76 dBFS lowest floor, the reference less
// 28 dB unconverged and less 31 dB converged, and each moves a dB for every dB of analog gain.
func TestDotNearLevels(t *testing.T) {
	lv := boardNear(config.DefaultMicGain)
	for _, c := range []struct {
		name      string
		got, want float64
	}{
		{"least voice", msToDB(lv.minMS), -70},
		{"lowest floor", msToDB(lv.minFloorMS), -76},
		{"unconverged bar over the reference", 10 * math.Log10(lv.overRef), -28},
		{"converged echo bar over the reference", 10 * math.Log10(lv.echoOverRef), -31},
		{"lowest floor bar", msToDB(nearOverFloor * lv.minFloorMS), -66},
	} {
		if math.Abs(c.got-c.want) > 0.05 {
			t.Errorf("%s: got %.2f dB, want %.2f", c.name, c.got, c.want)
		}
	}
	if !lv.ownSpeaker {
		t.Error("the levels are not marked as the own speaker's")
	}
	// The generic levels sit 12 dB over them.
	if d := msToDB(nearMinMS) - msToDB(lv.minMS); math.Abs(d-12) > 0.05 {
		t.Errorf("least voice under the generic one by %.2f dB, want 12", d)
	}
	if d := msToDB(nearMinFloorMS) - msToDB(lv.minFloorMS); math.Abs(d-12) > 0.05 {
		t.Errorf("lowest floor under the generic one by %.2f dB, want 12", d)
	}
	up := boardNear(config.DefaultMicGain + 6)
	for name, pair := range map[string][2]float64{
		"least voice":  {up.minMS, lv.minMS},
		"lowest floor": {up.minFloorMS, lv.minFloorMS},
		"bar":          {up.overRef, lv.overRef},
		"echo bar":     {up.echoOverRef, lv.echoOverRef},
	} {
		if d := 10 * math.Log10(pair[0]/pair[1]); math.Abs(d-6) > 0.01 {
			t.Errorf("%s at 6 dB more gain moved %.2f dB, want 6", name, d)
		}
	}
	c := newCanceller()
	c.atGain(config.DefaultMicGain)
	if got := *c.lv.Load(); got != lv {
		t.Errorf("a canceller at the default gain: got %+v, want %+v", got, lv)
	}
}

// One frame of the check with the measured numbers, against the Echo Dot 2's levels and against the
// generic ones the board ran before (#948). Levels are dBFS; win is the 400 ms window, and where a case
// gives none the window reads what the frame does.
func TestDotNearEvalAtMeasuredLevels(t *testing.T) {
	dotOwnSpeaker(t)
	dot := boardNear(config.DefaultMicGain)
	const none = -200.0
	for _, tc := range []struct {
		name            string
		out, outWin     float64
		estWin          float64 // what the filter took off over the window
		ref, refWin     float64
		tailRef         float64
		converged       bool
		leakDB          float64 // the learned residual over the estimate, converged runs only
		floor           float64
		want            bool
		wantFail        string
		genericWant     bool // what the generic levels said of it, with genericFailWith
		genericFailWith string
	}{
		{
			// Our log, volume step 5: out_dbfs=-56.1 out_win_dbfs=-52.2 est_win_dbfs=-72
			// ref_dbfs=-45.5 tail_ref_dbfs=-43.9 converged=false failed=ref_bar.
			name: "voice over a quiet call, cold (our log, step 5)",
			out:  -56.1, outWin: -52.2, estWin: -72, ref: -45.5, refWin: none, tailRef: -43.9,
			floor: dotRoomDBFS, want: true, wantFail: "none", genericFailWith: "ref_bar",
		},
		{
			// The reporter's: out_win_dbfs=-56.3 est_win_dbfs=-57.7 ref_dbfs=-46.7
			// tail_ref_dbfs=-46.5 room_floor_dbfs=-64 failed=room_floor, in a room at -73.
			name: "voice over a quiet call, cold (reporter's log)",
			out:  -56.3, outWin: -56.3, estWin: -57.7, ref: -46.7, refWin: none, tailRef: -46.5,
			floor: -73, want: true, wantFail: "none", genericFailWith: "room_floor",
		},
		{
			// The far end alone at that volume: its echo, -45 - 34 = -79, is under the room, and
			// what comes out is the room.
			name: "far end alone over a quiet call, cold",
			out:  dotRoomDBFS, outWin: dotRoomDBFS, estWin: -79, ref: -45, refWin: none, tailRef: -45,
			floor: dotRoomDBFS, want: false, wantFail: "min_out", genericFailWith: "min_out",
		},
		{
			// A noise in the room 9 dB over its floor is not a voice: the bar is 10.
			name: "room noise 9 dB over the floor, quiet call",
			out:  dotRoomDBFS + 9, outWin: dotRoomDBFS + 9, estWin: -79, ref: -45, refWin: none, tailRef: -45,
			floor: dotRoomDBFS, want: false, wantFail: "room_floor", genericFailWith: "min_out",
		},
		{
			// Volume step 15 or so: reference -27, echo -61 (the volume sweep), nothing taken off.
			name: "far end alone at a middle volume, cold and uncanceled",
			out:  -61, outWin: -61, estWin: -80, ref: -27, refWin: none, tailRef: -27,
			floor: dotRoomDBFS, want: false, wantFail: "ref_bar", genericFailWith: "min_out",
		},
		{
			// The same with 12 dB taken off (the sweep's 11 to 15), the leak learned at -12 dB:
			// the residual is at the room's floor.
			name: "far end alone at a middle volume, converged",
			out:  -72, outWin: -72, estWin: -61.3, ref: -27, refWin: none, tailRef: -27,
			converged: true, leakDB: -12, floor: dotRoomDBFS,
			want: false, wantFail: "min_out", genericFailWith: "min_out",
		},
		{
			name: "voice at -55 at a middle volume, converged",
			out:  dbSum(-55, -73), outWin: dbSum(-55, -73), estWin: -61.3, ref: -27, refWin: none, tailRef: -27,
			converged: true, leakDB: -12, floor: dotRoomDBFS,
			want: true, wantFail: "none", genericFailWith: "room_floor",
		},
		{
			// The loudest steps: reference -15, the echo at -49 (the sweep), the residual at -60
			// with the 16 dB the sweep's best fit took off there, a voice at -55 over it. The leak
			// would pass it, and the generic levels did by 0.2 dB; but what the filter leaves of a
			// far-end sound it has not learned reads the same (the next case), so the echo bar
			// (-15 - 31 = -46) keeps both out: the loud-call edge.
			name: "voice at -55 over a residual at -60, reference -15, converged",
			out:  dbSum(-55, -60), outWin: dbSum(-55, -60), estWin: -44.1, ref: -15, refWin: none, tailRef: -15,
			converged: true, leakDB: -16, floor: dotRoomDBFS,
			want: false, wantFail: "ref_bar", genericWant: true, genericFailWith: "none",
		},
		{
			// Replayed through the filter (TestDotFarEndAloneThroughTheFilter before this bar):
			// the talk right after a chime, nobody near, out_win -56.6 est_win -53.1 ref -14.6
			// with the leak learned at -17.3 dB.
			name: "far end alone after a chime, the leak learned too low, converged",
			out:  -56.8, outWin: -56.6, estWin: -53.1, ref: -14.6, refWin: none, tailRef: -14.6,
			converged: true, leakDB: -17.3, floor: dotRoomDBFS,
			want: false, wantFail: "ref_bar", genericFailWith: "room_floor",
		},
		{
			// Volume step 15 or so by the steps logged (-45 at 5, -14 at 30): the reference near
			// -33 with peaks at -30, its echo (-67) too close to the room for the filter to latch.
			name: "voice at -53 at volume step 15, cold",
			out:  -53, outWin: -53, estWin: -75, ref: -33, refWin: none, tailRef: -30,
			floor: dotRoomDBFS, want: true, wantFail: "none", genericFailWith: "ref_bar",
		},
		{
			name: "far end alone, residual at -60, reference -15, converged",
			out:  -60, outWin: -60, estWin: -44.1, ref: -15, refWin: none, tailRef: -15,
			converged: true, leakDB: -16, floor: dotRoomDBFS,
			want: false, wantFail: "echo_bar", genericFailWith: "min_out",
		},
		{
			// Cold, the same voice is under the echo itself (-49): a bar that let it through would
			// let the far end through. It stays out until the filter has converged.
			name: "voice at -55 over an uncanceled echo at -49, reference -15, cold",
			out:  dbSum(-55, -49), outWin: dbSum(-55, -49), estWin: -80, ref: -15, refWin: none, tailRef: -15,
			floor: dotRoomDBFS, want: false, wantFail: "ref_bar", genericFailWith: "ref_bar",
		},
		{
			name: "far end alone uncanceled at -49, reference -15, cold",
			out:  -49, outWin: -49, estWin: -80, ref: -15, refWin: none, tailRef: -15,
			floor: dotRoomDBFS, want: false, wantFail: "ref_bar", genericFailWith: "ref_bar",
		},
		{
			// Our log, volume step 30, the filter at 7.5 dB and not latched: out_win_dbfs=-55.3
			// est_win_dbfs=-51.4 ref_dbfs=-15.5 tail_ref_dbfs=-14.1 failed=room_floor.
			name: "our log, step 30, not converged",
			out:  -56.8, outWin: -55.3, estWin: -51.4, ref: -15.5, refWin: none, tailRef: -14.1,
			floor: dotRoomDBFS, want: false, wantFail: "ref_bar", genericFailWith: "room_floor",
		},
		{
			// The reporter's, the far end at its loudest and well canceled, nobody near:
			// erle_db=12.708 out_win_dbfs=-64.6 est_win_dbfs=-47.4 ref_dbfs=-7.5.
			name: "far end alone at the loudest, cold (reporter's log)",
			out:  -61.6, outWin: -64.6, estWin: -47.4, ref: -7.5, refWin: none, tailRef: -7.5,
			floor: -73, want: false, wantFail: "room_floor", genericFailWith: "min_out",
		},
		{
			name: "far end alone at the loudest, converged (reporter's log)",
			out:  -61.6, outWin: -64.6, estWin: -47.4, ref: -7.5, refWin: none, tailRef: -7.5,
			converged: true, leakDB: -17.2, floor: -73,
			want: false, wantFail: "room_floor", genericFailWith: "min_out",
		},
		{
			// A frame of the echo that couples 5 dB better than the average, uncanceled.
			name: "a loud frame of the far end, 5 dB over the average coupling, cold",
			out:  -15 + dotCouplingDB + 5, outWin: -15 + dotCouplingDB + 5, estWin: -80, ref: -15, refWin: none, tailRef: -15,
			floor: dotRoomDBFS, want: false, wantFail: "ref_bar", genericFailWith: "ref_bar",
		},
		{
			// A chime's tones at -20 dBFS, at a frequency the speaker carries 4 dB better than the
			// average, before the filter has taken anything off.
			name: "a chime 4 dB over the average coupling, cold",
			out:  -20 + dotCouplingDB + 4, outWin: -20 + dotCouplingDB + 4, estWin: -80, ref: -20, refWin: none, tailRef: -20,
			floor: dotRoomDBFS, want: false, wantFail: "ref_bar", genericFailWith: "ref_bar",
		},
		{
			// 200 ms after a loud far-end word ended: the reference frame is silent, the window
			// still holds half of the word (-15 less 3 dB), and the room rings 12 dB under the
			// echo it had (-49).
			name: "the late tail of a loud far-end word, cold",
			out:  -61, outWin: -55, estWin: -80, ref: none, refWin: -18, tailRef: -30.5,
			floor: dotRoomDBFS, want: false, wantFail: "ref_bar", genericFailWith: "room_floor",
		},
		{
			// The same once converged: the filter reaches 64 ms, so the ring past it comes out
			// uncanceled while the window's estimate still holds half of the word's echo.
			name: "the late tail of a loud far-end word, converged",
			out:  -61, outWin: -59, estWin: -52, ref: none, refWin: -18, tailRef: -30.5,
			converged: true, leakDB: -12, floor: dotRoomDBFS,
			want: false, wantFail: "echo_bar", genericFailWith: "min_out",
		},
		{
			// More than 400 ms after the far end stopped nothing counts, whatever is heard.
			name: "a sound in the room with the reference silent for 400 ms",
			out:  -50, outWin: -50, estWin: -80, ref: none, refWin: none, tailRef: none,
			floor: dotRoomDBFS, want: false, wantFail: "ref_quiet", genericFailWith: "ref_quiet",
		},
	} {
		ms := func(db float64) float64 {
			if db <= none {
				return 0
			}
			return dbfsToMS(db)
		}
		refWin := tc.refWin
		if refWin == none && tc.ref != none {
			refWin = tc.ref
		}
		leak := nearDefaultLeak
		if tc.converged {
			leak = math.Pow(10, tc.leakDB/10)
		}
		got, fail := nearEval(dot, ms(tc.out), ms(tc.outWin), ms(tc.estWin), ms(tc.ref), ms(refWin),
			false, tc.converged, ms(tc.floor), ms(tc.tailRef), leak)
		if got != tc.want || fail != tc.wantFail {
			t.Errorf("%s: Echo Dot 2 levels: got %v (%s), want %v (%s)", tc.name, got, fail, tc.want, tc.wantFail)
		}
		// With the generic levels no voice at this board's levels counted as one, but for the loud
		// call's by a hair.
		got, fail = nearEval(genericNear, ms(tc.out), ms(tc.outWin), ms(tc.estWin), ms(tc.ref), ms(refWin),
			false, tc.converged, ms(tc.floor), ms(tc.tailRef), leak)
		if got != tc.genericWant || fail != tc.genericFailWith {
			t.Errorf("%s: generic levels: got %v (%s), want %v (%s)", tc.name, got, fail, tc.genericWant, tc.genericFailWith)
		}
	}
}

// The levels measured on the Echo Dot 2's own speaker hold only there. On the headphone jack, which
// drives a speaker of any loudness, and with the software reference (the Echo 2nd gen), the generic ones
// are back whole, and the voice over a quiet call that passes on the speaker does not.
func TestDotLevelsAreTheOwnSpeakersOnly(t *testing.T) {
	dotOwnSpeaker(t)
	board := boardNear(config.DefaultMicGain)
	c := newCanceller()
	c.atGain(config.DefaultMicGain)
	eval := func() (bool, string) {
		return nearEval(c.levels(), dbfsToMS(-56.1), dbfsToMS(-52.2), dbfsToMS(-72), dbfsToMS(-45.5), dbfsToMS(-45.5),
			false, false, dbfsToMS(dotRoomDBFS), dbfsToMS(-43.9), nearDefaultLeak)
	}
	if got := c.levels(); got != board {
		t.Errorf("own speaker: got %+v, want the board's %+v", got, board)
	}
	if ok, fail := eval(); !ok {
		t.Fatalf("own speaker: voice over a quiet call failed %s", fail)
	}

	LongEchoPath = func() bool { return true }
	if got := c.levels(); got != genericNear {
		t.Errorf("headphone jack: got %+v, want the generic %+v", got, genericNear)
	}
	if ok, fail := eval(); ok || fail != "ref_bar" {
		t.Errorf("headphone jack: got %v (%s), want false (ref_bar)", ok, fail)
	}
	LongEchoPath = func() bool { return false }
	if ok, _ := eval(); !ok {
		t.Error("jack unplugged: the own speaker's levels did not come back")
	}

	echoref.Use(true)
	if got := c.levels(); got != genericNear {
		t.Errorf("software reference: got %+v, want the generic %+v", got, genericNear)
	}
	if ok, fail := eval(); ok || fail != "ref_bar" {
		t.Errorf("software reference: got %v (%s), want false (ref_bar)", ok, fail)
	}
}

// The microphones' gain turned up 12 dB lifts the speaker's echo 12 dB against the reference, to where
// the default gain's bar is: the bar moves with it, and the far end alone stays out.
func TestDotBarFollowsTheMicrophoneGain(t *testing.T) {
	dotOwnSpeaker(t)
	const up = 12
	echo := -15 + dotCouplingDB + up // -37 dBFS, uncanceled
	eval := func(gain int) (bool, string) {
		return nearEval(boardNear(gain), dbfsToMS(echo+0.5), dbfsToMS(echo+0.5), dbfsToMS(-80), dbfsToMS(-15), dbfsToMS(-15),
			false, false, dbfsToMS(dotRoomDBFS+up), dbfsToMS(-15), nearDefaultLeak)
	}
	if ok, fail := eval(config.DefaultMicGain + up); ok || fail != "ref_bar" {
		t.Errorf("at the gain it plays at: got %v (%s), want false (ref_bar)", ok, fail)
	}
	if ok, _ := eval(config.DefaultMicGain); !ok {
		t.Error("the default gain's bar holds this echo out too: the case no longer shows why the bar moves")
	}
}

// dotCanceller is a canceller with the Echo Dot 2's levels in a room at dotRoomDBFS, learned idle.
func dotCanceller(t *testing.T, now *time.Time, generic bool) (*canceller, *Source) {
	t.Helper()
	c := newCanceller()
	if c == nil {
		t.Fatal("newCanceller returned nil")
	}
	if !generic {
		c.atGain(config.DefaultMicGain)
	}
	c.now = func() time.Time { return *now }
	for i := range 50 {
		c.updateFloor(meanSquare(cancelNoise(dotRoomDBFS, uint64(700+i))))
		*now = now.Add(20 * time.Millisecond)
	}
	c.active.Store(true)
	return c, &Source{cancel: c}
}

// Our log at volume step 5 (2026-12-11), frame by frame: the call's reference at -45 dBFS, its echo
// under the room (the filter at 0.5 dB), then "Hey Alfred" at -52. The word is heard as a voice in the
// room within 100 ms, where the generic levels answered failed=ref_bar to the end; the far end alone,
// before and after, never is.
func TestDotQuietCallReplay(t *testing.T) {
	dotOwnSpeaker(t)
	for _, generic := range []bool{false, true} {
		now := time.Unix(1_700_000_000, 0)
		c, s := dotCanceller(t, &now, generic)
		frame := func(i int, voice bool) NearOverEchoInfo {
			ref := cancelNoise(dotStep5RefDBFS, uint64(3000+i))
			mic := cancelNoise(dotRoomDBFS, uint64(5000+i))
			if voice {
				mic = cancelSum(mic, cancelNoise(-52.2, uint64(9000+i)))
			}
			c.noteNear(mic, mic, ref, 0.5)
			now = now.Add(20 * time.Millisecond)
			return s.NearOverEchoInfo()
		}
		for i := range 100 {
			if info := frame(i, false); info.Near {
				t.Fatalf("generic=%v: far end alone counted as a voice at frame %d: %+v", generic, i, info)
			}
		}
		heard := -1
		var last NearOverEchoInfo
		for i := range 20 {
			if last = frame(100+i, true); last.Near && heard < 0 {
				heard = i
			}
		}
		switch {
		case generic && (heard >= 0 || last.Failed != "ref_bar"):
			t.Errorf("generic levels: voice heard at frame %d, last %+v: want never, failed=ref_bar as logged", heard, last)
		case !generic && (heard < 0 || heard > 4):
			t.Errorf("Echo Dot 2 levels: voice heard at frame %d, want within 5 frames; last %+v", heard, last)
		}
		// The word over, the far end goes on: once the hold has run out nothing counts again.
		now = now.Add(nearHold)
		for i := range 100 {
			if info := frame(200+i, false); info.Near && i > nearWinFrames {
				t.Fatalf("generic=%v: far end alone counted as a voice after the word, frame %d: %+v", generic, i, info)
			}
		}
	}
}

// A middle volume (step 15 or so: the reference at -27 dBFS, the echo at -61, 12 dB taken off, as the
// volume sweep has it). The echo is under the generic -58 dBFS, so the filter was never taken as
// converged there; with the board's levels it is, the far end alone stays out, and a voice at -55 over
// it is heard, which is about as loud a call as one at that level is heard over.
func TestDotMiddleVolumeReplay(t *testing.T) {
	dotOwnSpeaker(t)
	for _, generic := range []bool{false, true} {
		now := time.Unix(1_700_000_000, 0)
		c, s := dotCanceller(t, &now, generic)
		frame := func(i int, voice bool) NearOverEchoInfo {
			ref := cancelNoise(-27, uint64(3000+i))
			echo := cancelNoise(-61, uint64(4000+i))
			residual := cancelNoise(-72, uint64(5000+i))
			erle := 12.0
			mic, out := echo, residual
			if voice {
				v := cancelNoise(dotVoiceDBFS, uint64(9000+i))
				mic, out, erle = cancelSum(echo, v), cancelSum(residual, v), 2
			}
			c.noteNear(mic, out, ref, erle)
			now = now.Add(20 * time.Millisecond)
			return s.NearOverEchoInfo()
		}
		var info NearOverEchoInfo
		for i := range 100 {
			if info = frame(i, false); info.Near {
				t.Fatalf("generic=%v: far end alone counted as a voice at frame %d: %+v", generic, i, info)
			}
		}
		if info.Converged == generic {
			t.Errorf("generic=%v: converged=%v after 2 s at 12 dB", generic, info.Converged)
		}
		heard := -1
		for i := range 20 {
			if info = frame(100+i, true); info.Near && heard < 0 {
				heard = i
			}
		}
		if generic {
			if heard >= 0 {
				t.Errorf("generic levels: voice heard at frame %d, want never (the bug)", heard)
			}
			continue
		}
		// The voice is 3 dB over the echo bar (-27 - 31 = -58), so the 400 ms window has to be
		// about half voice before it clears it: 200 ms into the word, with the 1.2 s hold to spare.
		if heard < 0 || heard > 11 {
			t.Errorf("Echo Dot 2 levels: voice heard at frame %d, want within 12 frames; last %+v", heard, info)
		}
		now = now.Add(nearHold)
		for i := range 100 {
			if info = frame(200+i, false); info.Near && i > nearWinFrames {
				t.Fatalf("far end alone counted as a voice after the word, frame %d: %+v", i, info)
			}
		}
	}
}

// Our log at volume step 30: the reference at -14 dBFS, the echo at -49, the filter at 7.5 dB and so
// never latched (erle_db=7.524 converged=false). The far end alone must stay out, at the 7.5 dB logged
// and with nothing taken off at all. A voice at -55 is under that echo and stays out with it: this is
// the loud-call edge the levels do not move (near_levels_dot.go).
func TestDotLoudCallReplay(t *testing.T) {
	dotOwnSpeaker(t)
	for _, erle := range []float64{0, 7.5} {
		for _, voice := range []bool{false, true} {
			now := time.Unix(1_700_000_000, 0)
			c, s := dotCanceller(t, &now, false)
			for i := range 150 {
				ref := cancelNoise(-14, uint64(3000+i))
				echo := cancelNoise(-49, uint64(4000+i))
				out := cancelNoise(-49-erle, uint64(5000+i))
				mic := echo
				if voice && i >= 100 {
					v := cancelNoise(dotVoiceDBFS, uint64(9000+i))
					mic, out = cancelSum(echo, v), cancelSum(out, v)
				}
				c.noteNear(mic, out, ref, erle)
				now = now.Add(20 * time.Millisecond)
				if info := s.NearOverEchoInfo(); info.Near || info.Converged {
					t.Fatalf("erle %.1f voice=%v frame %d: %+v, want neither near nor converged", erle, voice, i, info)
				}
			}
		}
	}
}

// dotRoom plays ref through an Echo Dot 2's speaker into its microphones: the direct path and the early
// reflections inside the filter's 64 ms, a ring that runs past it to 190 ms, the whole at the measured
// coupling, in a room at dotRoomDBFS.
func dotRoom(ref []int16, couplingDB float64, seed uint64) []int16 {
	rng := rand.New(rand.NewPCG(seed, 77))
	path := make([]float64, 3040)
	path[24] = 0.8
	for k := 25; k < len(path); k++ {
		path[k] = (rng.Float64()*2 - 1) * 0.14 * math.Exp(-float64(k-24)/400)
	}
	var e float64
	for _, v := range path {
		e += v * v
	}
	scale := math.Pow(10, couplingDB/20) / math.Sqrt(e)
	noise := math.Pow(10, dotRoomDBFS/20) * fullScale
	mic := make([]int16, len(ref))
	for i := range ref {
		var v float64
		for k, h := range path {
			if i-k < 0 {
				break
			}
			if r := ref[i-k]; r != 0 {
				v += h * float64(r)
			}
		}
		v = v*scale + rng.NormFloat64()*noise
		mic[i] = int16(max(min(v, math.MaxInt16), math.MinInt16))
	}
	return mic
}

// The far end alone through the filter itself, nobody in the room: talk with a louder "stop" in it, at
// the reference levels of volume steps 5, 15 and 30 and the loudest the reporter logged (-7), each cold
// from the first sample, with the echo ringing past the filter's reach, at the measured coupling and
// 6 dB over it, with a chime before the talk and without. The "stop" comes 100 ms into the talk, on a
// filter that has learned nothing, or 8 s in, on one that has settled; the talk then ends and its tail
// rings into a silent reference. No frame may count as a voice in the room.
func TestDotFarEndAloneThroughTheFilter(t *testing.T) {
	dotOwnSpeaker(t)
	if testing.Short() {
		t.Skip("runs the filter over 11 s for each case")
	}
	for _, refDB := range []float64{-45, -27, -15, -7} {
		for _, over := range []float64{0, 6} {
			for _, chime := range []bool{false, true} {
				for _, stopAt := range []int{Rate / 10, 8 * Rate} {
					now := time.Unix(1_700_000_000, 0)
					c, s := dotCanceller(t, &now, false)
					const total = 11 * Rate
					chimeN := 0
					if chime {
						chimeN = Rate * 7 / 20
					}
					ref := make([]int16, total)
					amp := math.Pow(10, (refDB+3)/20) * fullScale
					for i := range chimeN {
						tt := float64(i) / Rate
						ref[i] = int16(amp * (math.Sin(2*math.Pi*660*tt) + math.Sin(2*math.Pi*880*tt)))
					}
					talkAt, talkN := chimeN+Rate/5, 9*Rate
					copy(ref[talkAt:], speechLikeFarEnd(talkN, refDB, stopAt, uint64(42+int(-refDB))))
					mic := dotRoom(ref, dotCouplingDB+over, uint64(11+int(-refDB)))

					falseFrames, first := 0, -1
					var firstInfo NearOverEchoInfo
					best, converged := 0.0, false
					for f := 0; (f+1)*FrameSamples <= total; f++ {
						at := f * FrameSamples
						m, r := mic[at:at+FrameSamples], ref[at:at+FrameSamples]
						out, erleDB, err := c.process(m, r)
						if err != nil {
							t.Fatal(err)
						}
						best = max(best, erleDB)
						c.noteNear(m, out, r, erleDB)
						info := s.NearOverEchoInfo()
						converged = converged || info.Converged
						if info.Near {
							if first < 0 {
								first, firstInfo = f, info
							}
							falseFrames++
						}
						now = now.Add(20 * time.Millisecond)
					}
					t.Logf("ref %.0f dBFS, coupling %+.0f dB, chime=%v, stop at %.1f s: echo %.1f dBFS, best ERLE %.1f dB, converged=%v, false frames %d",
						refDB, dotCouplingDB+over, chime, float64(stopAt)/Rate, blockDBFS(mic[talkAt:talkAt+talkN]), best, converged, falseFrames)
					if falseFrames > 0 {
						t.Errorf("ref %.0f dBFS, coupling %+.0f dB, chime=%v, stop at %.1f s: %d far-end-only frames counted as a voice, first at %.2f s: %+v",
							refDB, dotCouplingDB+over, chime, float64(stopAt)/Rate, falseFrames, float64(first)*0.02, firstInfo)
					}
				}
			}
		}
	}
}

// The same room with somebody in it: a "stop"-like word at -52 dBFS (our log's level 1 to 2 m off) said
// 4 s into the far end's talk, through the filter itself. It is heard as a voice in the room while it
// is said at the reference levels of volume steps 5 and 15, and no frame before it counts as one.
func TestDotVoiceOverFarEndThroughTheFilter(t *testing.T) {
	dotOwnSpeaker(t)
	if testing.Short() {
		t.Skip("runs the filter over 6 s for each case")
	}
	for _, refDB := range []float64{-45, -36, -27} {
		now := time.Unix(1_700_000_000, 0)
		c, s := dotCanceller(t, &now, false)
		const total = 6 * Rate
		ref := speechLikeFarEnd(total, refDB, -1, uint64(42+int(-refDB)))
		mic := dotRoom(ref, dotCouplingDB, uint64(11+int(-refDB)))
		word := stopWordSignal(-52, 7)
		const wordAt = 4 * Rate
		for i, v := range word {
			mic[wordAt+i] = int16(max(min(int(mic[wordAt+i])+int(v), math.MaxInt16), math.MinInt16))
		}
		before, during := 0, 0
		var atWord NearOverEchoInfo
		for f := 0; (f+1)*FrameSamples <= total; f++ {
			at := f * FrameSamples
			m, r := mic[at:at+FrameSamples], ref[at:at+FrameSamples]
			out, erleDB, err := c.process(m, r)
			if err != nil {
				t.Fatal(err)
			}
			c.noteNear(m, out, r, erleDB)
			switch {
			case at < wordAt && s.NearOverEcho():
				before++
			case at >= wordAt && at < wordAt+len(word)+Rate/10 && s.NearOverEcho():
				during++
			}
			if at == wordAt+len(word)-FrameSamples {
				atWord = s.NearOverEchoInfo()
			}
			now = now.Add(20 * time.Millisecond)
		}
		t.Logf("ref %.0f dBFS: frames near before the word %d, during it %d, at its end %+v", refDB, before, during, atWord)
		if before > 0 {
			t.Errorf("ref %.0f dBFS: %d far-end-only frames counted as a voice", refDB, before)
		}
		if during == 0 {
			t.Errorf("ref %.0f dBFS: the word was not heard as a voice in the room: %+v", refDB, atWord)
		}
	}
}
