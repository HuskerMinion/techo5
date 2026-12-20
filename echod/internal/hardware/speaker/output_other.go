//go:build !laser

package speaker

// Every board but the Echo 4th gen (laser) feeds the card the same interleaved stereo it mixes, so the
// hardware output has Channels lanes and expandOutput is the identity. laser overrides both in
// output_laser.go, where it opens a four-channel front end and splits the stereo across a crossover.
const hwOutChannels = Channels

func expandOutput(in []byte, _ int) []byte { return in }

func resetOutput() {}
