//go:build !dot && panel

package speaker

// gainOnPath is off: the Panel build plays through the host's audio server rather than an ALSA path.
// On the Dot and the Spot it is the codec's driver gain (paths_dot.go, paths_spot.go), and on athena's
// mainline kernel the amplifier's digital volume (paths_cronos.go).
const gainOnPath = false

// withSpeakerGain is seq as it is: no path here carries the Speaker gain.
func withSpeakerGain(seq []kctl, _ Output, _ int) []kctl { return seq }

// speakerGainControls is nothing: no control here carries the Speaker gain with the path.
func speakerGainControls(int) []kctl { return nil }
