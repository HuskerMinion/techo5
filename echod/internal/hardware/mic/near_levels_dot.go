//go:build dot && !donut && !cannoli && !lidar && !iris && !octave

package mic

import (
	"math"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// The near-voice levels of the Echo Dot 2 (biscuit). The Echo 2nd gen (radar) shares this build, the
// four converters, their gain and the average of seven microphones the canceller runs on
// (device_dot.go), and keeps the generic levels all the same (boardNear).
//
// The generic levels were set on Echo Shows and an Echo Dot 3rd gen, where a quiet voice across the
// room reads -46 to -51 dBFS at the canceller and a quiet room -51 to -65. An Echo Dot 2 hears the
// same things 12 dB or more lower, so on a call a voice in the room never counted as one, and every
// wake word said while the far end talked was dropped as the far end's (#948). What was measured:
//
//   - A quiet room is -72 to -74 dBFS: mic_dbfs as the canceller starts with the playback still under
//     the microphones' floor, -72.6 on our Echo Dot 2 (2026-12-11) and -72.3, -73.1 and -74 in the
//     reporter's logs. techo5-dot docs/microphones.md has the average of seven at -78.7 with the ring
//     dark and about 8 dB over that with it lit.
//   - "Hey Alfred" said 1 to 2 m from our unit, with the call too quiet to matter (volume step 5, the
//     reference at -45 dBFS), came out of the canceller at -52 dBFS over the word's 400 ms and -56 in
//     the frame the word was reported in. The reporter's unit: -53 to -57 with the reference under
//     -37 dBFS. The generic bar is 10 dB over a floor that goes no lower than -64, so -54 at best:
//     failed=room_floor, or min_out under -58.
//   - The speaker reaches the microphones 34 dB under the reference (the card's loopback, taken ahead
//     of the codec's analog gain, so the same at every volume step): the volume sweep of 2026-09-15 in
//     docs/microphones.md has the echo at -66, -61, -55 and -49 dBFS for a reference at -33, -27, -21
//     and -15, and the log lines of #948 agree (what the filter took off, est_win_dbfs, against
//     tail_ref_dbfs at volume step 30: -39, -36, -37 and -37 dB on our unit). No board in the generic
//     set is like that: nearOverRef allows for an echo 24 dB over the reference, and a voice here
//     would have had to read 30 dB over a reference that is itself 34 dB over its own echo.
const (
	// dotNearMinFloorMS is the lowest the room floor may go, about -76 dBFS: 12 dB under the generic
	// -64, which puts it just under the quiet rooms measured (-72 to -74) and inside the range the
	// microphones reach (-79 with the ring dark). With nearOverFloor a voice has to read -66 in the
	// quietest room and -63 in the rooms measured, which the -52 to -57 above clears by 6 to 11 dB.
	// A muted microphone (digital zeros) still cannot pull the floor under it.
	dotNearMinFloorMS = 2.5e-8 * 32768 * 32768

	// dotNearMinMS is the least output that counts as a voice, about -70 dBFS: the generic -58 moved
	// by the same 12 dB, so it stays 6 dB over the lowest floor and under the lowest floor bar, as
	// there. It is also the least the microphone must carry for a frame to count toward the
	// convergence latch: at the generic -58 only an echo from a reference over -24 dBFS (-58 + 34)
	// counted, so at an ordinary call volume the filter was never taken as converged however well it
	// canceled, and the check stayed on the unconverged bar for good. At -70 the echo counts from a
	// reference of -36 dBFS up, which is where it clears the room's floor and the filter has something
	// to learn (11 dB taken off at -33 in the volume sweep). The leak is learned from the same level.
	dotNearMinMS = 1e-7 * 32768 * 32768

	// dotNearOverRef is the unconverged bar on the Echo Dot 2's own speaker: the output must be over
	// the reference less 28 dB (a power ratio of 0.0016). That is the measured coupling of -34 dB plus
	// 6 dB, the most a single frame of what the filter took off stood over the average in our log
	// (-28 dB against the reference's recent peak, which with the 400 ms window is what the bar is
	// taken from; the windows themselves read -36 to -39). The far end alone, uncanceled, is 6 dB
	// short of it over the window at every volume, and has to clear it in the window and in two
	// frames running.
	//
	// What it lets through cold is a voice over a quiet call: -53 dBFS clears it with the reference's
	// peaks under -25 dBFS, where the echo (-59 and less) is near the room's floor and the filter has
	// little to converge on. At the loudest steps (reference -15 dBFS, the echo at -49) a voice at
	// -55 is under the echo itself and no bar that keeps the far end out can pass it: that stays the
	// edge it was.
	dotNearOverRef = 0.0016

	// dotNearEchoOverRef is the bar a converged filter's output must clear as well: the reference
	// less 31 dB (0.0008), the uncanceled echo's own level and 3 dB for one unit against another.
	// The generic levels have no such bar, having no coupling to take it from; on this board their
	// absolute levels (-58 and -54 dBFS at the least) stood in for one up to a reference of about
	// -15 dBFS. With the levels 12 dB lower nothing did: replayed through the filter
	// (near_levels_dot_test.go), a louder far-end word, or the talk right after a chime, came out 4
	// to 11 dB under the filter's estimate where the learned leak expected 12 to 18, and counted as
	// a voice at -55 to -61 dBFS. Such a residual is never over the echo it is left of, so this bar
	// holds it out, at the price of the loud calls: converged or not, a voice at -55 dBFS is heard
	// up to a reference whose peaks are at about -24 dBFS, not over it.
	dotNearEchoOverRef = 0.0008
)

// dotNearGainDB is the analog gain every level above was measured at: the default, which the docs'
// captures ran at. Our unit's setting was not read on 2026-12-11; its echo reads what the captures' did
// (-49 to -54 dBFS for a reference at -12 to -15), so it was at or near it.
const dotNearGainDB = config.DefaultMicGain

// boardNear is the levels above, moved with the analog gain: the converters' gain is ahead of
// everything the canceller sees, so the room, a voice and the speaker's echo read a dB higher for
// every dB over dotNearGainDB, and the reference, which is digital, stays where it was. Left where they
// are, a gain turned up 12 dB would put the far end's echo on the unconverged bar.
//
// They hold on the Echo Dot 2's own speaker with its card's loopback as the reference, which is what
// they were measured on (ownSpeaker). The Echo 2nd gen shares the microphones but has another speaker
// and amplifier, whose echo was 17 dB over its loopback (softref_radar.go) where the Echo Dot 2's is 34
// under, and the software reference, with no measurement of a voice or of the echo against it; and the
// headphone jack drives a speaker of any loudness. Without an echo level to hold a converged filter's
// residual to, the lower floor would let the far end by, so both keep the generic levels whole
// (canceller.levels) until they are measured.
func boardNear(gainDB int) nearLevels {
	g := math.Pow(10, float64(gainDB-dotNearGainDB)/10)
	return nearLevels{
		minMS:       dotNearMinMS * g,
		minFloorMS:  dotNearMinFloorMS * g,
		overRef:     dotNearOverRef * g,
		echoOverRef: dotNearEchoOverRef * g,
		ownSpeaker:  true,
	}
}
