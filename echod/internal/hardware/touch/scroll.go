//go:build !dot

package touch

import "time"

// Scroll is the exact travel of a finger that settled up or down, for a list that follows the finger
// rather than stepping a notch at a time. It comes on every move of that finger, and once more as it
// lifts with Done set and the speed it left at, so the list can carry on and slow down by itself.
// The notches (SwipeUp, SwipeDown) still go out as before: a list takes the finger by its first notch
// and follows Travel from there.
type Scroll struct {
	// Finger tells one finger's scrolls from the next one's: it changes each time a finger lands.
	Finger int
	// Travel is how far the finger has gone up from where it landed, in frame pixels (down is negative).
	Travel int
	// Done is the finger lifting.
	Done bool
	// Velocity is how fast it was going up as it lifted, in frame pixels a second (down is negative):
	// 0 for a finger that stopped before it lifted.
	Velocity float64
}

// Notch is how far a vertical swipe travels in frame pixels for each SwipeUp or SwipeDown it reports.
func Notch() int { return notch }

// scrollSample is where a finger was going up or down, and when.
type scrollSample struct {
	at     time.Time
	travel int
}

const (
	// flingWindow is how much of a finger's last travel its lift speed is measured over: the last
	// moment or two of a flick, not the slow start of the stroke.
	flingWindow = 100 * time.Millisecond
	// flingStill is how long a finger can sit before it lifts and still throw the list: one that
	// stopped and then lifted meant the list to stop where it is.
	flingStill = 60 * time.Millisecond
)

// sample records the finger's travel now, keeping what a lift needs to measure its speed.
func (f *finger) sample(now time.Time, travel int) {
	f.samples = append(f.samples, scrollSample{at: now, travel: travel})
	cut := 0
	for cut < len(f.samples)-2 && now.Sub(f.samples[cut].at) > flingWindow {
		cut++
	}
	f.samples = f.samples[cut:]
}

// liftSpeed is how fast samples say the finger was going at now, as it lifted, in frame pixels a
// second: over the last flingWindow, and 0 when it had sat still for flingStill or moved too little to
// tell.
func liftSpeed(samples []scrollSample, now time.Time) float64 {
	if len(samples) < 2 {
		return 0
	}
	last := samples[len(samples)-1]
	if now.Sub(last.at) > flingStill {
		return 0
	}
	first := samples[0]
	for _, s := range samples {
		if last.at.Sub(s.at) <= flingWindow {
			first = s
			break
		}
	}
	dt := last.at.Sub(first.at).Seconds()
	if dt < 0.01 {
		return 0
	}
	return float64(last.travel-first.travel) / dt
}
