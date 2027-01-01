//go:build dot && cannoli && !churro && !laser

package mic

import (
	"fmt"
	"log/slog"
	"math"
	"path/filepath"

	"github.com/HuskerMinion/techo5/echod/internal/lib/alsa"
)

// cannoliAKMGlob matches a bound AK5704 converter on any I2C bus (2-0010 on Dot 4, 4-0010 on Dot 5
// stock 5.4, 3-0010 on Dot 5 mainline 6.12).
var cannoliAKMGlob = "/sys/bus/i2c/drivers/ak5704/*-0010"

// ak5704ChipControls are the AK5704's own setup controls, shared by Dot 4 (brownie) and Dot 5 (cannoli)
// AK5704 boards. Each board appends its own AFE interconnect switches (O26..O29).
var ak5704ChipControls = []athenaControl{
	{"AK5704 Pull-down Disable bits PSW0N", 1},
	{"AK5704 Pull-down Disable bits PSW1N", 1},
	{"AK5704 Pull-down Disable bits PSW2N", 1},
	{"AK5704 Clock Mode Select", 2}, // MKCI PLL Mode
	{"AK5704 SDTO Data Length", 2},  // 32-bit Linear
	{"AK5704 TDM Mode Select", 1},   // TDM128
	{"AK5704 ADC1A Enable", 1},
	{"AK5704 ADC1B Enable", 1},
	{"AK5704 ADC2A Enable", 1},
	{"AK5704 ADC2B Enable", 1},
	{"AK5704 SDTO1 MUX", 0}, // ADC1
	{"AK5704 SDTO2 MUX", 0}, // ADC2
}

// ak5704Controls returns the shared AK5704 setup controls followed by the board's AFE route switches.
func ak5704Controls(routes ...athenaControl) []athenaControl {
	out := make([]athenaControl, 0, len(ak5704ChipControls)+len(routes))
	out = append(out, ak5704ChipControls...)
	return append(out, routes...)
}

// ak5704Kernel clones base for an AK5704 board, using controls and leaving gain to akmGain.
func ak5704Kernel(base athenaKernel, controls []athenaControl) athenaKernel {
	base.controls = controls
	base.gainControl = ""
	return base
}

// cannoliAKM reports whether the AK5704 driver is bound on any I2C bus.
func cannoliAKM() bool {
	matches, _ := filepath.Glob(cannoliAKMGlob)
	return len(matches) > 0
}

// setBoardGain sets the converter's gain per microphone (athenaGain on the TLV320ADC5140, akmGain on
// the AK5704), on the card the converter is linked to, the speaker's (captureDevice gives Card).
func setBoardGain(m *alsa.Mixer, db int) bool {
	if athenaRunning() == &cannoliAKMKernel {
		akmGain(m, db)
		return true
	}
	// No gain control on the card (the Everest ES7210 revision's, es7210_brownie.go): the profile's
	// gain stands.
	if athenaRunning().gainControl == "" {
		return true
	}
	athenaGain(m, db)
	return true
}

// akmSteps splits db into the AK5704's amplifier (3 dB steps, 0..15) and digital volume (0.375 dB
// steps, 145 = 0 dB).
func akmSteps(db int) (amp, digital uint32) {
	total := float64(db)
	a := min(max(math.Floor(total/3), 0), 15)
	d := min(max(145+math.Round((total-3*a)/0.375), 0), 255)
	return uint32(a), uint32(d)
}

// akmLouderDB is how much higher the level of an AK5704 board is than that of a TLV320ADC5140 board at the
// same gain. Fire OS's mixer_paths.xml, on the Dot 4 and the Dot 5, sets 14 dB on the TLV320ADC5140 and
// 4.875 dB on the AK5704. The nearest-device score (standout.go) rises with the level, so without this an
// AK5704 unit can win over a nearer TLV320ADC5140 unit.
const akmLouderDB = 9

// akmGain sets the AK5704's four inputs to db less akmLouderDB (akmSteps). Each value is clamped to the
// range of its control.
func akmGain(m *alsa.Mixer, db int) {
	amp, digital := akmSteps(db - akmLouderDB)
	for _, in := range []string{"1A", "1B", "2A", "2B"} {
		for _, w := range []struct {
			name string
			v    uint32
		}{{"AK5704 MIC Amp Gain " + in, amp}, {"AK5704 Input Digital Volume " + in, digital}} {
			c, err := m.Lookup(w.name)
			if err != nil {
				slog.Warn("athena: mixer control not on this unit", "control", w.name)
				continue
			}
			if err := m.Set(c, akmClamp(c, w.v)); err != nil {
				slog.Error("setting the microphone gain failed", "control", w.name, "err", err)
				return
			}
		}
	}
	slog.Info("microphone gain", "db", db, "converter", "ak5704", "amp_db", fmt.Sprint(3*amp), "digital", digital)
}

// akmClamp holds v to c's range, as athenaGain does.
func akmClamp(c alsa.Control, v uint32) uint32 {
	if c.Max > c.Min {
		return uint32(min(max(int64(v), c.Min), c.Max))
	}
	return v
}
