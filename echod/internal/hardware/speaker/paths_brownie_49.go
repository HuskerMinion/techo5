//go:build dot && cannoli && brownie && !laser

package speaker

// The Echo Dot 4th gen's outputs by kernel. On TECHO5's mainline 6.18 the jack is fed through GASRC3
// (paths_brownie.go); on Amazon's 4.9, here, DL2 serves the speaker (96 kHz) or the jack (48 kHz) when
// used alone, and OutputBoth keeps DL2 on the speaker (96 kHz tuned mono) while DL3 feeds the jack
// (48 kHz untuned stereo).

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

// brownieDL3Route49 routes DL3 (I20/I21) into O20/O21, the MT8512 INT ADDA codec feeding the 3.5 mm jack,
// disconnecting DL2 (I40/I41) from the codec so OutputBoth plays untuned 48 kHz stereo on the jack
// alongside DL2's 96 kHz tuned mono speaker stream. Confirmed on Echo Dot 4th gen (4.9.77, 2026-12-29):
// only I20/I21 connects DL3_FE (pcmC0D2p) to O20/O21; I22..I29 fail prepare with "no backend DAIs enabled".
var brownieDL3Route49 = []kctl{
	{name: "O20 I40 Switch", level: 0, ifPresent: true},
	{name: "O21 I41 Switch", level: 0, ifPresent: true},
	{name: "O20 I20 Switch", level: 1},
	{name: "O21 I21 Switch", level: 1},
}

// brownieDL3Off49 disconnects DL3 from INT ADDA when leaving OutputBoth.
var brownieDL3Off49 = []kctl{
	{name: "O20 I20 Switch", level: 0, ifPresent: true},
	{name: "O21 I21 Switch", level: 0, ifPresent: true},
}

// brownieBothJackFormat49 is DL3 (pcmC0D2p) at 48 kHz stereo for OutputBoth on 4.9.
var brownieBothJackFormat49 = &jackStream{
	device: 2,
	rate:   Rate,
	bits:   Bits,
	open:   brownieDL3Route49,
	close:  brownieDL3Off49,
}

// jackFormatFor returns the secondary DL3 jack stream for OutputBoth on Amazon's 4.9 kernel, and nil
// everywhere else (mainline 6.18 currently uses GASRC3 on DL2).
func jackFormatFor(out Output) *jackStream {
	if !brownieMainline() && out == OutputBoth {
		return brownieBothJackFormat49
	}
	return nil
}

// brownieInit49 is written once the stream is open, so it leaves DL2's routes to the format (formatFor):
// the speaker's written here would take the jack's down on a start with a plug in.
var brownieInit49 = []kctl{
	{name: "O04 I20 Switch", level: 0, ifPresent: true},
	{name: "O05 I21 Switch", level: 0, ifPresent: true},
}

// browniePaths49 is each output's path. The speaker's only takes the jack's down: TAS5805M boards keep the
// driver's 0 dB default (110, no control written), and MAX98396 boards set and verify their stock Dot 4
// speaker-maxim levels before clearing "Speaker Safe Mode A" (amp_brownie.go). The jack's (and Both's,
// once DL3 is open) is Fire OS's "normal-playback headphone": the line-out amplifier on, its mute let go
// last, and its extra gain (LineOut_Gain_Enable) off as Fire OS leaves it.
var browniePaths49 = map[Output][]kctl{
	OutputSpeaker:   headphoneOff,
	OutputHeadphone: brownieJackPath49,
	OutputBoth:      brownieJackPath49,
}

var brownieJackPath49 = []kctl{
	{name: "LineOut_Gain_Enable", level: 0},
	{name: "LineOut_Enable", level: 1},
	{name: "LineOut_Mute", level: 0},
}
