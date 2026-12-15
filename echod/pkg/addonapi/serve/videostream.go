package serve

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// VideoStream is the device's side of hardware video stream offload ("videostream1"). Methods are
// called outside the server's lock.
type VideoStream interface {
	// Available reports whether the device has the hardware video decoder and demuxer needed for
	// video.stream.
	Available() bool
	// SuspendPanel brings techo5-gpu back onto the screen while the add-on keeps its DRM panel
	// lease. Called only after the lease's seat socket has disabled the compositor and dropped DRM
	// master on its card fd. When allow is non-nil, the backend checks it under its panel lock
	// before taking the GPU so a stale show from a preempted lease cannot suspend a newer lease
	// of the same add-on.
	SuspendPanel(addonID string, allow func() bool) error
	// ResumePanel stops drawing video and releases techo5-gpu so DRM master can be returned to the
	// add-on's compositor via seat.Enable. When allow is non-nil, the backend checks it under its
	// panel lock before resuming so a stale teardown cannot disturb a newer lease.
	ResumePanel(addonID string, allow func() bool)
	// Start begins hardware-only pipe decoding of the container bytes from r. When allow is
	// non-nil, the backend checks it under its video lock before replacing any active video so a
	// stale show after preemption cannot stop a newly started HA/DLNA video. onEnd is called once
	// when playback ends on its own (eof true), fails (err non-nil), or is stopped externally.
	// command, non-nil when the add-on opened the stream with Controls, carries the device's
	// controls to the add-on (a video.stream.command action, and where a seek goes); it reports
	// whether the command went out and never blocks.
	Start(addonID string, spec addonapi.VideoStreamOpen, r io.ReadCloser, allow func() bool, onEnd func(err error, eof bool), command func(action string, to time.Duration) bool) (uint64, error)
	// Stop stops an active playback started by Start, or ends the wait StopForSeek left.
	Stop(playID uint64)
	// StopForSeek stops playback playID, which the add-on stopped to restart it from to after a seek
	// from the device's controls, and keeps its place on the screen (its controls, saying it is
	// loading) until the next stream starts or Stop(playID) ends the wait. command carries the
	// controls to the add-on meanwhile, as Start's does.
	StopForSeek(playID uint64, to time.Duration, command func(action string, to time.Duration) bool)
	// Clock passes the add-on's player clock to playback playID (the "clock" action): at is the
	// stream time it presents now, dur how long the video runs (0 when it does not say).
	Clock(playID uint64, at, dur time.Duration, paused bool, rate float64)
}

// SetVideoStream gives the server the device's hardware video stream backend; nil refuses
// video.stream ops with unavailable.
func (s *Server) SetVideoStream(vs VideoStream) {
	s.mu.Lock()
	s.videoStream = vs
	s.mu.Unlock()
}

func (s *Server) videoStreamSink() VideoStream {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.videoStream
}

// videoStreamSession holds one open video.stream for an add-on.
// Lock order: always acquire st.mu before s.mu, never the reverse.
type videoStreamSession struct {
	id    string
	addon *addon
	seat  *seatServer
	spec  addonapi.VideoStreamOpen
	path  string

	mu         sync.Mutex
	state      string
	closed     bool
	showing    bool
	showDone   chan struct{}
	endDone    chan struct{}
	playID     uint64
	playGen    uint64
	playReader *videoStreamReader
	// browsing is set once Stop on the device's controls has asked for the add-on's own screen
	// (videoStreamBrowse); pausedWait, while it waits, is closed by the next paused clock report.
	browsing   bool
	pausedWait chan struct{}
	// stopWait, while a browse waits for the add-on to stop the stream, is closed when it stops.
	stopWait chan struct{}
	earlyEnd bool
	earlyGen uint64
	earlyErr error
	earlyEOF bool

	connMu     sync.Mutex
	ln         net.Listener
	conn       net.Conn
	connReady  chan struct{}
	readyOnce  sync.Once
	connClosed bool
}

func (st *videoStreamSession) markReady() {
	st.readyOnce.Do(func() { close(st.connReady) })
}

func (st *videoStreamSession) closeAll() {
	st.connMu.Lock()
	if st.connClosed {
		// Closed already: the socket file at st.path may by now be the next stream's, which shares the
		// name, and must not be unlinked from under it.
		st.connMu.Unlock()
		return
	}
	st.connClosed = true
	ln := st.ln
	st.ln = nil
	nc := st.conn
	st.conn = nil
	st.connMu.Unlock()
	st.markReady()
	if ln != nil {
		_ = ln.Close()
	}
	if nc != nil {
		_ = nc.Close()
	}
	if st.path != "" {
		_ = os.Remove(st.path)
	}
}

// videoStreamReader bridges the single video.sock connection to one playback run. Closing it
// cancels its own context and unblocks an in-flight Read on that reader's socket.
type videoStreamReader struct {
	st     *videoStreamSession
	ctx    context.Context
	cancel context.CancelFunc
}

func (st *videoStreamSession) newPlayReader() *videoStreamReader {
	ctx, cancel := context.WithCancel(st.addon.ctx)
	return &videoStreamReader{st: st, ctx: ctx, cancel: cancel}
}

func (r *videoStreamReader) Read(p []byte) (int, error) {
	select {
	case <-r.ctx.Done():
		return 0, io.EOF
	case <-r.st.connReady:
	}
	r.st.connMu.Lock()
	if r.ctx.Err() != nil || r.st.connClosed || r.st.conn == nil {
		r.st.connMu.Unlock()
		return 0, io.EOF
	}
	nc := r.st.conn
	_ = nc.SetReadDeadline(time.Time{})
	r.st.connMu.Unlock()

	n, err := nc.Read(p)
	if r.ctx.Err() != nil {
		return 0, io.EOF
	}
	return n, err
}

