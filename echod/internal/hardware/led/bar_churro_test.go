//go:build churro

package led

import (
	"slices"
	"testing"
)

// barFrames is ten seconds of an effect as the bar's LEDs show it, left to right.
func barFrames(t *testing.T, name string, reversed bool) [][]Color {
	t.Helper()
	e, ok := byName[name]
	if !ok {
		t.Fatalf("no effect %q", name)
	}
	f := built(t, e, Color{R: 200, G: 200, B: 200})
	if reversed {
		f = reverse(f)
	}
	r := &Ring{classDirs: make([]string, barModules)}
	var out [][]Color
	for _, segs := range frames(f) {
		vals := make([]byte, 0, Channels)
		for _, c := range segs {
			vals = append(vals, c.R, c.G, c.B)
		}
		b := r.classFrame(vals)
		leds := make([]Color, barModules)
		for k := range leds {
			leds[k] = Color{R: b[3*k], G: b[3*k+1], B: b[3*k+2]}
		}
		out = append(out, leds)
	}
	return out
}

func bright(c Color) int { return int(max(c.R, c.G, c.B)) }

// The lamps of a marquee and the arms of a wheel have dark between them on the bar (techo5-dot#219).
func TestTheBarKeepsItsGaps(t *testing.T) {
	for _, name := range []string{EffectChase, EffectRainbowChase, EffectPinwheel, EffectRainbowPinwheel} {
		for i, leds := range barFrames(t, name, false) {
			for k := 0; k+2 < len(leds); k++ {
				if bright(leds[k]) > 0 && bright(leds[k+1]) > 0 && bright(leds[k+2]) > 0 {
					t.Fatalf("%s: frame %d has three lit in a row: %v", name, i, leds)
				}
			}
		}
	}
	for i, leds := range barFrames(t, EffectStandingWave, false) {
		if bright(leds[1]) > 0 || bright(leds[3]) > 0 {
			t.Fatalf("Standing Wave: frame %d lights a still point: %v", i, leds)
		}
	}
}

// What is at one end of the bar does not shine at the other.
func TestNothingWrapsRoundTheBar(t *testing.T) {
	for _, name := range []string{EffectScanner, EffectIceScanner, EffectBounce} {
		for i, leds := range barFrames(t, name, false) {
			if bright(leds[0]) > 0 && bright(leds[barLast]) > 0 {
				t.Fatalf("%s: frame %d lights both ends: %v", name, i, leds)
			}
		}
	}
}

// A twinkling LED keeps its color: brighter or darker, never another one.
func TestABarLEDKeepsItsColorAsItTwinkles(t *testing.T) {
	all := barFrames(t, EffectRainbowTwinkle, false)
	for k := range barModules {
		top := slices.MaxFunc(all, func(a, b []Color) int { return bright(a[k]) - bright(b[k]) })[k]
		for i, leds := range all {
			want := scale(top, float64(bright(leds[k]))/float64(bright(top)))
			for _, d := range []int{int(leds[k].R) - int(want.R), int(leds[k].G) - int(want.G), int(leds[k].B) - int(want.B)} {
				if d < -2 || d > 2 {
					t.Fatalf("LED %d is %v in frame %d, where its color is %v", k, leds[k], i, top)
				}
			}
		}
	}
}

// Wipe is lit for as long as it is dark.
func TestTheBarsWipeIsEven(t *testing.T) {
	sum, n := 0, 0
	for _, leds := range barFrames(t, EffectWipe, false)[:240] { // four whole periods
		for _, c := range leds {
			sum, n = sum+bright(c), n+1
		}
	}
	if share := float64(sum) / float64(n) / 200; share < 0.45 || share > 0.55 {
		t.Errorf("lit %.0f%% of the time", 100*share)
	}
}

// Pac-Man is there from the moment he is on the bar until he has crossed it, and his pellets are apart.
func TestPacManCrossesTheBarWithoutGoingOut(t *testing.T) {
	for i, leds := range barFrames(t, EffectPacMan, false)[12:58] { // his first lap, on the bar
		him := 0
		for _, c := range leds {
			if c.B < 0x30 { // yellow: a pellet is nearly white
				him = max(him, bright(c))
			}
		}
		if him < 60 {
			t.Errorf("frame %d: he is not there: %v", i+12, leds)
		}
		if bright(leds[1]) > 0 && bright(leds[2]) > 0 && bright(leds[3]) > 0 && bright(leds[4]) > 0 {
			t.Errorf("frame %d: no gap between the pellets: %v", i+12, leds)
		}
	}
}

