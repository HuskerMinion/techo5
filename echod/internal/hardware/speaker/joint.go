package speaker

import "math"

// Joint takes the edge off a place where audio is cut: a Source that starts in the middle of a song, one
// that stops in it, a part of it skipped. Played as it is, the jump from one sample to another far from it
// is a click, which a room joining or leaving a group made each time (dot-v1.0.122, heard on an Echo 4th
// gen). What comes after the cut begins where the audio before it stopped, and the difference is let down
// to nothing over jointFrames. It looks at nothing ahead, so it delays nothing.
//
// The zero value is ready, as after silence. One goroutine at a time.
type Joint struct {
	last [Channels]int16   // the frame played last
	off  [Channels]float32 // how far what follows a cut was from it
	left int               // frames of off still to let down
	cut  bool              // the next frame does not follow on the last one
}

// jointFrames is how long the difference takes to go: 10 ms.
const jointFrames = Rate / 100

// jointWeights is how much of it is left with so many frames to go, half a cosine.
var jointWeights = func() (w [jointFrames + 1]float32) {
	for i := range w {
		w[i] = float32(0.5 - 0.5*math.Cos(math.Pi*float64(i)/jointFrames))
	}
	return w
}()

// Cut says that the next frame does not follow on the last one.
func (j *Joint) Cut() { j.cut = true }

// Idle is whether silence can follow with nothing left to play for it.
func (j *Joint) Idle() bool { return j.left == 0 && j.last == [Channels]int16{} }

// Run passes interleaved samples, changing them only after a cut.
func (j *Joint) Run(buf []int16) {
	n := len(buf) - len(buf)%Channels
	if n == 0 {
		return
	}
	if j.cut {
		j.cut = false
		j.left = 0
		for c := range j.off {
			j.off[c] = float32(j.last[c]) - float32(buf[c])
			if j.off[c] != 0 {
				j.left = jointFrames
			}
		}
	}
	for i := 0; i < n && j.left > 0; i += Channels {
		w := jointWeights[j.left]
		for c := range j.off {
			buf[i+c] = int16(max(math.MinInt16, min(float32(buf[i+c])+j.off[c]*w, math.MaxInt16)))
		}
		j.left--
	}
	copy(j.last[:], buf[n-Channels:n])
}
