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
