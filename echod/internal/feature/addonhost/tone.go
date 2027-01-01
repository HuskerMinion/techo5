package addonhost

import (
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/internal/lib/asp"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi/serve"
)

// Add-on tone shaping ("sound1", #927): wires pkg/addonapi/serve's tone sink directly to the
// device's speaker player on every device (Shows, Spot and Dots). Filters live in RAM only and are
// applied in the speaker's tuning right after the listener's Bass and Treble shelves; nothing is
// written to eMMC.

type speakerTone struct{}

func (speakerTone) SetTone(filters []addonapi.ToneFilter) {
	if len(filters) == 0 {
		speaker.Get().SetAddonTone(nil)
		return
	}
	peaks := make([]asp.Peak, len(filters))
	for i, f := range filters {
		peaks[i] = asp.Peak{FreqHz: f.FreqHz, GainDB: f.GainDB, Q: f.Q}
	}
	speaker.Get().SetAddonTone(peaks)
}

// startTone hooks the server's sound.tone sink to the device's speaker.
func (h *Host) startTone() {
	h.srv.SetTone(speakerTone{})
}

// SetTone overrides the server's sound.tone sink (used by tests).
func (h *Host) SetTone(t serve.Tone) { h.srv.SetTone(t) }

// ToneOwner is the id of the add-on currently holding sound.tone, or "" when none does.
func (h *Host) ToneOwner() string { return h.srv.ToneOwner() }
