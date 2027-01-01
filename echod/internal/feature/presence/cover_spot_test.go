//go:build spot

package presence

import (
	"math/rand/v2"
	"testing"
)

// The Echo Spot's picture: a lit room is smooth as it is, and a covered lens keeps its shading and is
// bright from the screen. A cover is seen by being much smoother than the room; somebody leaning in (half
// the room gone, no smoother) and a slow change of light are not covers.
func TestASpotsCoverIsSmootherThanItsRoom(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	grid := func(f func(x, y int) float64) []uint8 {
		g := make([]uint8, gridW*gridH)
		for y := range gridH {
			for x := range gridW {
				g[y*gridW+x] = uint8(min(255, max(0, f(x, y)+r.Float64()*2)))
			}
		}
		return g
	}
	shade := func(x int) float64 { return 85 + float64(x)*2.2 }
	thing := func(x, y int) float64 { return float64((x/3+y/3)%2) * 34 }
	lit := func() []uint8 { return grid(func(x, y int) float64 { return shade(x) + thing(x, y) }) }
	hand := func() []uint8 { return grid(func(x, y int) float64 { return 100 + float64(x)*1.6 + float64(y)*1.3 }) }
	lean := func() []uint8 {
		return grid(func(x, y int) float64 {
			if x < gridW/2 {
				return 150 + thing(y, x)
			}
			return shade(x) + thing(x, y)
		})
	}
	var c coverDetector
	c.step(lit(), 1)
	if like, rough := likeness(hand(), c.scene), roughness(hand())/140; like < coverGone || like >= coverBack || rough >= c.rough*coverVsRoom {
		t.Fatalf("the made-up hand is not a Spot's: likeness %.2f, roughness %.3f in a room of %.3f", like, rough, c.rough)
	}
	run := func(middle func() []uint8, frames int) (seen int) {
		var c coverDetector
		at := 100.0
		for _, part := range []struct {
			f func() []uint8
			n int
		}{{lit, 16}, {middle, frames}, {lit, 8}} {
			for range part.n {
				at += 0.125
				if c.step(part.f(), at) {
					seen++
				}
			}
		}
		return seen
	}
	for _, tc := range []struct {
		name   string
		middle func() []uint8
		frames int
		want   int
	}{
		{"a hand for a second", hand, 8, 1},
		{"a hand for a quarter of a second", hand, 2, 0},
		{"a hand for six seconds", hand, 48, 0},
		{"somebody leaning in", lean, 12, 0},
		{"the room", lit, 12, 0},
	} {
		if got := run(tc.middle, tc.frames); got != tc.want {
			t.Errorf("%s: %d covers, want %d", tc.name, got, tc.want)
		}
	}
}