func (r *videoStreamReader) Close() error {
	r.st.connMu.Lock()
	// Guard on this reader's own context so a duplicate/stale Close cannot disturb a socket
	// after this reader is already done.
	if r.ctx.Err() != nil {
		r.st.connMu.Unlock()
		return nil
	}
	r.cancel()
	nc := r.st.conn
	if nc != nil {
		_ = nc.SetReadDeadline(time.Now())
	}
	r.st.connMu.Unlock()
	return nil
}

func (s *Server) acceptVideoStream(st *videoStreamSession, ln net.Listener) {
	for {
		nc, err := ln.Accept()
		if err != nil {
			st.markReady()
			return
		}
		uid, err := s.PeerUID(nc)
		if err != nil || uid == 0 || uid != st.addon.grant.UID || (s.Allowed != nil && !s.Allowed(uid)) {
			_ = nc.Close()
			continue
		}
		st.connMu.Lock()
		if st.connClosed || st.conn != nil {
			st.connMu.Unlock()
			_ = nc.Close()
			return
		}
		st.conn = nc
		// One connection per open stream: close the listener once the peer-verified writer connects.
		if st.ln == ln {
			st.ln = nil
		}
		st.connMu.Unlock()
		_ = ln.Close()
		st.markReady()
		return
	}
}

func validateVideoStreamOpen(req *addonapi.VideoStreamOpen) error {
	switch {
	case req.Codec != addonapi.VideoStreamCodecH264:
		return bad("video.stream codec must be %q", addonapi.VideoStreamCodecH264)
	case req.Container != addonapi.VideoStreamContainerFMP4:
		return bad("video.stream container must be %q", addonapi.VideoStreamContainerFMP4)
	case req.Width < addonapi.VideoStreamMinWidth || req.Width > addonapi.VideoStreamMaxWidth:
		return bad("video.stream width must be between %d and %d", addonapi.VideoStreamMinWidth, addonapi.VideoStreamMaxWidth)
	case req.Height < addonapi.VideoStreamMinHeight || req.Height > addonapi.VideoStreamMaxHeight:
		return bad("video.stream height must be between %d and %d", addonapi.VideoStreamMinHeight, addonapi.VideoStreamMaxHeight)
	case math.IsNaN(req.FPS) || math.IsInf(req.FPS, 0) || req.FPS < 0 || (req.FPS > 0 && (req.FPS < 1 || req.FPS > addonapi.VideoStreamMaxFPS)):
		return bad("video.stream fps must be 0 or between 1 and %g", addonapi.VideoStreamMaxFPS)
	case utf8.RuneCountInString(req.Title) > addonapi.MaxTitle || strings.ContainsFunc(req.Title, control):
		return bad("a title is at most %d characters", addonapi.MaxTitle)
	}
	if req.FPS == 0 {
		req.FPS = 30
	}
	return nil
}

func (s *Server) videoStreamOp(c *conn, req addonapi.Request) (any, error) {
	vs := s.videoStreamSink()
	if vs == nil {
		return nil, addonapi.Errorf(addonapi.CodeUnavailable, "this device has no hardware video stream for an add-on")
	}
	a := c.a
	switch req.Op {
	case addonapi.OpVideoStreamOpen:
		var spec addonapi.VideoStreamOpen
		if err := args(req, &spec); err != nil {
			return nil, err
		}
		if err := validateVideoStreamOpen(&spec); err != nil {
			return nil, err
		}
		if !vs.Available() {
			return nil, addonapi.Errorf(addonapi.CodeUnavailable, "hardware video decoding is not available on this device")
		}
		return s.videoStreamOpen(a, spec)

	case addonapi.OpVideoStreamControl:
		var ctrl addonapi.VideoStreamControl
		if err := args(req, &ctrl); err != nil {
			return nil, err
		}
		if ctrl.ID == "" {
			return nil, bad("video.stream.control requires id")
		}
		switch ctrl.Action {
		case addonapi.VideoStreamActionShow, addonapi.VideoStreamActionHide, addonapi.VideoStreamActionStop:
		case addonapi.VideoStreamActionClock:
			if ctrl.ClockMS == nil || math.IsNaN(*ctrl.ClockMS) || *ctrl.ClockMS < 0 || *ctrl.ClockMS > addonapi.VideoStreamMaxClockMS {
				return nil, bad("video.stream.control clock needs clock_ms from 0 to %g", addonapi.VideoStreamMaxClockMS)
			}
			if r := ctrl.Rate; math.IsNaN(r) || r < 0 || (r > 0 && r < addonapi.VideoStreamMinRate) || r > addonapi.VideoStreamMaxRate {
				return nil, bad("video.stream.control clock rate must be 0 (normal speed) or from %g to %g",
					addonapi.VideoStreamMinRate, addonapi.VideoStreamMaxRate)
			}
			if d := ctrl.DurationMS; d != nil && (math.IsNaN(*d) || *d < 0 || *d > addonapi.VideoStreamMaxClockMS) {
				return nil, bad("video.stream.control clock duration_ms must be from 0 to %g", addonapi.VideoStreamMaxClockMS)
			}
		default:
			return nil, bad("video.stream.control action must be show, hide, stop, or clock")
		}
		return nil, s.videoStreamControl(a, vs, ctrl)

	case addonapi.OpVideoStreamClose:
		var cl addonapi.VideoStreamClose
		if err := args(req, &cl); err != nil {
			return nil, err
		}
		if cl.ID == "" {
			return nil, bad("video.stream.close requires id")
		}
		return nil, s.videoStreamClose(a, cl.ID)
	}
	return nil, addonapi.Errorf(addonapi.CodeUnknownOp, "no video.stream op %q", req.Op)
}

