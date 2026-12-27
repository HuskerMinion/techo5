//go:build !dot && !spot && !panel

package mic

import (
	"errors"
	"fmt"
	"log/slog"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// The Lenovo Smart Display 7's two microphones are analog ones behind a TLV320 converter, on the AFE's TDM
// capture, hw:0,1, as on the Smart Clock: Lenovo's audio_mapping.xml puts the built-in microphone on
// TDM_IN_BUS. (They were first taken for digital ones on the codec's own DMIC input, hw:0,2, which only
// ever read a fixed offset: nothing is wired to it.)
//
// The clock's /init sets its converter up; here TECHO5 does it (ivy_adc.go), so no boot script has to
// change, and a converter that lost its setup can be woken again.
//
// How wide the samples are is the table's to say (ivyMicBits), and Lenovo's two firmwares differ. The
// factory one has the converter send each channel as 16 bits, one right behind the other: S16_LE. In a
// 32-bit slot both land in the first channel, the second microphone cut to its top byte, and the second
// channel reads zero (measured on a unit 2026-12-24; in S16_LE both channels are live and level with each
// other). The retail one's setup is the Smart Clock's but for two gain registers: 32-bit I2S, S32_LE. In
// that one both channels are live too, and level with each other (measured with the retail kernel, 2026-12-27).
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
		ivyKernel.setTable(ivyTable())
		boardKernel = &ivyKernel
	}
}

// setTable takes the samples' width from the converter's table. Without a table that can be read the
// kernel keeps the factory firmware's 16 bits: the converter is not set up then, and the log says why.
func (k *athenaKernel) setTable(table []byte, err error) {
	if err != nil {
		return
	}
	bits, err := ivyMicBits(table)
	if err != nil {
		slog.Error("ivy: the microphones' format is not known", "err", err)
		return
	}
	k.micBits, k.micFull = bits, float32(uint32(1)<<(bits-1))
}

// ivyMicBits is the sample width a setup table gives the converter: the TLV320's audio interface register
// (page 0, 0x1b), whose bits 5 and 4 are the word length. Only the two formats Lenovo's firmwares use are
// known: 16 bits in DSP mode, and 32 in I2S.
func ivyMicBits(table []byte) (int, error) {
	page, format, found := byte(0), byte(0), false
	for i := 0; i+1 < len(table); i += 2 {
		switch {
		case table[i] == 0:
			page = table[i+1]
		case page == 0 && table[i] == 0x1b:
			format, found = table[i+1], true
		}
	}
	switch {
	case !found:
		return 0, errors.New("the table does not set the converter's audio interface")
	case format>>4 == 0x4: // DSP, 16 bits
		return 16, nil
	case format>>4 == 0x3: // I2S, 32 bits
		return 32, nil
	}
	return 0, fmt.Errorf("the table sets the audio interface to %#02x, which is neither firmware's", format)
}
