//go:build !dot && !spot && !panel

package mic

// amberMainlineKernel is the Smart Display 8's: the ThinkSmart View's card and routes
// (thinkSmartKernel, the same codec, front end and two DMIC lines), with the decimators' digital volume
// at 108 (+24 dB), where Lenovo's own mixer_paths.xml for the Smart Display 8 has it, instead of the
// ThinkSmart's 115. The gain is digital, after the converter: the seven more decibels raise the
// room and the voice alike, and the leveler took them back off (measured 2026-12-25: 16 to 17 dB of
// leveling at 108, 7 at 115). What they did cost was headroom: at 115 a sharp sound by the side pair
// clipped at 0 dBFS, and the wake word fired three times out of three at 108 against once out of
// several at 115, the same voice.
var amberMainlineKernel = func() athenaKernel {
	k := thinkSmartKernel
	k.controls = make([]athenaControl, len(thinkSmartKernel.controls))
	for i, c := range thinkSmartKernel.controls {
		if c.name == "TX1 Digital Volume" || c.name == "TX2 Digital Volume" {
			c.value = 108
		}
		k.controls[i] = c
	}
	return k
}()