// Played the other way, the bar shows its mirror image to the LED, for the effects drawn for it and for
// the ring's.
func TestTheBarReversedIsItsMirrorImage(t *testing.T) {
	for _, name := range EffectNames() {
		there, back := barFrames(t, name, false), barFrames(t, name, true)
		for i := range there {
			slices.Reverse(back[i])
			if !slices.Equal(there[i], back[i]) {
				t.Fatalf("%s: frame %d is %v, and mirrored %v", name, i, there[i], back[i])
			}
		}
	}
}

// A comet's head is the brightest part of it, whichever way its palette runs.
func TestTheBarsCometLeadsWithItsHead(t *testing.T) {
	for _, name := range []string{EffectComet, EffectFireComet, EffectIceComet} {
		for i, leds := range barFrames(t, name, false) {
			for k := 0; k < barLast; k++ {
				if bright(leds[k]) > 0 && bright(leds[k+1]) > 0 && bright(leds[k]) >= bright(leds[k+1]) {
					t.Fatalf("%s: frame %d has the tail brighter than what is ahead of it: %v", name, i, leds)
				}
			}
		}
	}
}

// Every bar motion belongs to an effect there is.
func TestBarMotionsAreInTheCatalog(t *testing.T) {
	for name := range barMotions {
		if _, ok := byName[name]; !ok {
			t.Errorf("%q is not an effect", name)
		}
	}
}

// While Beacon's middle is on the bar one LED is the near-white of its palette, steadily, and it never
// takes the bar over: at most two are, and there is red beside them (techo5-dot#219).
func TestTheBarsBeaconIsWhiteWithRedBesideIt(t *testing.T) {
	hot := alarm[len(alarm)-1]
	white := func(c Color) bool { return c.B >= hot.B/2 }
	seen := 0
	for i, leds := range barFrames(t, EffectBeacon, false)[:22] { // the first sweep
		at := -2.5 + float64(i)*FrameInterval.Seconds()/0.9*(barLast+5)
		if at < 0 || at > barLast {
			continue
		}
		seen++
		whites, reds, top := 0, 0, Color{}
		for _, c := range leds {
			if white(c) {
				whites++
			} else if c.R >= 60 && c.G < c.R/4 && c.B < c.R/4 {
				reds++
			}
			if bright(c) > bright(top) || bright(c) == bright(top) && c.B > top.B {
				top = c
			}
		}
		if top != hot {
			t.Errorf("frame %d: the brightest LED is %v, not %v: %v", i, top, hot, leds)
		}
		if whites > 2 || reds == 0 {
			t.Errorf("frame %d: %d white and %d red: %v", i, whites, reds, leds)
		}
	}
	if seen < 8 {
		t.Fatalf("looked at only %d frames", seen)
	}
}

// Sunset Spiral has its violet on the bar at any moment, bright enough to see.
func TestTheBarsSunsetSpiralShowsItsViolet(t *testing.T) {
	for i, leds := range barFrames(t, EffectSunsetSpiral, false) {
		if !slices.ContainsFunc(leds, func(c Color) bool { return c.B >= 80 && c.R <= 0x70 && c.G < 0x20 }) {
			t.Fatalf("frame %d has no violet: %v", i, leds)
		}
	}
}

// Every LED of Rainbow comes to a blue with next to nothing else in it.
func TestTheBarsRainbowReachesBlue(t *testing.T) {
	all := barFrames(t, EffectRainbow, false)
	for k := range barModules {
		if !slices.ContainsFunc(all, func(leds []Color) bool {
			c := leds[k]
			return c.B >= 0x90 && c.R <= c.B/6 && c.G <= c.B/6
		}) {
			t.Errorf("LED %d is never blue", k)
		}
	}
}

// The pellets are all back, and have been for a moment, before Pac-Man comes in again, and none comes back
// at once.
func TestPacMansPelletsComeBackBeforeHim(t *testing.T) {
	pellet := pellets[1]
	all := barFrames(t, EffectPacMan, false)
	him := func(leds []Color) bool {
		return slices.ContainsFunc(leds, func(c Color) bool { return bright(c) > 0 && c.B < c.R/2 })
	}
	entrances := 0
	for i := 6; i < len(all); i++ {
		if him(all[i]) && !him(all[i-1]) {
			entrances++
			for _, before := range all[i-5 : i] {
				if before[2] != pellet || before[4] != pellet {
					t.Errorf("he comes in at frame %d with the bar at %v just before", i, before)
				}
			}
		}
		for _, k := range []int{2, 4} {
			if bright(all[i-1][k]) == 0 && bright(all[i][k]) > bright(pellet)/2 && !him(all[i]) {
				t.Errorf("frame %d: a pellet is back at once: %v", i, all[i])
			}
		}
	}
	if entrances < 2 {
		t.Fatalf("he came in %d times in ten seconds", entrances)
	}
}
