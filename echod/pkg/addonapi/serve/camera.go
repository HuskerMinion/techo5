package serve

import (
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// The device's camera viewer (camera1, addonapi/camera.go): who may open it and when, and the rate
// limits. Which cameras an add-on may show, whose view is up, and the pictures are the device's
// (Camera). A device without a screen never registers one and answers every camera.* op unavailable.

// Camera is the device's side of the camera viewer. Its methods are called outside the server's lock.
type Camera interface {
	// CameraList returns the cameras the owner ticked for the add-on.
	CameraList(id string) []addonapi.CameraInfo
	// CameraOpen shows camera for the add-on, for d, or until closed when d is 0. askedAt is when a person
	// last asked something of the add-on, zero when nobody did just now: then it may only take the place of
	// the add-on's own view, and whether that is up is the sink's to know. Nor does an ask from before
	// somebody closed the add-on's view bring one back.
	CameraOpen(id, camera string, d time.Duration, askedAt time.Time) error
	// CameraStill is the picture the add-on's view shows now.
	CameraStill(id string) (addonapi.CameraStill, error)
	// CameraClose takes the add-on's view down, if it is up.
	CameraClose(id string)
}

var errNoCameraView = addonapi.Errorf(addonapi.CodeUnavailable, "this device has no camera viewer")

// SetCamera connects the server to the device's camera viewer. Passing nil detaches it.
func (s *Server) SetCamera(c Camera) {
	s.mu.Lock()
	s.camera = c
	s.mu.Unlock()
}

func (s *Server) cameraSink() Camera {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.camera
}

// CameraChanged is the device saying what became of the add-on's view: sent to it as camera.state.
func (s *Server) CameraChanged(id string, st addonapi.CameraState) {
	if !st.Open && st.Why != addonapi.CameraWhyTime && st.Why != addonapi.CameraWhyAddon {
		// Somebody or something else closed it: the end of a voice turn does not make an ask from before
		// that count as newer (finishVoiceAsks). One made since stays.
		s.mu.Lock()
		if a := s.addons[id]; a != nil && a.screen.cameraAskedInVoice {
			a.screen.cameraAsked(time.Time{}, false)
		}
		s.mu.Unlock()
	}
	if g, ok := s.Grant(id); ok && g.Has(addonapi.CapCameraView) {
		s.Emit(id, addonapi.EventCameraState, st)
	}
}

// cameraDrop takes the add-on's view down as its last connection goes, or as it stops: nothing it cannot
// answer for stays on the screen.
func (s *Server) cameraDrop(a *addon) {
	if sink := s.cameraSink(); sink != nil && a.grant.Has(addonapi.CapCameraView) {
		sink.CameraClose(a.grant.ID)
	}
}

// cameraAsked is a person asking something of the add-on, which allows one camera.open for
// addonapi.ScreenOpenWindow after it. It is kept apart from what allows screen.open, so one command may
// bring both the add-on's page and a camera up. s.mu is held.
func (sc *screenState) cameraAsked(now time.Time, inVoice bool) {
	sc.cameraAskedAt, sc.cameraAskedInVoice = now, inVoice
}

func (sc *screenState) cameraAskedOpen(now time.Time, inVoice bool) bool {
	if sc.cameraAskedAt.IsZero() {
		return false
	}
	since := now.Sub(sc.cameraAskedAt)
	return since <= addonapi.ScreenOpenWindow || sc.cameraAskedInVoice && inVoice && since <= maxVoiceAskHold
}

// cameraOp answers camera.list, camera.open, camera.still and camera.close.
func (s *Server) cameraOp(a *addon, req addonapi.Request) (any, error) {
	sink := s.cameraSink()
	var open addonapi.CameraOpen
	var err error
	if req.Op == addonapi.OpCameraOpen {
		err = args(req, &open)
	} else {
		err = args(req, &addonapi.None{})
	}
	switch {
	case err != nil:
		return nil, err
	case sink == nil:
		return nil, errNoCameraView
	}
	id := a.grant.ID
	switch req.Op {
	case addonapi.OpCameraList:
		list := sink.CameraList(id)
		if list == nil {
			list = []addonapi.CameraInfo{}
		}
		return addonapi.CameraList{Cameras: list}, nil

	case addonapi.OpCameraOpen:
		if open.Camera == "" {
			return nil, bad("camera.open names a camera by its id from camera.list")
		}
		if open.Seconds != 0 && (open.Seconds < addonapi.MinCameraSeconds || open.Seconds > addonapi.MaxCameraSeconds) {
			return nil, bad("camera.open's seconds are %d to %d, or left out for no limit",
				addonapi.MinCameraSeconds, addonapi.MaxCameraSeconds)
		}
		inVoice := s.voiceActive()
		s.mu.Lock()
		now := s.Now()
		if !a.cameraOpens.take(now) {
			s.mu.Unlock()
			s.strike(a)
			return nil, addonapi.Errorf(addonapi.CodeRateLimited, "camera.open %d at once, then once every %v",
				addonapi.CameraOpenBurst, addonapi.CameraOpenEvery)
		}
		if err := s.cameraHiddenLocked(); err != nil {
			s.mu.Unlock()
			return nil, err
		}
		// Used up here, before the view goes up: one person's action opens one view, whatever else the add-on
		// asks for or the voice turn does meanwhile, and one somebody then closes is not brought back.
		asked := a.screen.cameraAskedOpen(now, inVoice)
		askedAt, askedInVoice := a.screen.cameraAskedAt, a.screen.cameraAskedInVoice
		a.screen.cameraAsked(time.Time{}, false)
		s.mu.Unlock()
		if !asked {
			askedAt = time.Time{}
		}
		if err := sink.CameraOpen(id, open.Camera, time.Duration(open.Seconds)*time.Second, askedAt); err != nil {
			s.mu.Lock()
			if asked && a.screen.cameraAskedAt.IsZero() {
				a.screen.cameraAsked(askedAt, askedInVoice) // nothing went up for it
			}
			s.mu.Unlock()
			if askedInVoice && !s.voiceActive() {
				s.finishVoiceAsks() // the turn ended meanwhile, with this ask not there to be ended with it
			}
			return nil, err
		}
		return nil, nil

	case addonapi.OpCameraStill:
		s.mu.Lock()
		if !a.cameraStills.take(s.Now()) {
			s.mu.Unlock()
			s.strike(a)
			return nil, addonapi.Errorf(addonapi.CodeRateLimited, "camera.still once every %v", addonapi.CameraStillEvery)
		}
		err := s.cameraHiddenLocked()
		s.mu.Unlock()
		if err != nil {
			return nil, err
		}
		return sink.CameraStill(id)

	case addonapi.OpCameraClose:
		sink.CameraClose(id)
		return nil, nil
	}
	return nil, addonapi.Errorf(addonapi.CodeUnknownOp, "there is no op %q at API level %d", req.Op, addonapi.Version)
}

// cameraHiddenLocked is why a camera view could not be seen now: an add-on, this one or another, holds
// the screen on its page or has the panel, and either is drawn in place of a camera. s.mu is held.
func (s *Server) cameraHiddenLocked() error {
	if s.holdingLocked() != "" || s.panelOwnerLocked() != "" || s.panelTaking != "" {
		return addonapi.Errorf(addonapi.CodeBusy, "an add-on is holding the screen")
	}
	return nil
}
