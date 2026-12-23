//go:build !dot

package presence

import (
	"math"
	"slices"
)

// A hand held over the camera, as a gesture: the picture is replaced by something smooth (a hand at a
// few centimeters is far out of focus) that is not the room, for between coverShortest and
// coverLongest, and then the room comes back. While gestures are on, the camera's exposure is held
// still through the sudden change (camera.SetGestureExposure), so the hand stays a hand instead of
// being brightened into a blur that looks like anything else. A light switched off also takes the room
// away, but what is left is a dark room, grainy at that exposure, not a smooth hand; a light switched
// on washes the picture out. Neither is taken for a cover.
//
// Measured on a Show 5 and a Show 8, 2026-10-04 (recordings of covers, waves, light switches and
// people moving, kept off the repository): a hand's roughness, the mean difference between neighboring
// cells over the mean brightness, is 0.09 to 0.17 on or nearly on the lens; a dark room's 0.26 to 0.32;
// an ordinary lit room's about 0.21. A hand a few inches away is another matter: it is in focus, takes
// only part of the picture, and reads 0.22 to 0.28 with the room half there, much as somebody leaning
// in does. It is not counted. The Echo Spot's camera is another matter again: see coverVsRoom
// (cover_spot.go). On the last recording all three covers on the lens were seen, and none of
// the light switches, the leaning in, the touching or the hands at a distance were.
type coverDetector struct {
	scene  []float64 // the room as it usually looks (an average of recent ordinary frames)
	rough  float64   // that room's roughness over its brightness, averaged the same way
	since  float64   // seconds, when the picture was first covered; 0 while it is not
	frames int       // covered frames so far
	odd    float64   // seconds, when the picture stopped being that room; 0 while it is (coverOdd)
	dark   darkCover // the Echo Spot's other look of a hand (cover_spot.go)
}

const (
	coverGone     = 0.5  // likeness to the room below which the room is gone
	coverBack     = 0.75 // likeness at which it is back
	coverSmooth   = 0.2  // roughness below which what is in front of the lens is smooth
	coverBright   = 220  // a picture this bright on average is a light washing it out, not a hand
	coverShortest = 0.4  // seconds
	coverLongest  = 4.0
)

// step takes the next grid at time t (seconds) and reports whether a cover just ended: the hand came
// away after the right length of time.
func (c *coverDetector) step(g []uint8, t float64) bool {
	n := len(g)
	if n != gridW*gridH {
		return false
	}
	var sum float64
	for _, v := range g {
		sum += float64(v)
	}
	mean := sum / float64(n)
	rough := roughness(g) / math.Max(mean, 1)
	if c.scene == nil {
		c.dark.room = mean
		c.rough = rough
		c.scene = make([]float64, n)
		for i, v := range g {
			c.scene[i] = float64(v)
		}
		return false
	}
	like := likeness(g, c.scene)
	if coverDark > 0 && c.since == 0 {
		switch c.dark.step(mean, float64(slices.Max(g)), like, t) {
		case darkWatching:
			c.odd = 0
			return false
		case darkCovered:
			return true
		case darkGaveUp:
			c.relearn(g)
			c.rough, c.dark.room = rough, mean
			return false
		}
	}
	if c.since == 0 {
		if c.covered(like, rough) && mean < coverBright && mean > 4 {
			c.since, c.frames, c.odd = t, 1, 0
			return false
		}
		if c.back(like, rough) {
			c.learn(g)
			c.rough += (rough - c.rough) * 0.2
			c.dark.room += (mean - c.dark.room) * 0.2
			c.odd = 0
		} else if coverOdd > 0 && c.odd == 0 {
			c.odd = t
		} else if coverOdd > 0 && t-c.odd < coverOdd {
			// A hand on its way to the lens, or somebody passing: the room is still the one it was.
		} else if coverOdd > 0 || like < coverGone {
			c.odd = 0
			// The room changed and stayed changed (a light, the device moved): learn the new one.
			c.relearn(g)
			c.rough, c.dark.room = rough, mean
		}
		return false
	}
	if c.back(like, rough) {
		long := t - c.since
		c.since, c.frames = 0, 0
		return long >= coverShortest && long <= coverLongest
	}
	if t-c.since > coverLongest+1 || rough > coverSmooth*1.4 {
		// Covered too long, or what is in front turned grainy (a dark room): not a hand.
		c.since, c.frames = 0, 0
		c.relearn(g)
		c.rough, c.dark.room = rough, mean
		return false
	}
	c.frames++
	return false
}

