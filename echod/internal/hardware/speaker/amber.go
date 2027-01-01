//go:build !dot && !spot && !panel

package speaker

import (
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// The Lenovo Smart Display 8 plays as the ThinkSmart View does (thinksmart.go: the q6 front end into
// the quaternary MI2S), through a TI TAS5825M that the kernel's TAS5805M driver sets up with Lenovo's
// register table from the unit. The table leaves the amplifier's own volume at 0 dB and carries
// Lenovo's limiter, and the driver's volume is not written, so the curve below is the whole range.

// amberInit is what the Smart Display 8's card is set to at start: the ThinkSmart View's route alone.
// Its Speaker Amp Master Playback Volume (thinkSmartInit) is the TAS5782M's; the TAS5825M's driver
// leaves its volume to Lenovo's table.
var amberInit = thinkSmartRoutes

// amberSpeakerCurve is the speaker's volume curve on the Smart Display. The common curve's first step,
// -45 dB, was too loud for a quiet room at night (2026-12-21): the bottom nine steps go down to -60 dB
// instead, evenly, and from step 10 the curve is the common one.
var amberSpeakerCurve = [VolumeSteps + 1]float64{
	-90, -60, -56.8, -53.7, -50.5, -47.3, -44.2, -41, -37.8, -34.7,
	-31.5, -30, -28.5, -27, -25.5, -24, -22.8, -21.6, -20.4, -19.2,
	-18, -16.8, -15.6, -14.4, -13.2, -12, -10.8, -9.6, -8.4, -7.2, -6,
}

// boardOutputLate is, on the Smart Display 8, what the sound goes through after the card's ring that
// the card's delay does not count: the Qualcomm audio DSP's buffers (q6asm, q6adm, the AFE) and the
// TAS5825M's own processing. The software echo reference is stamped that much later. Measured
// 2026-12-25 with pink noise from the speaker: the microphones heard it 979 samples at 16 kHz (61 ms)
// after the reference, which is read Lead (5 ms) early on purpose, so 56 ms the delay readings did not
// see. Without it the echo sat at the far end of the canceller's 64 ms of taps, and it took 0 to 5 dB
// off a reply.
var boardOutputLate = func() time.Duration {
	if layout.Amber() {
		return 56 * time.Millisecond
	}
	return 0
}()

func init() {
	if layout.Amber() {
		volumeCurves[OutputSpeaker] = amberSpeakerCurve
	}
}
