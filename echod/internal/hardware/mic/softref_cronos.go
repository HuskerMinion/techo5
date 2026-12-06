//go:build !dot && !spot && !panel

package mic

import (
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/echoref"
)

// The 1st gen Echo Show 5's playback loopback cannot be canceled against above the bass. The FPGA
// that packs it beside the microphones brings it down to 16 kHz without filtering it first, so
// everything the speaker was sent between 8 and 24 kHz folds back under 8 kHz: the loopback carries
// as much at 7.9 kHz as at 2 kHz, where the microphones hear the music fall away. Measured on a unit
// with music at a normal listening level, the loopback's coherence with the microphones was 0.93 at
// 150-300 Hz and under 0.06 from 1.2 to 4 kHz, so the canceller took 15 dB of music off the bass and
// nothing at all off the band a wake word is heard in.
//
// So on checkers the reference is the one made in software from what the speaker sent (lib/echoref),
// put where the loopback was, and nothing past the capture knows the difference. On the same music it
// took 17 dB off 0.6-1.2 kHz and 5 to 7 dB off 1.2-8 kHz, where the loopback took 0 to 3.5, and with
// the same music at the same volume the wake word was heard 8 times in two minutes where it had been
// heard twice.
//
// The 2nd gen Show 5 (cronos) and the 1st gen Show 8 (crown) read theirs through the same FPGA and
// fold the same way: a 10 kHz tone played reaches the loopback at 6 kHz and a 13 kHz one at 3 kHz
// (crown #764, cronos #806), so they take the software reference too.

// withSoftRef is c, with the software reference in place of its loopback where the board wants that.
func withSoftRef(c capture) capture {
	d, ok := c.(delayedCapture)
	if !(layout.Show5() || layout.Crown()) || !ok || Refs != 2 {
		return c
	}
	echoref.Use(true)
	echoref.Rejoin()
	return &softRefCapture{delayedCapture: d, clock: echoref.NewClock(Rate)}
}
