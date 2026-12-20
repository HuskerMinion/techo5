//go:build !laser

package speaker

// Every board but the Echo 4th gen (laser) feeds the card the same interleaved stereo it mixes, so the
// hardware output has Channels lanes and expandOutput is the identity. laser overrides these in
// output_laser.go, where it opens a four-channel front end and renders three drivers through the
// vendor's tuning (or a plain crossover).
const hwOutChannels = Channels

// LaserMultiDriver is the laser-only three-driver vendor tuning; off everywhere else.
const LaserMultiDriver = false

func expandOutput(in []byte, _ int) []byte { return in }

func resetOutput() {}

// laserSetup, laserActive, laserSetVolume and laserDelayNS are the laser multi-driver hooks the shared
// player calls; they do nothing on every other board.
func laserSetup() bool                       { return false }
func laserActive() bool                       { return false }
func laserSetVolume(_ float64, _ int)         {}
func laserDelayNS() int64                     { return 0 }
