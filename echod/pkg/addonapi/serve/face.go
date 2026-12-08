package serve

import (
	"slices"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// Home faces (face1, addonapi/face.go): whether an add-on with screen.face is chosen on Clock style
// and whether its face is on the screen now, reported by face.status and face.state, plus the
// one-a-second merge for scene.patch while the add-on is shown as a face.

// facePatchEvery is how often scene.patch on an add-on's page is committed while shown as a home
// face: patches arriving sooner are merged and applied on the next second, never refused, so a
// ticking face cannot keep the device busy all day. A variable, for tests.
var facePatchEvery = time.Second

// maxFacePatchIDs caps how many distinct patched block ids are tracked inside one face-patch
// coalescing window; past this cap the commit falls back to resetting tap revisions for the whole
// scene so a patch flood cannot grow memory or CPU.
const maxFacePatchIDs = 64

// noteFacePatchIDLocked adds id to the pending face patch batch, deduplicating ids and switching
// to whole-scene tap invalidation (facePatchAll) once more than maxFacePatchIDs distinct ids arrive.
func (sc *screenState) noteFacePatchIDLocked(id string) {
	if sc.facePatchAll || id == "" {
		return
	}
	if slices.Contains(sc.facePatchIDs, id) {
		return
	}
	if len(sc.facePatchIDs) >= maxFacePatchIDs {
		sc.facePatchAll = true
		sc.facePatchIDs = nil
		return
	}
	sc.facePatchIDs = append(sc.facePatchIDs, id)
}

func (sc *screenState) applyFacePatchTapsLocked(root *addonapi.Block, ids []string, all bool) {
	if all {
		sc.pageTaps.reset(sc.rev)
		return
	}
	for _, id := range ids {
		sc.pageTaps.patched(root, id, sc.rev)
	}
}

// faceState is one add-on's last reported face status, under the server's mu.
type faceState struct {
	status addonapi.FaceStatus
}

// faceStatusForLocked returns the current face status for id. s.mu is held.
func (s *Server) faceStatusForLocked(id string) addonapi.FaceStatus {
	if id == "" || id != s.faceChosen {
		return addonapi.FaceStatus{Reason: addonapi.FaceReasonUnchosen}
	}
	reason := s.faceReason
	if reason == "" {
		if s.faceShown {
			reason = addonapi.FaceReasonShown
		} else {
			reason = addonapi.FaceReasonPreempted
		}
	}
	return addonapi.FaceStatus{Chosen: true, Shown: s.faceShown, Reason: reason}
}

// faceOp answers face.status.
func (s *Server) faceOp(a *addon, req addonapi.Request) (any, error) {
	if err := args(req, &addonapi.None{}); err != nil {
		return nil, err
	}
	if s.screenSink() == nil {
		return nil, addonapi.Errorf(addonapi.CodeUnavailable, "this device has no screen for an add-on's home face")
	}
	s.mu.Lock()
	st := a.face.status
	s.mu.Unlock()
	return st, nil
}

// SetFaceState records which add-on is chosen as the home screen ("" for none), whether its face is
// shown now, and why (addonapi.FaceReason*), and sends face.state to any open add-on with
// screen.face whose status changed. When a face stops being shown while a merged scene.patch is
// waiting on its one-second timer, that patch is flushed straight away so the scene is up to date.
func (s *Server) SetFaceState(chosenID string, shown bool, reason string) {
	if chosenID == "" {
		shown = false
		reason = addonapi.FaceReasonUnchosen
	}
	type notice struct {
		id string
		st addonapi.FaceStatus
	}
	s.faceMu.Lock()
	defer s.faceMu.Unlock()
	var tell []notice
	var flush []*addon
	s.mu.Lock()
	s.faceChosen = chosenID
	s.faceShown = shown
	s.faceReason = reason
	for id, a := range s.addons {
		if !a.grant.Has(addonapi.CapScreenFace) {
			continue
		}
		next := s.faceStatusForLocked(id)
		if next == a.face.status {
			continue
		}
		if a.face.status.Shown && !next.Shown && a.screen.facePatchRoot != nil {
			flush = append(flush, a)
		}
		a.face.status = next
		tell = append(tell, notice{id: id, st: next})
	}
	s.mu.Unlock()
	for _, a := range flush {
		s.flushFacePatch(a)
	}
	for _, n := range tell {
		s.Emit(n.id, addonapi.EventFaceState, n.st)
	}
}

// keepFacePatchLocked applies a validated scene.patch on an add-on's page. While the add-on is
// shown as a home face, patches within facePatchEvery of the last committed patch are merged onto
// facePatchRoot and committed when the second elapses, never refused. a.sceneMu is held.
func (s *Server) keepFacePatchLocked(a *addon, form string, root addonapi.Block, patched string) {
	s.mu.Lock()
	if s.addons[a.grant.ID] != a || a.screen.page == nil {
		s.mu.Unlock()
		return
	}
	st := &a.screen
	now := s.Now()
	if !a.face.status.Shown {
		// Fold any pending face patch ids into this commit and clear the buffered patch and timer
		// so a flush racing with leaving shown cannot overwrite this newer patch.
		st.noteFacePatchIDLocked(patched)
		ids, all := st.facePatchIDs, st.facePatchAll
		st.stopFacePatchLocked()
		st.rev++
		sc := &Scene{Root: root, Form: form, Rev: st.rev, At: now, Set: st.page.Set}
		st.applyFacePatchTapsLocked(&sc.Root, ids, all)
		st.page = sc
		s.screenDirtyLocked(a, true)
		tell := s.stateToldLocked(a)
		s.mu.Unlock()
		s.tellState(a.grant.ID, tell)
		return
	}
	if !st.facePatchAt.IsZero() {
		if wait := facePatchEvery - now.Sub(st.facePatchAt); wait > 0 {
			out := root
			st.facePatchRoot = &out
			st.noteFacePatchIDLocked(patched)
			if st.facePatchTimer == nil {
				st.facePatchGen++
				gen := st.facePatchGen
				st.facePatchTimer = time.AfterFunc(wait, func() { s.flushFacePatchGen(a, gen) })
			}
			s.mu.Unlock()
			return
		}
	}
	st.noteFacePatchIDLocked(patched)
	ids, all := st.facePatchIDs, st.facePatchAll
	st.stopFacePatchLocked()
	st.facePatchAt = now
	st.rev++
	sc := &Scene{Root: root, Form: form, Rev: st.rev, At: now, Set: st.page.Set}
	st.applyFacePatchTapsLocked(&sc.Root, ids, all)
	st.page = sc
	s.screenDirtyLocked(a, true)
	tell := s.stateToldLocked(a)
	s.mu.Unlock()
	s.tellState(a.grant.ID, tell)
}

// flushFacePatch commits any merged face patch waiting on its timer. Lock order matches
// OpScenePatch and keepScene: a.sceneMu first, then s.mu.
func (s *Server) flushFacePatch(a *addon) {
	s.flushFacePatchGen(a, 0)
}

// flushFacePatchGen commits any pending face patch when gen is 0 (an explicit flush on leaving
// shown) or matches st.facePatchGen (the active timer firing); a stale timer firing after its
// batch was already flushed or replaced is ignored so it cannot flush a newer batch early.
func (s *Server) flushFacePatchGen(a *addon, gen uint64) {
	a.sceneMu.Lock()
	defer a.sceneMu.Unlock()
	s.mu.Lock()
	st := &a.screen
	if gen != 0 && st.facePatchGen != gen {
		s.mu.Unlock()
		return
	}
	if s.addons[a.grant.ID] != a || st.facePatchRoot == nil || st.page == nil {
		st.stopFacePatchLocked()
		s.mu.Unlock()
		return
	}
	root := *st.facePatchRoot
	ids, all := st.facePatchIDs, st.facePatchAll
	form := st.page.Form
	st.stopFacePatchLocked()
	now := s.Now()
	st.facePatchAt = now
	st.rev++
	sc := &Scene{Root: root, Form: form, Rev: st.rev, At: now, Set: st.page.Set}
	st.applyFacePatchTapsLocked(&sc.Root, ids, all)
	st.page = sc
	s.screenDirtyLocked(a, true)
	tell := s.stateToldLocked(a)
	s.mu.Unlock()
	s.tellState(a.grant.ID, tell)
}
