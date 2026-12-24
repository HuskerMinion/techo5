package serve

import (
	"context"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// AudioSocketName is the Unix stream socket in an add-on's folder that takes 48 kHz S16_LE stereo PCM
// while the add-on owns the panel, or while it runs with audio.play.
const AudioSocketName = "audio.sock"

// Panel is the display and speaker's side of direct panel handoff ("panel1"). Methods are called
// outside the server's lock.
type Panel interface {
	// Take yields the device's panel to the add-on running as uid (id), returning the panel's
	// geometry, device paths and rotation into the upright frame, or an error (such as CodeBusy when
	// a ring, a call or a voice turn has the screen).
	Take(id string, uid uint32) (addonapi.PanelLease, error)
	// Release reclaims the panel from id. preempted is true when the device took the panel back
	// rather than the add-on calling panel.release.
	Release(id string, uid uint32, preempted bool)
	// AudioStream plays raw 48 kHz interleaved S16_LE stereo PCM from r through the device's speaker
	// while ctx is live, returning when r ends or ctx is canceled.
	AudioStream(ctx context.Context, id string, r io.Reader)
}

// NopPanel stands in where there is no real panel hardware (techo5-addon-fake, unit tests): Take
// returns a Show 8 DRM lease, and AudioStream drains PCM at 48 kHz wall-clock pace.
type NopPanel struct{}

func (NopPanel) Take(string, uint32) (addonapi.PanelLease, error) {
	return addonapi.PanelLease{
		Kind:       addonapi.PanelDRM,
		Device:     "/dev/dri/card0",
		RenderNode: "/dev/dri/renderD128",
		Connector:  "DSI-1",
		Width:      800,
		Height:     1280,
		Rotation:   270,
	}, nil
}

func (NopPanel) Release(string, uint32, bool) {}

func (NopPanel) AudioStream(ctx context.Context, _ string, r io.Reader) {
	// 20 ms of 48 kHz S16_LE stereo = 960 frames = 3840 bytes.
	const period = 20 * time.Millisecond
	const chunk = addonapi.PanelAudioRate / 50 * addonapi.PanelAudioChannels * 2
	buf := make([]byte, chunk)
	tick := time.NewTicker(period)
	defer tick.Stop()
	for {
		if _, err := io.ReadFull(r, buf); err != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// panelState also holds audio.play's socket and stream: both use audio.sock, and an add-on has at most
// one of them.
type panelState struct {
	audioLn     net.Listener
	seat        *seatServer
	active      bool
	lease       addonapi.PanelLease
	audioCancel context.CancelFunc
	audioGen    uint64
}

// SetPanel gives the server the device's panel handoff implementation; nil refuses panel ops with
// unavailable (as on a Dot).
func (s *Server) SetPanel(p Panel) {
	s.mu.Lock()
	s.panel = p
	s.mu.Unlock()
}

func (s *Server) panelSink() Panel {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.panel
}

// PanelOwner is the id of the add-on that owns the panel right now, or "" when none does.
func (s *Server) PanelOwner() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.panelOwnerLocked()
}

// PanelTaking is the id of the add-on currently midway through Panel.Take, or "".
func (s *Server) PanelTaking() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.panelTaking
}

// PanelReleasing reports whether a Panel.Release call is currently in flight.
func (s *Server) PanelReleasing() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.panelReleasing > 0
}

func (s *Server) panelOwnerLocked() string {
	for id, a := range s.addons {
		if a.panel.active {
			return id
		}
	}
	return ""
}

func (s *Server) openPanelSocket(a *addon) (net.Listener, string, error) {
	path := filepath.Join(a.dir, AudioSocketName)
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, "", err
	}
	err = os.Chmod(path, 0o600)
	if err == nil {
		err = s.Chown(path, int(a.grant.UID))
	}
	if err != nil {
		ln.Close()
		_ = os.Remove(path)
		return nil, "", err
	}
	go s.acceptAudio(a, ln)
	return ln, path, nil
}