func (s *Server) videoStreamOpen(a *addon, spec addonapi.VideoStreamOpen) (any, error) {
	s.mu.Lock()
	if s.addons[a.grant.ID] != a || a.ctx.Err() != nil {
		s.mu.Unlock()
		return nil, addonapi.Errorf(addonapi.CodeUnavailable, "the add-on has stopped")
	}
	if !a.panel.active || a.panel.lease.Kind != addonapi.PanelDRM || a.panel.seat == nil {
		s.mu.Unlock()
		return nil, addonapi.Errorf(addonapi.CodeBusy, "video.stream.open requires an active DRM panel lease")
	}
	// Serialize open per add-on so two concurrent video.stream.open calls cannot race on
	// os.Remove(video.sock) and unlink the live stream's socket.
	if a.videoStreamOpening {
		s.mu.Unlock()
		return nil, addonapi.Errorf(addonapi.CodeBusy, "a video stream is already opening")
	}
	a.videoStreamOpening = true
	prev := a.videoStream
	s.mu.Unlock()

	openingCleared := false
	defer func() {
		if !openingCleared {
			s.mu.Lock()
			a.videoStreamOpening = false
			s.mu.Unlock()
		}
	}()

	if prev != nil {
		prev.mu.Lock()
		stopped := prev.closed || prev.state == addonapi.VideoStreamStateStopped
		if !stopped {
			prev.mu.Unlock()
			return nil, addonapi.Errorf(addonapi.CodeBusy, "a video stream is already open; close it first")
		}
		showDone := prev.showDone
		endDone := prev.endDone
		prev.closed = true
		prev.closeAll()
		prev.mu.Unlock()
		// Wait for any in-flight show rollback or teardown of the stopped stream before creating
		// the next stream so its ResumePanel/seat.Enable cannot race the new stream.
		if showDone != nil {
			<-showDone
		}
		if endDone != nil {
			<-endDone
		}
		s.mu.Lock()
		if a.videoStream == prev {
			a.videoStream = nil
		}
		s.mu.Unlock()
	}

	path := filepath.Join(a.dir, addonapi.VideoStreamSocketName)
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, addonapi.Errorf(addonapi.CodeInternal, "making the video socket: %v", err)
	}
	err = os.Chmod(path, 0o600)
	if err == nil {
		err = s.Chown(path, int(a.grant.UID))
	}
	if err != nil {
		_ = ln.Close()
		_ = os.Remove(path)
		return nil, addonapi.Errorf(addonapi.CodeInternal, "giving the video socket to the add-on's user: %v", err)
	}

	s.mu.Lock()
	a.videoStreamOpening = false
	openingCleared = true
	if s.addons[a.grant.ID] != a || !a.panel.active || a.panel.seat == nil || a.videoStream != nil {
		s.mu.Unlock()
		_ = ln.Close()
		_ = os.Remove(path)
		return nil, addonapi.Errorf(addonapi.CodeBusy, "panel lease changed while opening video stream")
	}
	a.videoStreamSeq++
	id := fmt.Sprintf("vs-%d", a.videoStreamSeq)
	st := &videoStreamSession{
		id:        id,
		addon:     a,
		seat:      a.panel.seat,
		spec:      spec,
		path:      path,
		state:     addonapi.VideoStreamStateReady,
		ln:        ln,
		connReady: make(chan struct{}),
	}
	a.videoStream = st
	s.mu.Unlock()

	go s.acceptVideoStream(st, ln)
	return addonapi.VideoStreamOpened{ID: id, Socket: path}, nil
}

func (s *Server) videoStreamControl(a *addon, vs VideoStream, ctrl addonapi.VideoStreamControl) error {
	s.mu.Lock()
	st := a.videoStream
	s.mu.Unlock()
	if st == nil || st.id != ctrl.ID {
		return addonapi.Errorf(addonapi.CodeNotFound, "no open video stream %q", ctrl.ID)
	}

	switch ctrl.Action {
	case addonapi.VideoStreamActionShow:
		return s.videoStreamShow(a, vs, st)

	case addonapi.VideoStreamActionClock:
		st.mu.Lock()
		playing, playID := st.state == addonapi.VideoStreamStatePlaying && !st.closed, st.playID
		st.mu.Unlock()
		if !playing || playID == 0 {
			return nil // before show or after stop there is nothing to keep time: not an error
		}
		ms := *ctrl.ClockMS
		var dur time.Duration
		if ctrl.DurationMS != nil {
			dur = time.Duration(*ctrl.DurationMS * float64(time.Millisecond))
		}
		if ctrl.Paused {
			st.notePaused()
		}
		vs.Clock(playID, time.Duration(ms*float64(time.Millisecond)), dur, ctrl.Paused, ctrl.Rate)
		return nil

	case addonapi.VideoStreamActionHide, addonapi.VideoStreamActionStop:
		// Stage 1: hide and stop both end the stream, restore the compositor, close video.sock,
		// and remove the socket file. To show video again the add-on opens a new stream with a
		// fresh ftyp+moov.
		return s.videoStreamStopAction(st, ctrl.ID)
	}
	return nil
}

func (s *Server) leaseActiveFor(a *addon, seat *seatServer) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return seat != nil && s.addons[a.grant.ID] == a && a.panel.active && a.panel.seat == seat
}

