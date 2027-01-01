package mic

const (
	// louderEnter is how much louder than the microphone the filter's output must be, as a share of power
	// (3 dB), before the microphone is handed on instead. It is taken back once it is no louder at all.
	louderEnter = 2.0
	// louderKeep is how much of the last frames' powers a frame keeps: a few frames' average, so one odd
	// frame does not switch.
	louderKeep = 0.5
	// louderFade is the switch's crossfade, in samples (4 ms).
	louderFade = 64
)

// louder hands on the microphone itself while the canceller's filter makes it louder. The output is the
// microphone less the filter's guess at the echo, and a filter fitted to something else (another room, a
// run of pure tones) guesses wrong: a wake sound came out some 30 dB louder than it went in, and stayed so
// for as long as a turn kept the filter from learning better (techo5-dot#182).
//
// It takes no echo out. What it hands on is what the microphones heard, wake sound and all.
type louder struct {
	in, out float64 // power, averaged over a few frames
	passing bool
	frames  int // handed on so far this run
}

// fix puts mic in out's place, faded in and out, for as long as out is the louder. Both are the same frame.
func (l *louder) fix(mic, out []int16) {
	n := len(out)
	if n == 0 || len(mic) < n {
		return
	}
	l.in = louderKeep*l.in + (1-louderKeep)*meanSquare(mic[:n])
	l.out = louderKeep*l.out + (1-louderKeep)*meanSquare(out)

	was := l.passing
	if was {
		l.passing = l.out > l.in
	} else {
		l.passing = l.out > louderEnter*l.in
	}
	if !was && !l.passing {
		return
	}
	if l.passing {
		l.frames++
	}
	fade := min(louderFade, n)
	for i := range out {
		// share is the microphone's part of this sample, in louderFade steps.
		share := fade
		if was != l.passing && i < fade {
			share = i
			if was {
				share = fade - i
			}
		} else if !l.passing {
			break // faded back to the filter's output, which is already there
		}
		out[i] = int16((int(mic[i])*share + int(out[i])*(fade-share)) / fade)
	}
}
