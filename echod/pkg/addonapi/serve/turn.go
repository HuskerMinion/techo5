package serve

import (
	"slices"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// Turn styles from add-ons (turn1, addonapi/turn.go): an add-on's frames (turn.frame) and its pack
// (turn.pack), kept in RAM only, under the server's mu, and let go with its last connection. The
// display reads the pack and the frames' bytes (TurnPack), decodes them off its draw path once, and
// is told when they change (Turn.TurnChanged).

// Turn is the display's side of add-on turn styles.
type Turn interface {
	// TurnChanged is the add-on's pack set, or gone with its frames (TurnPack answers false then).
	TurnChanged(id string)
}

// turnStore is one add-on's frames and pack.
type turnStore struct {
	frames map[string]*keptImage
	used   int
	pack   *addonapi.TurnPack
	gen    uint64 // goes up with every change, so the display decodes again
}

// TurnFrames is a pack and the bytes of every frame it names, by name, with a key that names each
// frame's bytes (the same bytes, the same key), as the display reads them.
type TurnFrames struct {
	Pack   addonapi.TurnPack
	Frames map[string]TurnFrameBytes
	Gen    uint64
}

// TurnFrameBytes is one frame's bytes and their key. The bytes are never changed once kept.
type TurnFrameBytes struct {
	Data []byte
	Key  string
}

// SetTurn gives the server the display's side of turn styles; nil (a Dot, for now) answers the turn
// ops unavailable.
func (s *Server) SetTurn(t Turn) {
	s.mu.Lock()
	s.turn = t
	s.mu.Unlock()
}

// turnOp answers turn.frame, turn.pack and turn.clear.
func (s *Server) turnOp(a *addon, req addonapi.Request) (any, error) {
	s.mu.Lock()
	sink := s.turn
	s.mu.Unlock()
	if sink == nil {
		return nil, addonapi.Errorf(addonapi.CodeUnavailable, "this device has no turn screen for an add-on's look")
	}
	switch req.Op {
	case addonapi.OpTurnFrame:
		var f addonapi.TurnFrame
		if err := args(req, &f); err != nil {
			return nil, err
		}
		if !addonapi.ValidName(f.Name) {
			return nil, bad("a turn frame's name %q is not a name (lowercase letters, digits and underscores, starting with a letter)", f.Name)
		}
		w, h, err := addonapi.TurnFrameDimensions(f.Data)
		if err != nil {
			return nil, err
		}
		cost := addonapi.ImageCost(w, h, len(f.Data))
		if s.NoTurnScreen {
			// Nothing on this device draws it: checked as any device checks it, and let go.
			return addonapi.ImageBudget{Budget: addonapi.MaxTurnBudget}, nil
		}
		s.mu.Lock()
		st := &a.turn
		if st.frames == nil {
			st.frames = map[string]*keptImage{}
		}
		old := st.frames[f.Name]
		if old == nil && len(st.frames) >= addonapi.MaxTurnFrames {
			s.mu.Unlock()
			return nil, addonapi.Errorf(addonapi.CodeTooLarge, "an add-on may have put %d turn frames at once", addonapi.MaxTurnFrames)
		}
		used := st.used + cost
		if old != nil {
			used -= old.cost
		}
		if used > addonapi.MaxTurnBudget {
			s.mu.Unlock()
			return nil, addonapi.Errorf(addonapi.CodeTooLarge,
				"the add-on's turn frames would take %d bytes of its %d with this one (%d, its pixels at four bytes each)",
				used, addonapi.MaxTurnBudget, cost)
		}
		st.frames[f.Name] = &keptImage{data: f.Data, cost: cost, key: imageKey(a.grant.ID, "t", f.Data)}
		st.used = used
		out := addonapi.ImageBudget{Used: st.used, Budget: addonapi.MaxTurnBudget}
		// A frame the pack shows changed: the display decodes again.
		changed := st.pack != nil && containsName(st.pack.Names(), f.Name)
		if changed {
			st.gen++
		}
		s.mu.Unlock()
		if changed {
			sink.TurnChanged(a.grant.ID)
		}
		return out, nil

	case addonapi.OpTurnPack:
		var p addonapi.TurnPack
		if err := args(req, &p); err != nil {
			return nil, err
		}
		s.mu.Lock()
		st := &a.turn
		has := func(n string) bool { return s.NoTurnScreen || st.frames[n] != nil }
		if err := addonapi.ValidTurnPack(&p, has); err != nil {
			s.mu.Unlock()
			return nil, err
		}
		st.pack = &p
		st.gen++
		s.mu.Unlock()
		sink.TurnChanged(a.grant.ID)
		return nil, nil

	case addonapi.OpTurnClear:
		s.mu.Lock()
		had := a.turn.pack != nil || len(a.turn.frames) > 0
		a.turn = turnStore{gen: a.turn.gen + 1}
		s.mu.Unlock()
		if had {
			sink.TurnChanged(a.grant.ID)
		}
		return nil, nil
	}
	return nil, addonapi.Errorf(addonapi.CodeUnknownOp, "there is no op %q", req.Op)
}

// turnDrop lets the add-on's pack and frames go, as its last connection closes or it stops. It gives
// them again after hello; until then its turns look Classic.
func (s *Server) turnDrop(a *addon) {
	s.mu.Lock()
	had := a.turn.pack != nil || len(a.turn.frames) > 0
	a.turn = turnStore{gen: a.turn.gen + 1}
	sink := s.turn
	s.mu.Unlock()
	if had && sink != nil {
		sink.TurnChanged(a.grant.ID)
	}
}

// TurnPack is the add-on's pack and the bytes of the frames it names, and whether it has one.
func (s *Server) TurnPack(id string) (TurnFrames, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.addons[id]
	if a == nil || a.turn.pack == nil {
		return TurnFrames{}, false
	}
	out := TurnFrames{Pack: *a.turn.pack, Frames: map[string]TurnFrameBytes{}, Gen: a.turn.gen}
	for _, n := range a.turn.pack.Names() {
		if k := a.turn.frames[n]; k != nil {
			out.Frames[n] = TurnFrameBytes{Data: k.data, Key: k.key}
		}
	}
	return out, true
}

// TurnUsed is how much of addonapi.MaxTurnBudget the add-on's frames take now.
func (s *Server) TurnUsed(id string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if a := s.addons[id]; a != nil {
		return a.turn.used
	}
	return 0
}

func containsName(list []string, s string) bool { return slices.Contains(list, s) }
