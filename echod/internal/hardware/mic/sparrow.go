//go:build !dot && !spot && !panel

package mic

import "github.com/HuskerMinion/techo5/echod/internal/layout"

// The Lenovo Smart Clock's two microphones are on the AFE's TDM capture, hw:0,1 (TDM_Capture), two
// channels of S32_LE at 48 kHz, brought down to 16 kHz. Its DL1_AWB_Record (hw:0,3) does not open on
// Lenovo's kernel ("no BE found for DL Capture"), so the echo reference is the software one, made from
// what the speaker sent (lib/echoref).
var sparrowKernel = athenaKernel{
	micDevice:   1,
	micChannels: 2,
	micFull:     1 << 31,
	refDevice:   -1,
	softRef:     true,
	micRates:    []int{48000},
	micPeriods:  8,
}

func init() {
	if layout.Sparrow() {
		boardKernel = &sparrowKernel
	}
}