func (s *Server) acceptAudio(a *addon, ln net.Listener) {
	for {
		nc, err := ln.Accept()
		if err != nil {
			return
		}
		go s.serveAudio(a, nc)
	}
}

func (s *Server) serveAudio(a *addon, nc net.Conn) {
	defer nc.Close()
	if u, ok := nc.(*net.UnixConn); ok {
		_ = u.SetReadBuffer(16 << 10)
	}
	uid, err := s.PeerUID(nc)
	if err != nil || uid == 0 || uid != a.grant.UID || (s.Allowed != nil && !s.Allowed(uid)) {
		return
	}
	s.mu.Lock()
	var gen uint64
	var play func(context.Context, string, io.Reader)
	if s.addons[a.grant.ID] == a {
		if a.panel.active && s.panel != nil {
			play = s.panel.AudioStream
		} else if a.grant.Has(addonapi.CapAudioPlay) && s.Audio != nil {
			play = func(ctx context.Context, id string, r io.Reader) {
				s.Audio(ctx, id, r, func(held bool) { s.setAudioHeld(a, gen, held) })
			}
		}
	}
	if play == nil {
		s.mu.Unlock()
		return
	}
	if a.panel.audioCancel != nil {
		a.panel.audioCancel()
	}
	ctx, cancel := context.WithCancel(a.ctx)
	a.panel.audioGen++
	gen = a.panel.audioGen
	a.panel.audioCancel = func() {
		cancel()
		_ = nc.Close()
	}
	s.mu.Unlock()

	defer func() {
		cancel()
		s.mu.Lock()
		if a.panel.audioGen == gen {
			a.panel.audioCancel = nil
		}
		s.mu.Unlock()
	}()

	if a.grant.Has(addonapi.CapAudioPlay) && s.Audio != nil {
		// A new stream, an audio.play one or the panel lease's: whatever the one before was told no
		// longer counts, and a held audio.play stream replaced by the lease would otherwise stay held.
		s.setAudioHeld(a, gen, false)
	}
	play(ctx, a.grant.ID, nc)
}

// audioState is what audio.state says.
func (s *Server) audioState(held bool) addonapi.AudioState {
	var d time.Duration
	if s.AudioDelay != nil {
		d = s.AudioDelay()
	}
	return addonapi.AudioState{Held: held, DelayMs: int(d.Round(time.Millisecond).Milliseconds())}
}

// AudioDelayChanged tells audio.state again to each audio.play add-on whose delay_ms is no longer the one
// it was last told.
func (s *Server) AudioDelayChanged() {
	s.mu.Lock()
	var players []*addon
	for _, a := range s.addons {
		if a.grant.Has(addonapi.CapAudioPlay) && s.Audio != nil {
			players = append(players, a)
		}
	}
	s.mu.Unlock()
	for _, a := range players {
		a.audioMu.Lock()
		if st := s.audioState(a.audioHeld); st.DelayMs != a.audioMs {
			a.audioMs = st.DelayMs
			s.Emit(a.grant.ID, addonapi.EventAudioState, st)
		}
		a.audioMu.Unlock()
	}
}

// setAudioHeld tells the add-on audio.state when it changes; a stream a newer one replaced says nothing.
func (s *Server) setAudioHeld(a *addon, gen uint64, held bool) {
	a.audioMu.Lock()
	defer a.audioMu.Unlock()
	s.mu.Lock()
	stale := a.panel.audioGen != gen
	s.mu.Unlock()
	if stale || a.audioHeld == held {
		return
	}
	a.audioHeld = held
	st := s.audioState(held)
	a.audioMs = st.DelayMs
	s.Emit(a.grant.ID, addonapi.EventAudioState, st)
}