func (s *Server) videoStreamShow(a *addon, vs VideoStream, st *videoStreamSession) error {
	st.mu.Lock()
	if st.closed {
		st.mu.Unlock()
		return addonapi.Errorf(addonapi.CodeNotFound, "video stream %q is closed", st.id)
	}
	if st.state == addonapi.VideoStreamStatePlaying {
		st.mu.Unlock()
		return nil
	}
	if st.state == addonapi.VideoStreamStateStopped {
		st.mu.Unlock()
		return bad("video stream %q is already stopped; open a new stream", st.id)
	}
	if st.showing {
		st.mu.Unlock()
		return addonapi.Errorf(addonapi.CodeBusy, "video stream %q is already starting", st.id)
	}
	seat := st.seat
	if !s.leaseActiveFor(a, seat) {
		st.mu.Unlock()
		return addonapi.Errorf(addonapi.CodeUnavailable, "DRM panel lease is not active")
	}
	// Release st.mu across seat.Disable, SuspendPanel, and Start so preemption (ReleasePanel ->
	// videoStreamDrop) on the display loop never stalls waiting on a show in flight.
	showDone := make(chan struct{})
	st.showing = true
	st.showDone = showDone
	st.mu.Unlock()

	finishShow := func() {
		st.mu.Lock()
		if st.showDone == showDone {
			st.showing = false
			st.showDone = nil
		}
		st.mu.Unlock()
		close(showDone)
	}
	showFinished := false
	defer func() {
		if !showFinished {
			finishShow()
		}
	}()

	isAborted := func() bool {
		st.mu.Lock()
		aborted := st.closed || st.state == addonapi.VideoStreamStateStopped
		st.mu.Unlock()
		return aborted
	}
	// Checked by display/video backends under their own locks so a stale show from a preempted
	// lease cannot suspend a newer lease of the same add-on or kill a newly started HA/DLNA video.
	showAllowed := func() bool {
		st.mu.Lock()
		ok := !st.closed && st.state != addonapi.VideoStreamStateStopped && s.leaseActiveFor(a, seat)
		st.mu.Unlock()
		return ok
	}
	leaseAllowed := func() bool {
		return s.leaseActiveFor(a, seat)
	}

	// Steps 1 and 2 are not run across a seek hold's hand-back (videoHoldMu): one that began first
	// ends before the screen is taken again here, and one after sees this show (st.showing).
	a.videoHoldMu.Lock()
	holding := true
	unholdOnce := func() {
		if holding {
			holding = false
			a.videoHoldMu.Unlock()
		}
	}
	defer unholdOnce()

	// 1. Pause the add-on's compositor and drop DRM master on its card fd.
	if err := seat.Disable(seatDisableTimeout); err != nil {
		return addonapi.Errorf(addonapi.CodeUnavailable, "seat disable failed: %v", err)
	}
	if isAborted() || !s.leaseActiveFor(a, seat) {
		if s.leaseActiveFor(a, seat) {
			// A seek hold may have left the panel suspended for this show: give it back first, or
			// the seat cannot take DRM master again.
			vs.ResumePanel(a.grant.ID, leaseAllowed)
			if err := seat.Enable(); err != nil {
				slog.Warn("videostream: could not re-enable seat after aborted show", "addon", a.grant.ID, "err", err)
			}
		}
		return addonapi.Errorf(addonapi.CodeUnavailable, "video stream ended before it could show")
	}

	// 2. Bring techo5-gpu onto the screen while keeping the panel lease intact.
	if err := vs.SuspendPanel(a.grant.ID, showAllowed); err != nil {
		if s.leaseActiveFor(a, seat) {
			vs.ResumePanel(a.grant.ID, leaseAllowed) // as above: a seek hold's suspended panel
			if e := seat.Enable(); e != nil {
				slog.Warn("videostream: could not re-enable seat after suspend failure", "addon", a.grant.ID, "err", e)
			}
		}
		return addonapi.Errorf(addonapi.CodeUnavailable, "could not take GPU for video: %v", err)
	}
	if isAborted() || !s.leaseActiveFor(a, seat) {
		if s.leaseActiveFor(a, seat) {
			vs.ResumePanel(a.grant.ID, leaseAllowed)
			if err := seat.Enable(); err != nil {
				slog.Warn("videostream: could not re-enable seat after aborted suspend", "addon", a.grant.ID, "err", err)
			}
		}
		return addonapi.Errorf(addonapi.CodeUnavailable, "video stream ended before hardware decode started")
	}

	unholdOnce()

	// 3. Start hardware-only pipe decoding.
	st.mu.Lock()
	if st.closed || st.state == addonapi.VideoStreamStateStopped || !s.leaseActiveFor(a, seat) {
		st.mu.Unlock()
		if s.leaseActiveFor(a, seat) {
			vs.ResumePanel(a.grant.ID, leaseAllowed)
			if err := seat.Enable(); err != nil {
				slog.Warn("videostream: could not re-enable seat after aborted start", "addon", a.grant.ID, "err", err)
			}
		}
		return addonapi.Errorf(addonapi.CodeUnavailable, "video stream ended before hardware decode started")
	}
	reader := st.newPlayReader()
	st.playGen++
	gen := st.playGen
	st.earlyEnd = false
	st.mu.Unlock()

	var command func(action string, to time.Duration) bool
	if st.spec.Controls {
		command = func(action string, to time.Duration) bool { return s.videoStreamCommand(st, action, to) }
	}
	playID, err := vs.Start(a.grant.ID, st.spec, reader, showAllowed, func(err error, eof bool) {
		s.videoStreamEnded(st, gen, err, eof)
	}, command)
	if err != nil {
		_ = reader.Close()
		if s.leaseActiveFor(a, seat) {
			vs.ResumePanel(a.grant.ID, leaseAllowed)
			if e := seat.Enable(); e != nil {
				slog.Warn("videostream: could not re-enable seat after start failure", "addon", a.grant.ID, "err", e)
			}
		}
		return addonapi.Errorf(addonapi.CodeUnavailable, "could not start hardware video: %v", err)
	}

	st.mu.Lock()
	stillActive := s.leaseActiveFor(a, seat)
	if st.closed || st.state == addonapi.VideoStreamStateStopped || !stillActive || st.playGen != gen {
		st.mu.Unlock()
		_ = reader.Close()
		vs.Stop(playID)
		if stillActive {
			vs.ResumePanel(a.grant.ID, leaseAllowed)
			if err := seat.Enable(); err != nil {
				slog.Warn("videostream: could not re-enable seat after late abort", "addon", a.grant.ID, "err", err)
			}
		}
		return addonapi.Errorf(addonapi.CodeUnavailable, "video stream ended while starting")
	}
	st.playID = playID
	st.playReader = reader
	st.state = addonapi.VideoStreamStatePlaying
	// The screen a seek held is this stream's now (videoStreamHoldForSeek). Taken only once it
	// plays: a show that fails leaves the hold, whose timer cleans up whatever of it remains (the
	// wait's Stop, and a hand-back that may already have been done).
	s.videoStreamTakeHold(a)
	early := st.earlyEnd && st.earlyGen == gen
	earlyErr, earlyEOF := st.earlyErr, st.earlyEOF
	if st.showDone == showDone {
		st.showing = false
		st.showDone = nil
	}
	// Queue "playing" before releasing st.mu (respecting st.mu -> s.mu; s.Emit never blocks) so
	// no concurrent stop, tap, EOF, or preemption can emit "stopped" ahead of "playing".
	s.Emit(a.grant.ID, addonapi.EventVideoStreamState, addonapi.VideoStreamState{
		ID:    st.id,
		State: addonapi.VideoStreamStatePlaying,
	})
	st.mu.Unlock()
	showFinished = true
	close(showDone)

	if early {
		s.videoStreamEnded(st, gen, earlyErr, earlyEOF)
	}
	return nil
}