// covered is whether this picture is a hand on the lens: not the room, and smooth.
func (c *coverDetector) covered(like, rough float64) bool {
	if coverVsRoom > 0 {
		return like < coverBack && rough < c.rough*coverVsRoom && rough < coverLit
	}
	return like < coverGone && rough < coverSmooth
}

// back is whether this picture is the room again.
func (c *coverDetector) back(like, rough float64) bool {
	return like >= coverBack && (coverVsRoom == 0 || rough >= c.rough*coverVsRoom)
}

func (c *coverDetector) learn(g []uint8) {
	for i, v := range g {
		c.scene[i] += (float64(v) - c.scene[i]) * 0.2
	}
}

func (c *coverDetector) relearn(g []uint8) {
	for i, v := range g {
		c.scene[i] = float64(v)
	}
}

// likeness is the correlation of a grid with the scene, -1 to 1: the same room, whatever its exposure,
// is near 1.
func likeness(g []uint8, scene []float64) float64 {
	n := float64(len(g))
	var ma, mb float64
	for i, v := range g {
		ma += float64(v)
		mb += scene[i]
	}
	ma /= n
	mb /= n
	var num, da, db float64
	for i, v := range g {
		x, y := float64(v)-ma, scene[i]-mb
		num += x * y
		da += x * x
		db += y * y
	}
	if da == 0 || db == 0 {
		return 0
	}
	return num / math.Sqrt(da*db)
}

// roughness is the mean difference between neighboring cells, across and down.
func roughness(g []uint8) float64 {
	var sum float64
	var n int
	for y := range gridH {
		for x := range gridW {
			v := float64(g[y*gridW+x])
			if x+1 < gridW {
				sum += math.Abs(float64(g[y*gridW+x+1]) - v)
				n++
			}
			if y+1 < gridH {
				sum += math.Abs(float64(g[(y+1)*gridW+x]) - v)
				n++
			}
		}
	}
	return sum / float64(n)
}

// darkCover sees a hand by the dark it makes: the picture falls under coverDark of the room's brightness
// and is not the room, for coverShortest to coverDarkLongest, and then the light and the room come back.
// Most of that time even its brightest square must be under that: a hand on the lens hides everything, while
// a room whose light went out usually still has something that shines, and a hand held off the lens lets light in.
// How long is counted in the dark alone: the camera's exposure needs up to three seconds to settle after
// a hand, and the room is not itself until then. Only where coverDark is set (cover_spot.go).
type darkCover struct {
	room       float64 // the room's brightness, averaged as the scene is
	since, end float64 // seconds, when the dark began and ended; 0 while it has not
	frames     int     // dark frames so far
	black      int     // those with nothing bright in them
}

type darkState int

const (
	darkNothing  darkState = iota
	darkWatching           // it may be a hand
	darkCovered            // a hand came away after the right length of time
	darkGaveUp             // dark too long, or something else came back: a new room
)

func (d *darkCover) step(mean, brightest, like, t float64) darkState {
	dark := mean < d.room*coverDark
	switch {
	case d.since == 0:
		if !dark || d.room < coverDarkRoom || like >= coverDarkBack {
			return darkNothing
		}
		d.since, d.end, d.frames, d.black = t, 0, 0, 0
	case dark && t-d.since > coverDarkLongest+1:
		d.since, d.end = 0, 0
		return darkGaveUp
	case dark:
		d.end = 0
	case d.end == 0:
		d.end = t
	}
	if d.end == 0 {
		d.frames++
		if brightest < d.room*coverDark {
			d.black++
		}
		return darkWatching
	}
	if like >= coverDarkBack {
		long := d.end - d.since
		d.since, d.end = 0, 0
		if long >= coverShortest && long <= coverDarkLongest && d.black*2 > d.frames {
			return darkCovered
		}
		return darkNothing
	}
	if t-d.end > coverDarkSettle {
		d.since, d.end = 0, 0
		return darkGaveUp
	}
	return darkWatching
}