func (s *Server) panelOp(c *conn, req addonapi.Request) (any, error) {
	p := s.panelSink()
	if p == nil {
		return nil, addonapi.Errorf(addonapi.CodeUnavailable, "this device has no panel for an add-on")
	}
	a := c.a
	switch req.Op {
	case addonapi.OpPanelTake:
		if err := args(req, &addonapi.None{}); err != nil {
			return nil, err
		}
		inVoice := s.voiceActive()
		s.mu.Lock()
		if a.panel.active {
			lease := a.panel.lease
			s.mu.Unlock()
			return lease, nil
		}
		now := s.Now()
		asked := a.screen.ownAskedOpen(now, inVoice) // an answer asks for no panel
		holding := s.holdingLocked()
		otherHolds := holding != "" && holding != a.grant.ID
		owner := s.panelOwnerLocked()
		otherPanel := (owner != "" && owner != a.grant.ID) || (s.panelTaking != "" && s.panelTaking != a.grant.ID)
		busySame := s.panelTaking == a.grant.ID || s.panelReleasing > 0
		rateOK := false
		if asked && !otherHolds && !otherPanel && !busySame {
			rateOK = a.screen.opens.take(now)
			if rateOK {
				s.panelTaking = a.grant.ID
				s.panelCancelReason = ""
			}
		}
		s.mu.Unlock()

		switch {
		case !asked:
			return nil, addonapi.Errorf(addonapi.CodeBusy,
				"panel.take is only in answer to a person: within %v of one of the add-on's commands, switches or texts, or a tap on its tile, its card or its page",
				addonapi.ScreenOpenWindow)
		case otherHolds, otherPanel, busySame:
			return nil, addonapi.Errorf(addonapi.CodeBusy, "another add-on is holding the screen")
		case !rateOK:
			s.strike(a)
			return nil, addonapi.Errorf(addonapi.CodeRateLimited, "panel.take %d at once, then once every %v",
				addonapi.ScreenOpenBurst, addonapi.ScreenOpenEvery)
		}

		lease, err := p.Take(a.grant.ID, a.grant.UID)
		var audioLn net.Listener
		var audioPath string
		var seatSrv *seatServer
		var seatPath string
		if err == nil {
			audioLn, audioPath, err = s.openPanelSocket(a)
			if err != nil {
				p.Release(a.grant.ID, a.grant.UID, true)
				err = addonapi.Errorf(addonapi.CodeInternal, "making the audio socket: %v", err)
			}
		}
		if err == nil && lease.Kind == addonapi.PanelDRM && lease.Device != "" {
			// The seat socket is for a compositor and for video.stream; an add-on that uses neither
			// still gets its panel when it cannot be made, only without seat_socket.
			var seatErr error
			seatSrv, seatPath, seatErr = newSeatServer(a.grant.ID, a.dir, lease.Device, a.grant.UID, s.Chown, s.PeerUID, s.Allowed, s.seatOps)
			if seatErr != nil {
				slog.Warn("addon: panel leased without a seat socket", "addon", a.grant.ID, "err", seatErr)
				seatSrv, seatPath = nil, ""
			}
		}

		s.mu.Lock()
		cancelReason := ""
		if s.panelTaking == a.grant.ID {
			cancelReason = s.panelCancelReason
			s.panelTaking = ""
			s.panelCancelReason = ""
		}
		if err != nil {
			a.screen.opens.give()
			s.mu.Unlock()
			return nil, err
		}
		if cancelReason != "" {
			a.screen.opens.give()
			if !(cancelReason == addonapi.PanelReasonVoice && a.screen.ownAskedInVoice) {
				a.screen.clearAsked()
			}
			s.panelReleasing++
			s.mu.Unlock()
			if seatSrv != nil {
				seatSrv.Close()
			}
			if audioLn != nil {
				_ = audioLn.Close()
				_ = os.Remove(audioPath)
			}
			p.Release(a.grant.ID, a.grant.UID, true)
			s.mu.Lock()
			s.panelReleasing--
			s.mu.Unlock()
			return nil, addonapi.Errorf(addonapi.CodeBusy, "the screen is busy (%s)", cancelReason)
		}
		if s.addons[a.grant.ID] != a || len(a.conns) == 0 {
			a.screen.opens.give()
			a.screen.clearAsked()
			s.panelReleasing++
			s.mu.Unlock()
			if seatSrv != nil {
				seatSrv.Close()
			}
			if audioLn != nil {
				_ = audioLn.Close()
				_ = os.Remove(audioPath)
			}
			p.Release(a.grant.ID, a.grant.UID, true)
			s.mu.Lock()
			s.panelReleasing--
			s.mu.Unlock()
			return nil, addonapi.Errorf(addonapi.CodeUnavailable, "the add-on disconnected before panel.take finished")
		}
		a.screen.clearAsked()
		var wasHeld bool
		var tell *addonapi.ScreenStateEvent
		var sink Screen
		if a.screen.held {
			wasHeld = true
			a.screen.held = false
			a.screen.pageShown = false
			tell = s.stateToldLocked(a)
			sink = s.screen
		}
		lease.AudioSocket = audioPath
		lease.AudioRate = addonapi.PanelAudioRate
		lease.AudioCh = addonapi.PanelAudioChannels
		lease.SeatSocket = seatPath
		a.panel.audioLn = audioLn
		a.panel.seat = seatSrv
		a.panel.active = true
		a.panel.lease = lease
		s.holds++
		s.mu.Unlock()

		if wasHeld {
			s.tellState(a.grant.ID, tell)
			if sink != nil {
				sink.Close(a.grant.ID)
			}
		}
		s.syncAwake()
		s.Emit(a.grant.ID, addonapi.EventPanelState, addonapi.PanelState{Active: true})
		return lease, nil

	case addonapi.OpPanelRelease:
		if err := args(req, &addonapi.None{}); err != nil {
			return nil, err
		}
		s.releasePanel(a.grant.ID, addonapi.PanelReasonAddon, false, true)
		return nil, nil
	}
	return nil, addonapi.Errorf(addonapi.CodeUnknownOp, "no panel op %q", req.Op)
}