func (s *Server) videoStreamStopAction(st *videoStreamSession, id string) error {
	st.mu.Lock()
	if st.closed {
		st.mu.Unlock()
		return addonapi.Errorf(addonapi.CodeNotFound, "video stream %q is closed", id)
	}
	st.mu.Unlock()
	s.endVideoStream(st, addonapi.VideoStreamReasonAddon, true, false)
	return nil
}

func (s *Server) videoStreamClose(a *addon, id string) error {
	s.mu.Lock()
	st := a.videoStream
	s.mu.Unlock()
	if st == nil || st.id != id {
		return addonapi.Errorf(addonapi.CodeNotFound, "no open video stream %q", id)
	}

	s.endVideoStream(st, addonapi.VideoStreamReasonAddon, true, true)

	s.mu.Lock()
	if a.videoStream == st {
		a.videoStream = nil
	}
	s.mu.Unlock()
	return nil
}

// endVideoStream ends st (if not already stopped), stops playback, restores the compositor when
// restoreSeat is true, closes video.sock and removes the socket file, and emits video.stream.state
// stopped. When markClosed is true it also marks st closed and waits for any in-flight show or
// teardown to finish.
func (s *Server) endVideoStream(st *videoStreamSession, reason string, restoreSeat, markClosed bool) {
	st.mu.Lock()
	if st.state == addonapi.VideoStreamStateStopped {
		showDone := st.showDone
		endDone := st.endDone
		if markClosed {
			st.closed = true
			st.closeAll()
		}
		st.mu.Unlock()
		if showDone != nil {
			<-showDone
		}
		if endDone != nil {
			<-endDone
		}
		return
	}
	wasPlaying := st.state == addonapi.VideoStreamStatePlaying
	showDone := st.showDone
	playID := st.playID
	st.playID = 0
	st.playGen++
	reader := st.playReader
	st.playReader = nil
	st.state = addonapi.VideoStreamStateStopped
	if st.stopWait != nil {
		close(st.stopWait)
		st.stopWait = nil
	}
	if markClosed {
		st.closed = true
	}
	var endDone chan struct{}
	if wasPlaying && restoreSeat {
		endDone = make(chan struct{})
		st.endDone = endDone
	}
	st.closeAll()
	st.mu.Unlock()

	if endDone != nil {
		defer func() {
			st.mu.Lock()
			if st.endDone == endDone {
				st.endDone = nil
			}
			st.mu.Unlock()
			close(endDone)
		}()
	}
	if showDone != nil {
		// Wait for an in-flight show to notice the stopped state and roll back before reporting
		// stopped to the add-on.
		<-showDone
	}
	if reader != nil {
		_ = reader.Close()
	}
	if wasPlaying {
		leaseAllowed := func() bool {
			return s.leaseActiveFor(st.addon, st.seat)
		}
		// The add-on stopping its stream to restart it after a seek from the device's controls
		// keeps the screen for the next one (videoStreamHoldForSeek).
		st.mu.Lock()
		browsing := st.browsing
		st.mu.Unlock()
		seekRestart, seekTo := s.videoStreamSeekRestart(st.addon, playID) // consumed whatever the reason
		vs := s.videoStreamSink()
		held := false
		if vs != nil && restoreSeat && seekRestart && reason == addonapi.VideoStreamReasonAddon && !browsing && leaseAllowed() {
			held = true
			restoreSeat = false
		}
		if held {
			// The video's place stays on the screen, its controls going to the add-on, until the
			// stream from the new place comes (videoStreamWaitCommand).
			s.videoStreamHoldForSeek(st.addon, st.seat, playID, st.id)
			a, seat, id := st.addon, st.seat, st.id
			vs.StopForSeek(playID, seekTo, func(action string, to time.Duration) bool {
				return s.videoStreamWaitCommand(a, seat, playID, id, action, to)
			})
		} else if vs != nil {
			vs.Stop(playID)
			if restoreSeat && leaseAllowed() {
				vs.ResumePanel(st.addon.grant.ID, leaseAllowed)
			}
		}
		if restoreSeat && leaseAllowed() {
			if err := st.seat.Enable(); err != nil {
				slog.Warn("videostream: could not re-enable seat on stop", "addon", st.addon.grant.ID, "err", err)
			}
		}
	}
	s.Emit(st.addon.grant.ID, addonapi.EventVideoStreamState, addonapi.VideoStreamState{
		ID:     st.id,
		State:  addonapi.VideoStreamStateStopped,
		Reason: reason,
	})
}

