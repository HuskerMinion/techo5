//go:build dot && cannoli && brownie && !laser

package mic

import "path/filepath"

// brownieES7210Glob matches a bound Everest ES7210 converter (i2c 2-0040 on the Echo Dot 4th gen
// revisions that have one; the same chip as Amazon's es7210 driver, which names itself "es7210").
var brownieES7210Glob = "/sys/bus/i2c/drivers/es7210/*-0040"

// es7210Controls are what Fire OS's mixer_paths.xml sets for its ES profile, "normal-capture
// builtin-mic-es", written at every capture start because the converter comes up suspended after a cold
// power cycle: ADC12_SUSPEND and ADC34_SUSPEND read On (1) there, and every channel is digital silence
// (-150 dBFS and below) until both are off. Found by the reporter of techo5-dot#144, who set these by
// hand on one unit with the converter at i2c 2-0040, MAX98396 at 0-003d and AW21036 LEDs, and had all
// four microphones live with no routing change. Their values before: suspend On, PGA 3, direct gain 191.
//
// What the values mean in Amazon's es7210 driver (gpl-dot4, kernel/mediatek/4.9/sound/soc/codecs/
// es7210_snd_controls.c): PGAn_setting is the microphone boost, 4 bits at register 0x43..0x46, 3 dB a
// step, so 4 is 12 dB (3 was 9 dB). ADCn_DIRECT_GAIN is the digital gain, 8 bits at 0x1b..0x1e, 0.5 dB
// a step from -95.5 dB, so 191 is 0 dB and 192 is +0.5 dB. ADC12_SUSPEND and ADC34_SUSPEND write
// register 0x4b and 0x4c: 1 suspends the pair (0xff there, and the clocks and power gated at register
// 0x01), 0 writes 0x00 and runs it. The driver's own ADCn_MUTE controls are not used here.
var es7210Controls = []athenaControl{
	{"ADC12_SUSPEND", 0},
	{"ADC34_SUSPEND", 0},
	{"PGA1_setting", 4},
	{"PGA2_setting", 4},
	{"PGA3_setting", 4},
	{"PGA4_setting", 4},
	{"ADC1_DIRECT_GAIN", 192},
	{"ADC2_DIRECT_GAIN", 192},
	{"ADC3_DIRECT_GAIN", 192},
	{"ADC4_DIRECT_GAIN", 192},
	// The AFE routes are the AK5704 boards' (ascending, I42..I45 to O26..O29), the ones the reporter
	// left as they were.
	{"O26 I42 Switch", 1},
	{"O27 I43 Switch", 1},
	{"O28 I44 Switch", 1},
	{"O29 I45 Switch", 1},
}

// brownieES7210Kernel is cannoliKernel with the ES7210's controls. Its gain is the profile's: the TI
// converter's "Ch%d Gain A" is not on this card, so there is no gain control to set, and setBoardGain
// leaves it. The software mute needs nothing here either: no ES7210 control is a channel
// enable (athenaChannelEnable), as on the TI and AK5704 revisions, so the privacy mute is the
// microphone button, which cuts the microphones in hardware.
var brownieES7210Kernel = func() athenaKernel {
	k := cannoliKernel
	k.controls = es7210Controls
	k.gainControl = ""
	return k
}()

// brownieES7210 reports whether the ES7210 driver is bound on i2c address 0x40 of any bus.
func brownieES7210() bool {
	matches, _ := filepath.Glob(brownieES7210Glob)
	return len(matches) > 0
}
