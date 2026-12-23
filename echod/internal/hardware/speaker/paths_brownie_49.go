//go:build dot && cannoli && brownie && !laser

package speaker

// The Echo Dot 4th gen's outputs by kernel. On TECHO5's mainline 6.18 the jack is fed through GASRC3
// (paths_brownie.go); on Amazon's 4.9, here, DL2 goes to the speaker's back end or to the codec, one at a time.

// byKernel is on618 on TECHO5's mainline kernel, and on49 on Amazon's.
func byKernel[T any](on618, on49 T) T {
	if brownieMainline() {
		return on618
	}
	return on49
}

var (
	initSequence = byKernel(brownieInit618, brownieInit49)
	pathSequence = byKernel(browniePaths618, browniePaths49)
)

// brownieSpeakerRoute49 routes DL2 (I40/I41) into eTDM2 (O04/O05), and out of the jack's codec.
var brownieSpeakerRoute49 = []kctl{
	{name: "O20 I40 Switch", level: 0, ifPresent: true},
	{name: "O21 I41 Switch", level: 0, ifPresent: true},
	{name: "O04 I40 Switch", level: 1},
	{name: "O05 I41 Switch", level: 1},
}

// brownieJackRoute49 routes DL2 into O20/O21 instead, the AFE's INT ADDA output: the MT8512's own codec,
// whose line out is the 3.5 mm jack. Fire OS plays the jack out of DL3 into the same two outputs
// (mixer_paths.xml, "normal-playback headphone"). The speaker's route is off, since its back end is held
// at 96 kHz and the codec takes 48 at most.
var brownieJackRoute49 = []kctl{
	{name: "O04 I40 Switch", level: 0},
	{name: "O05 I41 Switch", level: 0},
	{name: "O20 I40 Switch", level: 1},
	{name: "O21 I41 Switch", level: 1},
}

// brownieInit49 is written once the stream is open, so it leaves DL2's routes to the format (formatFor):
// the speaker's written here would take the jack's down on a start with a plug in.
var brownieInit49 = []kctl{
	{name: "O04 I20 Switch", level: 0, ifPresent: true},
	{name: "O05 I21 Switch", level: 0, ifPresent: true},
}

// browniePaths49 is each output's path. The speaker's only takes the jack's down: TAS5805M boards keep the
// driver's 0 dB default (110, no control written), and MAX98396 boards set and verify their stock Dot 4
// speaker-maxim levels before clearing "Speaker Safe Mode A" (amp_brownie.go). The jack's is Fire OS's
// "normal-playback headphone": the line-out amplifier on, its mute let go last, and its extra gain
// (LineOut_Gain_Enable) off as Fire OS leaves it.
var browniePaths49 = map[Output][]kctl{
	OutputSpeaker:   headphoneOff,
	OutputHeadphone: brownieJackPath49,
	OutputBoth:      headphoneOff,
}

var brownieJackPath49 = []kctl{
	{name: "LineOut_Gain_Enable", level: 0},
	{name: "LineOut_Enable", level: 1},
	{name: "LineOut_Mute", level: 0},
}