// videoStreamBrowseWait is how long Stop on the device's controls waits for the add-on's player to
// say it stands still before asking for the add-on's screen anyway; the add-on then has
// addonapi.VideoStreamBrowseHandover to stop the stream itself. Tests shorten them per server
// (Server.browseWait, Server.handover).
const videoStreamBrowseWait = 700 * time.Millisecond

// browseTimes are server s's browse timings (videoStreamBrowseWait, VideoStreamBrowseHandover).
func (s *Server) browseTimes() (wait, handover time.Duration) {
	wait, handover = videoStreamBrowseWait, addonapi.VideoStreamBrowseHandover
	if s.browseWait > 0 {
		wait = s.browseWait
	}
	if s.handover > 0 {
		handover = s.handover
	}
	return wait, handover
}

// videoStreamCommand carries one of the device's controls to the add-on of stream st (a
// video.stream.command event). False when the stream is not playing.
func (s *Server) videoStreamCommand(st *videoStreamSession, action string, to time.Duration) bool {
	st.mu.Lock()
	playing := !st.closed && st.state == addonapi.VideoStreamStatePlaying && !st.browsing
	playID := st.playID
	st.mu.Unlock()
	if !playing {
		return false
	}
	cmd := addonapi.VideoStreamCommand{ID: st.id, Action: action}
	switch action {
	case addonapi.VideoStreamCommandPlay, addonapi.VideoStreamCommandPause:
	case addonapi.VideoStreamCommandSeek:
		ms := float64(max(to, 0)) / float64(time.Millisecond)
		cmd.PositionMS = &ms
		s.mu.Lock()
		st.addon.videoSeekUntil = time.Now().Add(videoStreamSeekWindow)
		st.addon.videoSeekTo = max(to, 0)
		st.addon.videoSeekPlay = playID
		s.mu.Unlock()
	case addonapi.VideoStreamCommandBrowse, addonapi.VideoStreamCommandHome:
		// Marked browsing here, not in the goroutine, so no command sent after it can come between
		// its pause and its hand-over.
		st.mu.Lock()
		if st.closed || st.state != addonapi.VideoStreamStatePlaying || st.browsing {
			st.mu.Unlock()
			return false
		}
		st.browsing = true
		wait := make(chan struct{})
		st.pausedWait = wait
		gen := st.playGen
		st.mu.Unlock()
		go s.videoStreamBrowse(st, wait, gen, action)
		return true
	default:
		return false
	}
	s.Emit(st.addon.grant.ID, addonapi.EventVideoStreamCommand, cmd)
	return true
}

// videoStreamBrowse is Stop on the device's controls over stream st: the add-on's player pauses (so
// its own screen comes back on the very picture that was up, with nothing playing on), then the
// add-on is asked for its screen ("browse"). It stops the stream itself once its own picture is
// ready; one that does not within videoStreamHandover is stopped as for a tap.
func (s *Server) videoStreamBrowse(st *videoStreamSession, wait chan struct{}, gen uint64, action string) {
	pauseFor, handover := s.browseTimes()
	s.Emit(st.addon.grant.ID, addonapi.EventVideoStreamCommand, addonapi.VideoStreamCommand{ID: st.id, Action: addonapi.VideoStreamCommandPause})
	t := time.NewTimer(pauseFor)
	select {
	case <-wait:
	case <-t.C:
	}
	t.Stop()
	stopped := make(chan struct{})
	st.mu.Lock()
	st.pausedWait = nil
	// The same playback still: one that stopped (or was shown afresh) meanwhile is left alone.
	if st.closed || st.state != addonapi.VideoStreamStatePlaying || st.playGen != gen {
		st.mu.Unlock()
		return
	}
	st.stopWait = stopped
	st.mu.Unlock()
	s.Emit(st.addon.grant.ID, addonapi.EventVideoStreamCommand, addonapi.VideoStreamCommand{ID: st.id, Action: action})
	h := time.NewTimer(handover)
	defer h.Stop()
	select {
	case <-stopped:
		return
	case <-h.C:
	}
	st.mu.Lock()
	over := st.closed || st.state != addonapi.VideoStreamStatePlaying
	st.mu.Unlock()
	if over {
		return // it ended otherwise meanwhile (its end, an error, the lease)
	}
	slog.Info("videostream: the add-on did not take its screen back; stopping as for a tap", "addon", st.addon.grant.ID, "id", st.id)
	s.endVideoStream(st, addonapi.VideoStreamReasonTap, true, false)
}

// videoStreamSeekWindow is how soon after a seek from the device's controls the add-on's stopping
// its stream counts as the seek's restart; videoStreamSeekHold how long the screen then waits for the
// stream from the new place (its controls up, saying it is loading: YouTube can take a while to
// fetch a far place) before going back to the add-on; videoStreamWaitLeave how long after Back or
// Home meanwhile it goes back, for the add-on's own screen to be drawn under it.
const (
	videoStreamSeekWindow = 3 * time.Second
	videoStreamSeekHold   = 30 * time.Second
	videoStreamWaitLeave  = 1 * time.Second
)

// seekHoldTime is server s's videoStreamSeekHold.
func (s *Server) seekHoldTime() time.Duration {
	if s.seekHold > 0 {
		return s.seekHold
	}
	return videoStreamSeekHold
}

// videoStreamSeekRestart is whether a stream of add-on a ending now follows a seek from the device's
// controls closely enough to be its restart; its stop uses the seek's mark up either way, so it never
// applies to a later stop. Only playback playID, the one the seek went to: a stream that started
// after it (the restart, during a seek hold) is the seek's answer, and its stop is not one; nor does a
// late stop of another playback take a newer one's mark.
func (s *Server) videoStreamSeekRestart(a *addon, playID uint64) (bool, time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if playID == 0 || a.videoSeekPlay != playID {
		return false, 0
	}
	ok := !a.videoSeekUntil.IsZero() && time.Now().Before(a.videoSeekUntil)
	a.videoSeekUntil, a.videoSeekPlay = time.Time{}, 0
	return ok, a.videoSeekTo
}

