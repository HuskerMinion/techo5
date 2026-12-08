package main

import (
	"fmt"
	"strings"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// fakeTone is the fake's side of add-on tone filters (serve.Tone, sound1, #927): it logs the
// peaking filters the add-on set, or that they were cleared, on every family (including dots).
type fakeTone struct{ d *fake }

func (f fakeTone) SetTone(filters []addonapi.ToneFilter) {
	if len(filters) == 0 {
		f.d.say("tone filters cleared (flat)")
		return
	}
	parts := make([]string, len(filters))
	for i, fl := range filters {
		parts[i] = fmt.Sprintf("%g Hz %+g dB Q=%g", fl.FreqHz, fl.GainDB, fl.Q)
	}
	f.d.say("tone filters set (%d): %s", len(filters), strings.Join(parts, ", "))
}
