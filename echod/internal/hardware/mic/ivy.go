//go:build !dot && !spot && !panel

package mic

import "github.com/HuskerMinion/techo5/echod/internal/layout"

// The Lenovo Smart Display 7's two microphones are analog ones behind a TLV320 converter, on the AFE's TDM
// capture, hw:0,1, as on the Smart Clock: Lenovo's audio_mapping.xml puts the built-in microphone on
// TDM_IN_BUS. (They were first taken for digital ones on the codec's own DMIC input, hw:0,2, which only
// ever read a fixed offset: nothing is wired to it.)
//
// The clock's /init sets its converter up; here TECHO5 does it (ivy_adc.go), so no boot script has to
// change, and a converter that lost its setup can be woken again.
//
// The samples are S16_LE, not the clock's S32_LE: this unit's table has the converter send each channel
// as 16 bits, one right behind the other. In a 32-bit slot both land in the first channel, the second
// microphone cut to its top byte, and the second channel reads zero (measured on a unit 2026-12-24; in
// S16_LE both channels are live and level with each other).
//
// No boost: a quiet room read about -69 dBFS and claps beside the display peaked at -4, so any gain here
// would clip a loud sound. The leveler makes up the rest.
var ivyKernel = athenaKernel{
	micDevice:   1,
	micChannels: 2,
	micBits:     16,
	micFull:     1 << 15,
	refDevice:   -1,
	softRef:     true,
	micRates:    []int{48000},
	micPeriods:  8,
	before:      ivyWakeAtOpen,
	heard:       ivyWatch.heard,
}

func init() {
	if layout.Ivy() {
		boardKernel = &ivyKernel
	}
}