// ReleasePanel ends an add-on's panel lease from the device side (id "" ends whichever add-on owns the
// panel) with reason (such as PanelReasonGesture, PanelReasonButtons, PanelReasonVoice,
// PanelReasonPreempted or PanelReasonDevice), answering the id whose lease ended, or "".
func (s *Server) ReleasePanel(id, reason string) string {
	if reason == "" {
		reason = addonapi.PanelReasonDevice
	}
	return s.releasePanel(id, reason, true, true)
}

func (s *Server) releasePanel(id, reason string, preempted, emit bool) string {
	s.mu.Lock()
	var target *addon
	if id == "" {
		for _, a := range s.addons {
			if a.panel.active {
				target = a
				break
			}
		}
	} else if a := s.addons[id]; a != nil && a.panel.active {
		target = a
	}
	if target == nil {
		if preempted && s.panelTaking != "" && (id == "" || id == s.panelTaking) {
			taking := s.panelTaking
			s.panelCancelReason = reason
			s.mu.Unlock()
			return taking
		}
		s.mu.Unlock()
		return ""
	}
	targetID := target.grant.ID
	uid := target.grant.UID
	audioLn := target.panel.audioLn
	audioPath := filepath.Join(target.dir, AudioSocketName)
	seatSrv := target.panel.seat
	target.panel.audioLn = nil
	target.panel.seat = nil
	target.panel.active = false
	target.panel.lease = addonapi.PanelLease{}
	if target.panel.audioCancel != nil {
		target.panel.audioCancel()
		target.panel.audioCancel = nil
	}
	if preempted {
		target.screen.clearAsked()
	}
	s.holds--
	p := s.panel
	if p != nil {
		s.panelReleasing++
	}
	s.mu.Unlock()

	if seatSrv != nil {
		seatSrv.Close()
	}
	if preempted {
		s.videoStreamDrop(target, addonapi.VideoStreamReasonPreempted, emit)
	} else {
		s.videoStreamDrop(target, addonapi.VideoStreamReasonAddon, emit)
	}
	if audioLn != nil {
		_ = audioLn.Close()
		_ = os.Remove(audioPath)
	}
	// Emit panel.state{active: false} BEFORE p.Release so the add-on can shut down its compositor
	// during preemptGrace without stalling 500ms and getting SIGKILLed.
	if emit {
		s.Emit(targetID, addonapi.EventPanelState, addonapi.PanelState{Active: false, Reason: reason})
	}
	if p != nil {
		p.Release(targetID, uid, preempted)
		s.mu.Lock()
		s.panelReleasing--
		s.mu.Unlock()
	}
	s.syncAwake()
	return targetID
}