// In an ordinary lit room a hand on the Spot's lens leaves a dark, grainy picture, and the exposure
// overshoots for a moment when it comes away.
func TestASpotsCoverTakesTheLight(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 6))
	grid := func(f func(x, y int) float64) []uint8 {
		g := make([]uint8, gridW*gridH)
		for y := range gridH {
			for x := range gridW {
				g[y*gridW+x] = uint8(min(255, max(0, f(x, y)+r.Float64()*3)))
			}
		}
		return g
	}
	view := func(x, y int) float64 { return 30 + float64(x)*1.2 + float64((x/4+y/4)%2)*34 }
	room := func() []uint8 { return grid(view) }
	hand := func() []uint8 { return grid(func(x, y int) float64 { return float64(y) / 4 }) }
	over := func() []uint8 { return grid(func(x, y int) float64 { return view(x, y) * 2.4 }) }
	dim := func() []uint8 { return grid(func(x, y int) float64 { return view(x, y) * 0.3 }) }
	lamp := func() []uint8 { // the room's light is out, and one small thing still shines
		return grid(func(x, y int) float64 {
			if x == 9 && y == 7 {
				return 150
			}
			return float64(y) / 4
		})
	}
	night := func() []uint8 { return grid(func(x, y int) float64 { return view(x, y) * 0.22 }) } // under coverDarkRoom
	none := func() []uint8 { return grid(func(x, y int) float64 { return 0 }) }
	half := func() []uint8 { // the hand is over the upper part of the lens
		return grid(func(x, y int) float64 {
			if y < gridH/3 {
				return 4
			}
			return 160 - view(x, y)
		})
	}
	glare := func() []uint8 {
		return grid(func(x, y int) float64 { return 90 + float64(x)*1.5 + float64((x+y)%2)*8 })
	}
	off := func() []uint8 { return grid(func(x, y int) float64 { return float64(x) * 1.6 }) } // light gets in beside the hand
	lean := func() []uint8 {
		return grid(func(x, y int) float64 {
			if x < gridW/2 {
				return 12
			}
			return view(x, y)
		})
	}
	other := func() []uint8 { return grid(func(x, y int) float64 { return 130 - view(y, x) }) }
	evening := func() []uint8 { // another view, under half the room's light, and enough for a hand to take
		return grid(func(x, y int) float64 { return (130 - view(y, x)) * 0.4 })
	}
	moved := func() []uint8 { // the room with some of it changed
		return grid(func(x, y int) float64 {
			if x < 6 {
				return 130 - view(x, y)
			}
			return view(x, y)
		})
	}
	var m coverDetector
	m.step(room(), 1)
	if like := likeness(moved(), m.scene); like < coverGone || like >= coverDarkBack {
		t.Fatalf("the changed room is %.2f like the old one, want %.2f to %.2f", like, coverGone, coverDarkBack)
	}
	type part struct {
		f func() []uint8
		n int // frames, eight a second
	}
	for _, tc := range []struct {
		name  string
		parts []part
		want  int
	}{
		{"a hand for a second and a half", []part{{room, 16}, {hand, 12}, {over, 16}, {room, 8}}, 1},
		{"a hand for four and a half seconds", []part{{room, 16}, {hand, 36}, {over, 16}, {room, 8}}, 1},
		{"two hands", []part{{room, 16}, {hand, 12}, {room, 40}, {hand, 12}, {room, 8}}, 2},
		{"a hand for a quarter of a second", []part{{room, 16}, {hand, 2}, {room, 16}}, 0},
		{"a hand for eight seconds", []part{{room, 16}, {hand, 64}, {over, 16}, {room, 24}}, 0},
		{"a hand still there", []part{{room, 16}, {hand, 16}}, 0},
		{"the same room, dimmer", []part{{room, 16}, {dim, 12}, {room, 16}}, 0},
		{"another view after the dark", []part{{room, 16}, {hand, 12}, {other, 40}}, 0},
		{"a hand after another view", []part{{room, 16}, {hand, 12}, {other, 40}, {hand, 12}, {other, 8}}, 1},
		{"somebody leaning in", []part{{room, 16}, {lean, 12}, {room, 16}}, 0},
		{"the light out for two seconds", []part{{room, 16}, {lamp, 16}, {room, 16}}, 0},
		{"a hand held off the lens", []part{{room, 16}, {off, 16}, {room, 16}}, 0},
		{"a hand in a dark room", []part{{night, 16}, {none, 12}, {night, 16}}, 0},
		{"a hand for five and a half seconds", []part{{room, 16}, {hand, 44}, {room, 16}}, 0},
		{"a hand that slides in slowly", []part{{room, 16}, {half, 4}, {hand, 12}, {half, 3}, {room, 8}}, 1},
		{"a hand after the room changed", []part{{room, 16}, {other, 32}, {hand, 12}, {other, 8}}, 1},
		{"a hand after the room went dimmer for good", []part{{room, 16}, {evening, 64}, {hand, 12}, {evening, 16}}, 1},
		{"a hand after some of the room changed", []part{{room, 16}, {moved, 32}, {hand, 12}, {moved, 40}}, 1},
		{"a room as smooth as one after a light came on", []part{{room, 16}, {glare, 12}, {room, 16}}, 0},
	} {
		var c coverDetector
		at, seen := 100.0, 0
		for _, p := range tc.parts {
			for range p.n {
				at += 0.125
				if c.step(p.f(), at) {
					seen++
				}
			}
		}
		if seen != tc.want {
			t.Errorf("%s: %d covers, want %d", tc.name, seen, tc.want)
		}
	}
}
