package serve

import (
	"github.com/HuskerMinion/techo5/echod/internal/lib/skinpack"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// Skins from add-ons (skin1, addonapi/skin.go): an add-on's files (skin.file) and its pack (skin.pack),
// kept in RAM only, under the server's mu, and let go with its last connection. The pack is checked
// whole by skinpack.Parse as it comes, against the files put; the display reads the parsed pack
// (SkinPack), decodes its pictures off its draw path, and is told when it changes (Skin.SkinChanged).

// Skin is the display's side of add-on skins.
type Skin interface {
	// SkinChanged is the add-on's pack set, or gone (SkinPack answers false then).
	SkinChanged(id string)
	// SkinFont is whether the device has a font a pack names; a font it does not have is set aside
	// with a warning, and the pack drawn in the default font.
	SkinFont(name string) bool
}

// skinStore is one add-on's skin files and pack.
type skinStore struct {
	files map[string]*keptImage
	used  int
	pack  *skinpack.Pack
	gen   uint64 // goes up with every change, so the display decodes again
}

// SkinPacked is an add-on's parsed pack, as the display reads it, and its generation.
type SkinPacked struct {
	Pack *skinpack.Pack
	Gen  uint64
}

// SetSkin gives the server the display's side of skins; nil (a Dot) answers the skin ops unavailable.
func (s *Server) SetSkin(k Skin) {
	s.mu.Lock()
	s.skin = k
	s.mu.Unlock()
}

// skinOp answers skin.file, skin.pack and skin.clear.
func (s *Server) skinOp(a *addon, req addonapi.Request) (any, error) {
	s.mu.Lock()
	sink := s.skin
	s.mu.Unlock()
	if sink == nil {
		return nil, addonapi.Errorf(addonapi.CodeUnavailable, "this device has no screen for an add-on's skin")
	}
	switch req.Op {
	case addonapi.OpSkinFile:
		var f addonapi.SkinFile
		if err := args(req, &f); err != nil {
			return nil, err
		}
		w, h, err := addonapi.SkinFileDimensions(f.Name, f.Data)
		if err != nil {
			return nil, err
		}
		cost := addonapi.ImageCost(w, h, len(f.Data))
		s.mu.Lock()
		st := &a.skin
		if st.files == nil {
			st.files = map[string]*keptImage{}
		}
		old := st.files[f.Name]
		if old == nil && len(st.files) >= skinpack.MaxFiles {
			s.mu.Unlock()
			return nil, addonapi.Errorf(addonapi.CodeTooLarge, "a skin pack has at most %d files", skinpack.MaxFiles)
		}
		used := st.used + cost
		if old != nil {
			used -= old.cost
		}
		if used > addonapi.MaxSkinBudget {
			s.mu.Unlock()
			return nil, addonapi.Errorf(addonapi.CodeTooLarge,
				"the add-on's skin files would take %d bytes of its %d with this one (%d, its pixels at four bytes each)",
				used, addonapi.MaxSkinBudget, cost)
		}
		st.files[f.Name] = &keptImage{data: f.Data, cost: cost}
		st.used = used
		// The pack in force read the old bytes: it stays as checked until the next skin.pack.
		out := addonapi.ImageBudget{Used: st.used, Budget: addonapi.MaxSkinBudget}
		s.mu.Unlock()
		return out, nil

	case addonapi.OpSkinPack:
		var p addonapi.SkinPack
		if err := args(req, &p); err != nil {
			return nil, err
		}
		if len(p.Pack) == 0 {
			return nil, bad("a skin.pack needs its pack")
		}
		s.mu.Lock()
		files := make(map[string][]byte, len(a.skin.files))
		for n, k := range a.skin.files {
			files[n] = k.data
		}
		gen := a.skin.gen
		s.mu.Unlock()
		// Parsed outside mu (a picture's cells are decoded to check them, which takes a moment), into a
		// map of its own: the files put later do not change a pack once taken.
		pack, warnings, err := skinpack.Parse(p.Pack, files, skinpack.Options{KnownFont: sink.SkinFont})
		if err != nil {
			return nil, bad("the skin pack is refused: %v", err)
		}
		s.mu.Lock()
		if a.skin.gen != gen {
			// Cleared, or let go with the connection, while it was checked: not kept.
			s.mu.Unlock()
			return nil, addonapi.Errorf(addonapi.CodeUnavailable, "the skin's files were cleared while the pack was checked; put them and the pack again")
		}
		a.skin.pack = pack
		a.skin.gen++
		s.mu.Unlock()
		sink.SkinChanged(a.grant.ID)
		return addonapi.SkinResult{Warnings: warnings}, nil

	case addonapi.OpSkinClear:
		s.skinDrop(a)
		return nil, nil
	}
	return nil, addonapi.Errorf(addonapi.CodeUnknownOp, "there is no op %q", req.Op)
}

// skinDrop lets the add-on's pack and files go, as its last connection closes, it stops, or it clears
// them. It gives them again after hello; until then the screen wears no skin.
func (s *Server) skinDrop(a *addon) {
	s.mu.Lock()
	had := a.skin.pack != nil
	a.skin = skinStore{gen: a.skin.gen + 1}
	sink := s.skin
	s.mu.Unlock()
	if had && sink != nil {
		sink.SkinChanged(a.grant.ID)
	}
}

// SkinPack is the add-on's parsed pack, and whether it has one. The pack is never changed once kept.
func (s *Server) SkinPack(id string) (SkinPacked, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.addons[id]
	if a == nil || a.skin.pack == nil {
		return SkinPacked{}, false
	}
	return SkinPacked{Pack: a.skin.pack, Gen: a.skin.gen}, true
}
