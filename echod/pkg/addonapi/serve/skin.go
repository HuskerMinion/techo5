package serve

import (
	"bytes"
	"time"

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

	// The pack in force as it came, what the device set aside of it, and filesGen as it was then
	// (filesGen goes up with every file put): the same pack given again, nothing put since, is
	// answered as it was without being checked again.
	json     []byte
	warnings []string
	filesGen uint64
	packGen  uint64
	// checking is a pack being checked now; packAt when the last one began to be. drops counts the
	// times all was let go (skinDrop), so a file or pack checked across one is not kept.
	checking bool
	packAt   time.Time
	drops    uint64
}

// skinPackEvery is how often an add-on's skin pack is checked: each is checked whole and, taken, has
// its pictures decoded again on the screen, so one given over and over by a loop is refused for this
// long after the last was checked (rate_limited), and neither is kept busy.
const skinPackEvery = time.Second

// skinNow is the clock for skinPackEvery; a variable, for tests.
var skinNow = time.Now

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
	s.mu.Lock()
	drops := a.skin.drops
	s.mu.Unlock()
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
		if len(a.conns) == 0 || a.skin.drops != drops {
			// Cleared, or its last connection closed, while the file was checked: not kept.
			s.mu.Unlock()
			return nil, addonapi.Errorf(addonapi.CodeUnavailable, "the skin was cleared while the file was checked; put it again")
		}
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
		st.filesGen++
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
		st := &a.skin
		if st.checking {
			// Even the pack in force again: the one being checked may yet take its place.
			s.mu.Unlock()
			return nil, addonapi.Errorf(addonapi.CodeBusy, "a skin pack of this add-on's is being checked; give the next when it is answered")
		}
		if st.pack != nil && st.filesGen == st.packGen && bytes.Equal(st.json, p.Pack) {
			// The pack in force, again: nothing to check or draw anew.
			out := addonapi.SkinResult{Warnings: st.warnings}
			s.mu.Unlock()
			return out, nil
		}
		if wait := skinPackEvery - skinNow().Sub(st.packAt); wait > 0 {
			s.mu.Unlock()
			return nil, addonapi.Errorf(addonapi.CodeRateLimited, "a skin pack at most every %v: try again in %v", skinPackEvery, wait.Round(time.Millisecond))
		}
		files := make(map[string][]byte, len(st.files))
		for n, k := range st.files {
			files[n] = k.data
		}
		gen, filesGen := st.gen, st.filesGen
		st.checking = true
		// Counted from the start: cleared while it is checked (which lets checking go), the next pack
		// still waits.
		st.packAt = skinNow()
		s.mu.Unlock()
		// Parsed outside mu (a picture's cells are decoded to check them, which takes a moment), into a
		// map of its own: the files put later do not change a pack once taken.
		pack, warnings, err := skinpack.Parse(p.Pack, files, skinpack.Options{KnownFont: sink.SkinFont})
		s.mu.Lock()
		st = &a.skin
		if st.gen == gen {
			st.checking = false
		}
		st.packAt = skinNow() // refused or taken, the next waits as long
		if err != nil {
			s.mu.Unlock()
			return nil, bad("the skin pack is refused: %v", err)
		}
		if st.gen != gen || st.drops != drops || len(a.conns) == 0 {
			// Cleared, or let go with the connection, while it was checked: not kept.
			s.mu.Unlock()
			return nil, addonapi.Errorf(addonapi.CodeUnavailable, "the skin's files were cleared while the pack was checked; put them and the pack again")
		}
		st.pack = pack
		st.gen++
		st.json = append([]byte(nil), p.Pack...)
		st.warnings = warnings
		st.packGen = filesGen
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
	// packAt stays: clearing and giving a pack again in a loop is held to skinPackEvery as well.
	a.skin = skinStore{gen: a.skin.gen + 1, packAt: a.skin.packAt, drops: a.skin.drops + 1}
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
