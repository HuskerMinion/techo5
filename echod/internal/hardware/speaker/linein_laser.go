//go:build dot && cannoli && brownie && laser

package speaker

// HasLineIn is true: the Echo 4th gen's jack is an input too, as Fire OS had it.
const HasLineIn = true

// boardLineIn is Fire OS's "normal-capture line-in": the line-out amplifier off, the socket turned to an
// input, the input's power on, the codec's converter (INT ADDA, I60 and I61) into O14 and O15 with 10 dB
// in front of it, and the mute let go last.
//
// O14 and O15 reach one capture front end only, UL3 (mt-snd-card's device 5), and that with its mux on
// the interconnect. UL3 has its own memory interface and interrupt, so it runs beside the microphones'
// UL9, whose outputs (O26 to O33) nothing here writes. The converter takes 8, 16, 32 or 48 kHz. UL3
// counts its frames on the AFE's timing, which DLM and the speaker's eTDM2 use too, so what comes in and
// what goes out keep the same pace.
var boardLineIn = &lineInPath{
	device: 5,
	mute:   []kctl{{name: "Line_InOut_Mute", level: 1}},
	up: []kctl{
		{name: "LineOut_Enable", level: 0},
		{name: "LineOut_Direction_Select", level: 0},
		{name: "LineIn_Power_Enable", level: 1},
		{name: "UL3 Mux", value: "Interconn", ifPresent: true},
		{name: "O14 I60 Switch", level: 1},
		{name: "O15 I61 Switch", level: 1},
		{name: "Audio_PGA1_Setting", value: "10dB"},
		{name: "Audio_PGA2_Setting", value: "10dB"},
	},
	unmute: []kctl{{name: "Line_InOut_Mute", level: 0}},
	quiet: []kctl{
		{name: "Line_InOut_Mute", level: 1},
		{name: "LineIn_Power_Enable", level: 0},
	},
	unroute: []kctl{
		{name: "O14 I60 Switch", level: 0},
		{name: "O15 I61 Switch", level: 0},
	},
}
