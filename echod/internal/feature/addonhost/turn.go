package addonhost

import (
	"log/slog"
	"slices"
	"strings"
	"sync"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/led"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hook"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi/serve"
)

// Turn styles from add-ons (turn1): the display's side, given as it starts (SetTurn), and what it reads.

// TurnSink is the display's side of add-on turn styles.
type TurnSink = serve.Turn

// TurnFrames is an add-on's pack and its frames' bytes, as the display reads them.
type TurnFrames = serve.TurnFrames

// SetTurn gives the host the display's side of turn styles, which the display does as it starts. The
// ring's side is the host's own (startTurn): a device without a screen keeps only a pack's ring look.
func (h *Host) SetTurn(t TurnSink) {
	if t != nil && !hasScreen() {
		slog.Warn("addonhost: a turn screen was given to a device without one; it is not drawn on")
		t = nil
	}
	h.turnMu.Lock()
	h.turnScreen = t
	h.turnMu.Unlock()
}

// TurnStylesChanged fires when the installed add-ons may have changed (loaded, installed, updated or
// removed), so the Turn screen select refreshes without waiting for a draw or cache expiry.
var TurnStylesChanged hook.Hook[struct{}]

// notifyTurnStyles tells the ring and the screen that the installed add-on list may have changed.
func (h *Host) notifyTurnStyles() { notifyTurnStyles() }

func notifyTurnStyles() {
	led.LooksChanged.Emit(struct{}{})
	TurnStylesChanged.Emit(struct{}{})
}

// relistOnce listens for relists once, whichever host starts first: the notice is the same for all.
var relistOnce sync.Once

// startTurn serves the turn ops on every device: frames for the screen where there is one, and the
// ring's look (hardware/led look.go), which the wake word's effect lists offer by the add-on's name.
func (h *Host) startTurn() func() {
	h.srv.NoTurnScreen = !hasScreen()
	h.srv.SetTurn(turnFanout{h})
	led.InstalledLooks = func() []led.Look {
		var out []led.Look
		for _, s := range h.TurnStyles() {
			out = append(out, led.Look{ID: s.ID, Name: s.Name})
		}
		return out
	}
	// Installed add-ons load after Restore and change on install, update or removal (addons.Feature.publish):
	// refresh both the ring's effect selects and the screen's Turn screen select whenever the list relists.
	relistOnce.Do(func() { component.Relist.Listen(func(struct{}) { notifyTurnStyles() }) })
	return func() {}
}

// turnFanout is the host as the server's turn side: each change goes to the ring and to the display.
type turnFanout struct{ h *Host }

func (f turnFanout) TurnChanged(id string) {
	f.h.ringLook(id)
	f.h.turnMu.Lock()
	t := f.h.turnScreen
	f.h.turnMu.Unlock()
	if t != nil {
		t.TurnChanged(id)
	}
}

// ringLook gives the ring the add-on's ring look as its pack has it, or takes it away.
func (h *Host) ringLook(id string) {
	tf, ok := h.srv.TurnPack(id)
	if !ok || len(tf.Pack.Ring) == 0 {
		led.DropLook(id)
		return
	}
	phases := map[string]led.LookPhase{}
	for _, name := range addonapi.RingPhases {
		r, ok := tf.Pack.Ring[name]
		if !ok {
			continue
		}
		ph := led.LookPhase{FPS: r.FPS, Once: r.Once}
		for _, f := range r.Frames {
			frame := make([]led.Color, 0, len(f))
			for _, c := range f {
				cr, cg, cb, _ := addonapi.RingColor(c) // checked as the pack was taken
				frame = append(frame, led.Color{R: cr, G: cg, B: cb})
			}
			ph.Frames = append(ph.Frames, frame)
		}
		phases[name] = ph
	}
	led.SetLook(id, phases)
}

// TurnPack is the add-on's pack and the bytes of its frames, and whether it has one now.
func (h *Host) TurnPack(id string) (TurnFrames, bool) { return h.srv.TurnPack(id) }

// TurnStyle is an installed add-on granted turn.style: a choice on the Turn screen, by the add-on's id
// and the name its listing gives it.
type TurnStyle struct {
	ID   string
	Name string
}

// TurnStyles is the installed add-ons granted turn.style, by name: there while installed, whether
// running or not, so the owner's choice stays while one restarts.
func (h *Host) TurnStyles() []TurnStyle {
	names := h.names()
	var out []TurnStyle
	for _, g := range h.grants() {
		if !slices.Contains(g.Capabilities(), addonapi.CapTurnStyle) {
			continue
		}
		name := strings.TrimSpace(addonapi.StripHidden(names[g.ID]))
		if name == "" {
			name = g.ID
		}
		out = append(out, TurnStyle{ID: g.ID, Name: name})
	}
	slices.SortFunc(out, func(a, b TurnStyle) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	return out
}