// panelDrop lets go of a's panel lease, when its last API connection closes (closing false) or the add-on
// is closed (closing true). An audio.play add-on's audio.sock is made in Open and is not the lease's: it
// and the stream on it stay until Close, so an add-on that reconnects its API socket can still play.
func (s *Server) panelDrop(a *addon, closing bool) {
	// On Close, a has already been removed from s.addons, so release it directly if still active.
	s.mu.Lock()
	if !closing && !a.panel.active && a.grant.Has(addonapi.CapAudioPlay) {
		s.mu.Unlock()
		return
	}
	audioLn := a.panel.audioLn
	seatSrv := a.panel.seat
	a.panel.audioLn = nil
	a.panel.seat = nil
	if !a.panel.active {
		if a.panel.audioCancel != nil {
			a.panel.audioCancel()
			a.panel.audioCancel = nil
		}
		s.mu.Unlock()
		if seatSrv != nil {
			seatSrv.Close()
		}
		s.videoStreamDrop(a, addonapi.VideoStreamReasonPreempted, false)
		if audioLn != nil {
			_ = audioLn.Close()
			_ = os.Remove(filepath.Join(a.dir, AudioSocketName))
		}
		return
	}
	uid := a.grant.UID
	a.panel.active = false
	a.panel.lease = addonapi.PanelLease{}
	if a.panel.audioCancel != nil {
		a.panel.audioCancel()
		a.panel.audioCancel = nil
	}
	s.holds--
	p := s.panel
	if p != nil {
		s.panelReleasing++
	}
	s.mu.Unlock()

	if seatSrv != nil {
		seatSrv.Close()
	}
	s.videoStreamDrop(a, addonapi.VideoStreamReasonPreempted, false)
	if audioLn != nil {
		_ = audioLn.Close()
		_ = os.Remove(filepath.Join(a.dir, AudioSocketName))
	}
	if p != nil {
		p.Release(a.grant.ID, uid, true)
		s.mu.Lock()
		s.panelReleasing--
		s.mu.Unlock()
	}
	s.syncAwake()
}

// PanelTouch sends a calibrated touch event in upright visible pixels to id while it owns the panel.
func (s *Server) PanelTouch(id string, finger int, phase string, x, y int) bool {
	s.mu.Lock()
	a := s.addons[id]
	ok := a != nil && a.panel.active
	s.mu.Unlock()
	if !ok {
		return false
	}
	s.Emit(id, addonapi.EventPanelTouch, addonapi.PanelTouch{ID: finger, Phase: phase, X: x, Y: y})
	return true
}

// PanelKey sends a mapped hardware key event ("back") to id while it owns the panel.
func (s *Server) PanelKey(id, key string) bool {
	s.mu.Lock()
	a := s.addons[id]
	ok := a != nil && a.panel.active
	s.mu.Unlock()
	if !ok {
		return false
	}
	s.Emit(id, addonapi.EventPanelKey, addonapi.PanelKey{Key: key})
	return true
}

// PanelInput sends the current list of lent controller/keyboard event nodes to id while it owns the
// panel.
func (s *Server) PanelInput(id string, inputs []addonapi.PanelInput) bool {
	s.mu.Lock()
	a := s.addons[id]
	ok := a != nil && a.panel.active
	s.mu.Unlock()
	if !ok {
		return false
	}
	if inputs == nil {
		inputs = []addonapi.PanelInput{}
	}
	s.Emit(id, addonapi.EventPanelInput, addonapi.PanelInputs{Inputs: inputs})
	return true
}