// videoStreamHoldForSeek keeps add-on a's screen as it is (the last picture, the compositor kept
// paused) for the stream that restarts a seek from the device's controls, which takes it once it
// plays (videoStreamTakeHold); with none playing within seekHoldTime the screen goes back to the
// add-on. playID and streamID are the playback and stream the seek stopped, whose place the screen
// keeps meanwhile (VideoStream.StopForSeek). Called with no locks held.
func (s *Server) videoStreamHoldForSeek(a *addon, seat *seatServer, playID uint64, streamID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if a.videoHeld != nil {
		a.videoHeld.Stop()
	}
	a.videoHeldGen++
	gen := a.videoHeldGen
	a.videoHeldPlay, a.videoHeldStream, a.videoHeldLeaving = playID, streamID, false
	a.videoHeld = time.AfterFunc(s.seekHoldTime(), func() { s.videoStreamReleaseHold(a, seat, gen) })
	slog.Info("videostream: keeping the screen for the stream after a seek", "addon", a.grant.ID)
}

// videoStreamWaitCommand carries a control from the device's screen to add-on a while the seek hold
// that keeps playback playID's place waits for the stream after it, addressed to the stream the seek
// stopped (streamID): the add-on's player still has the video. A seek meanwhile is a new hold of its
// own (a timer of the last one that ran out meanwhile does nothing); Back and Home end the wait for
// any other control, and give the add-on its screen back once it has had videoStreamWaitLeave to draw
// it. False when the wait is over.
func (s *Server) videoStreamWaitCommand(a *addon, seat *seatServer, playID uint64, streamID, action string, to time.Duration) bool {
	cmd := addonapi.VideoStreamCommand{ID: streamID, Action: action}
	leave := action == addonapi.VideoStreamCommandBrowse || action == addonapi.VideoStreamCommandHome
	switch action {
	case addonapi.VideoStreamCommandPlay, addonapi.VideoStreamCommandPause,
		addonapi.VideoStreamCommandBrowse, addonapi.VideoStreamCommandHome:
	case addonapi.VideoStreamCommandSeek:
		ms := float64(max(to, 0)) / float64(time.Millisecond)
		cmd.PositionMS = &ms
	default:
		return false
	}
	if !s.leaseActiveFor(a, seat) {
		return false
	}
	s.mu.Lock()
	if a.videoHeld == nil || a.videoHeldPlay != playID || a.videoHeldLeaving {
		s.mu.Unlock()
		return false
	}
	switch {
	case action == addonapi.VideoStreamCommandSeek:
		// No mark: nothing plays to restart, the hold is the seek's, and the stream that comes
		// takes it; a mark here would make that stream's next ordinary stop a seek's restart.
		a.videoSeekUntil, a.videoSeekPlay = time.Time{}, 0
		a.videoHeld.Stop()
		a.videoHeldGen++
		gen := a.videoHeldGen
		a.videoHeld = time.AfterFunc(s.seekHoldTime(), func() { s.videoStreamReleaseHold(a, seat, gen) })
	case leave:
		a.videoHeldLeaving = true
		a.videoSeekUntil = time.Time{} // a stream stopping now is not a seek's restart
		a.videoHeld.Stop()
		a.videoHeldGen++
		gen := a.videoHeldGen
		a.videoHeld = time.AfterFunc(s.waitLeaveTime(), func() { s.videoStreamReleaseHold(a, seat, gen) })
	}
	s.mu.Unlock()
	s.Emit(a.grant.ID, addonapi.EventVideoStreamCommand, cmd)
	return true
}

// waitLeaveTime is server s's videoStreamWaitLeave.
func (s *Server) waitLeaveTime() time.Duration {
	if s.waitLeave > 0 {
		return s.waitLeave
	}
	return videoStreamWaitLeave
}

// seekHoldRecheck is how soon a seek hold that ran out while the next stream was still starting looks
// again (videoStreamReleaseHold).
const seekHoldRecheck = 250 * time.Millisecond

// videoStreamReleaseHold gives add-on a its screen back when the stream after a seek never showed
// (gen is the hold whose timer ran out).
func (s *Server) videoStreamReleaseHold(a *addon, seat *seatServer, gen uint64) {
	a.videoHoldMu.Lock()
	defer a.videoHoldMu.Unlock()
	s.mu.Lock()
	if a.videoHeld == nil || a.videoHeldGen != gen {
		s.mu.Unlock()
		return
	}
	next := a.videoStream
	s.mu.Unlock()
	if next != nil {
		next.mu.Lock()
		playing := !next.closed && next.state == addonapi.VideoStreamStatePlaying
		starting := !next.closed && next.showing
		next.mu.Unlock()
		if starting && !playing {
			// A stream is still on its way to the screen: the hold stays until it plays (it takes the
			// hold) or its show fails (the hold then runs out again and hands the screen back).
			s.mu.Lock()
			if a.videoHeld != nil && a.videoHeldGen == gen {
				a.videoHeld = time.AfterFunc(seekHoldRecheck, func() { s.videoStreamReleaseHold(a, seat, gen) })
			}
			s.mu.Unlock()
			return
		}
		if playing {
			s.mu.Lock()
			if a.videoHeldGen == gen {
				a.videoHeld = nil
				a.videoHeldPlay, a.videoHeldStream = 0, ""
			}
			s.mu.Unlock()
			return // the stream has the screen: it is its to give back
		}
	}
	s.mu.Lock()
	if a.videoHeld == nil || a.videoHeldGen != gen {
		s.mu.Unlock()
		return
	}
	a.videoHeld = nil
	waiting := a.videoHeldPlay
	a.videoHeldPlay, a.videoHeldStream = 0, ""
	s.mu.Unlock()
	if vs := s.videoStreamSink(); vs != nil && waiting != 0 {
		vs.Stop(waiting) // the place kept for the stream that never came
	}
	if !s.leaseActiveFor(a, seat) {
		return
	}
	slog.Info("videostream: the seek hold is over with no stream; the add-on gets its screen back", "addon", a.grant.ID)
	leaseAllowed := func() bool { return s.leaseActiveFor(a, seat) }
	if vs := s.videoStreamSink(); vs != nil {
		vs.ResumePanel(a.grant.ID, leaseAllowed)
	}
	if leaseAllowed() {
		if err := seat.Enable(); err != nil {
			slog.Warn("videostream: could not re-enable seat after a seek hold", "addon", a.grant.ID, "err", err)
		}
	}
}

