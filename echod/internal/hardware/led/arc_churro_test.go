//go:build churro

package led

import "testing"

// Louder on the Echo Pop is more LEDs from the left, with none lit past a dark one (techo5-dot#219).
func TestTheBarFillsFromTheLeft(t *testing.T) {
	r := &Ring{classDirs: make([]string, barModules)}
	was := 0
	for step := range 31 {
		vals := make([]byte, 0, Channels)
		for _, c := range Volume(float64(step) / 30) {
			vals = append(vals, c.R, c.G, c.B)
		}
		leds := r.classFrame(vals)
		n, dark := 0, false
		for k := range barModules {
			on := leds[3*k]|leds[3*k+1]|leds[3*k+2] != 0
			if on && dark {
				t.Fatalf("step %d: LED %d is lit past a dark one: %v", step, k, leds)
			}
			if on {
				n++
			}
			dark = dark || !on
		}
		if n < was {
			t.Errorf("step %d lights %d LEDs, the one before %d", step, n, was)
		}
		was = n
	}
	if was != barModules {
		t.Errorf("full volume lights %d LEDs", was)
	}
}

// Each of the bar's lights reaches its own LED and no other, left to right.
func TestEachLightIsOneLED(t *testing.T) {
	r := &Ring{classDirs: make([]string, barModules)}
	for i := range Lights {
		lights := make([]Color, Lights)
		lights[i] = Color{R: 200, G: 100, B: 50}
		vals := make([]byte, 0, Channels)
		for _, c := range Spread(lights) {
			vals = append(vals, c.R, c.G, c.B)
		}
		leds := r.classFrame(vals)
		for k := range barModules {
			want := [3]byte{}
			if k == i {
				want = [3]byte{200, 100, 50}
			}
			if got := [3]byte(leds[3*k : 3*k+3]); got != want {
				t.Errorf("light %d: LED %d shows %v, want %v", i+1, k, got, want)
			}
		}
	}
}
