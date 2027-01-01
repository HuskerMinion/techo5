//go:build dot && lidar

package speaker

// HasLineIn is true: lidar's 3.5 mm jack doubles as a stereo line input while Output Route is Speaker.
const HasLineIn = true

// boardLineIn captures from VUL_FE (hw:0,3 "Line In Capture", 48 kHz stereo S16_LE, sharing I2S rate
// and width with DL1_FE). The mainline mt8516-amazon-lidar machine driver's DAPM "Line In" widget
// switches the codec's MFP4 output and GPIO109 mux automatically when capture opens while Output Route
// is "Speaker". ADC mute switches keep transients quiet while the capture starts and stops.
var boardLineIn = &lineInPath{
	device: 3,
	mute: []kctl{
		{name: "ADCFGA Left Mute Switch", level: 1},
		{name: "ADCFGA Right Mute Switch", level: 1},
	},
	up: []kctl{
		{name: "Output Route", value: "Speaker"},
		{name: "LO DAC Playback Switch", level: 1},
		{name: "O09 I03 Switch", level: 1},
		{name: "O10 I04 Switch", level: 1},
		{name: "IN1_L to Left Mixer Positive Resistor", value: "10 kOhm"},
		{name: "IN1_R to Right Mixer Positive Resistor", value: "10 kOhm"},
		{name: "Mic PGA Switch", level: 1},
		{name: "PGA Level Volume", level: 24}, // +12 dB (matches kernel fixup default)
	},
	unmute: []kctl{
		{name: "ADCFGA Left Mute Switch", level: 0},
		{name: "ADCFGA Right Mute Switch", level: 0},
	},
	quiet: []kctl{
		{name: "ADCFGA Left Mute Switch", level: 1},
		{name: "ADCFGA Right Mute Switch", level: 1},
	},
	unroute: []kctl{
		{name: "O09 I03 Switch", level: 0},
		{name: "O10 I04 Switch", level: 0},
		{name: "Mic PGA Switch", level: 0},
		{name: "IN1_L to Left Mixer Positive Resistor", value: "Off"},
		{name: "IN1_R to Right Mixer Positive Resistor", value: "Off"},
	},
}