// videoStreamTakeHold is a stream about to show: a held screen is now its (no hand-back).
func (s *Server) videoStreamTakeHold(a *addon) {
	s.mu.Lock()
	if a.videoHeld != nil {
		a.videoHeld.Stop()
		a.videoHeld = nil
	}
	a.videoHeldPlay, a.videoHeldStream = 0, "" // its place is the new stream's now (VideoStream.Start)
	s.mu.Unlock()
}

// notePaused is a clock report saying the add-on's player stands still: a Stop waiting for it
// (videoStreamBrowse) goes on.
func (st *videoStreamSession) notePaused() {
	st.mu.Lock()
	if st.pausedWait != nil {
		close(st.pausedWait)
		st.pausedWait = nil
	}
	st.mu.Unlock()
}

// VideoStreamTap is called by the display when the user taps on the playing hardware video: end
// the stream, stop drawing, give DRM master back, re-enable the compositor, close and remove
// video.sock, and emit video.stream.state stopped with reason "tap".
func (s *Server) VideoStreamTap(addonID string) {
	s.mu.Lock()
	a := s.addons[addonID]
	var st *videoStreamSession
	if a != nil {
		st = a.videoStream
	}
	s.mu.Unlock()
	if st == nil {
		return
	}
	st.mu.Lock()
	playing := !st.closed && st.state == addonapi.VideoStreamStatePlaying
	st.mu.Unlock()
	if !playing {
		return
	}
	s.endVideoStream(st, addonapi.VideoStreamReasonTap, true, false)
}

func (s *Server) videoStreamEnded(st *videoStreamSession, gen uint64, err error, eof bool) {
	st.mu.Lock()
	if st.closed || st.playGen != gen {
		st.mu.Unlock()
		return
	}
	if st.showing {
		// onEnd fired before videoStreamShow finished committing Playing; stash it so
		// videoStreamShow replays it right after emitting Playing.
		st.earlyEnd, st.earlyGen, st.earlyErr, st.earlyEOF = true, gen, err, eof
		st.mu.Unlock()
		return
	}
	if st.state != addonapi.VideoStreamStatePlaying {
		st.mu.Unlock()
		return
	}
	st.playID = 0
	reader := st.playReader
	st.playReader = nil
	st.state = addonapi.VideoStreamStateStopped
	endDone := make(chan struct{})
	st.endDone = endDone
	st.closeAll()
	st.mu.Unlock()

	defer func() {
		st.mu.Lock()
		if st.endDone == endDone {
			st.endDone = nil
		}
		st.mu.Unlock()
		close(endDone)
	}()

	if reader != nil {
		_ = reader.Close()
	}
	leaseAllowed := func() bool {
		return s.leaseActiveFor(st.addon, st.seat)
	}
	if leaseAllowed() {
		if vs := s.videoStreamSink(); vs != nil {
			vs.ResumePanel(st.addon.grant.ID, leaseAllowed)
		}
		if leaseAllowed() {
			if e := st.seat.Enable(); e != nil {
				slog.Warn("videostream: could not re-enable seat on stream end", "addon", st.addon.grant.ID, "err", e)
			}
		}
	}
	reason := addonapi.VideoStreamReasonPreempted
	switch {
	case err != nil:
		reason = addonapi.VideoStreamReasonError
	case eof:
		reason = addonapi.VideoStreamReasonEnded
	}
	s.Emit(st.addon.grant.ID, addonapi.EventVideoStreamState, addonapi.VideoStreamState{
		ID:     st.id,
		State:  addonapi.VideoStreamStateStopped,
		Reason: reason,
	})
}

// videoStreamDrop tears down an add-on's open video stream when its panel lease ends (voluntary
// release, preemption, disconnect, or add-on stop). Never waits on an in-flight show so preemption
// on the display loop cannot stall.
func (s *Server) videoStreamDrop(a *addon, reason string, emit bool) {
	s.mu.Lock()
	st := a.videoStream
	a.videoStream = nil
	s.mu.Unlock()
	if st == nil {
		return
	}
	st.mu.Lock()
	if st.closed {
		st.mu.Unlock()
		return
	}
	wasPlaying := st.state == addonapi.VideoStreamStatePlaying
	wasStopped := st.state == addonapi.VideoStreamStateStopped
	playID := st.playID
	st.playID = 0
	st.playGen++
	reader := st.playReader
	st.playReader = nil
	st.closed = true
	st.state = addonapi.VideoStreamStateStopped
	st.closeAll()
	st.mu.Unlock()

	if reader != nil {
		_ = reader.Close()
	}
	if wasPlaying {
		if vs := s.videoStreamSink(); vs != nil {
			vs.Stop(playID)
		}
	}
	if emit && !wasStopped {
		s.Emit(a.grant.ID, addonapi.EventVideoStreamState, addonapi.VideoStreamState{
			ID:     st.id,
			State:  addonapi.VideoStreamStateStopped,
			Reason: reason,
		})
	}
}
