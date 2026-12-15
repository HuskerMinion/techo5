package serve

import (
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// nextVideoStreamEvent waits for the next video.stream.command or video.stream.state event.
func nextVideoStreamEvent(t *testing.T, c *addonapi.Client) (addonapi.VideoStreamCommand, addonapi.VideoStreamState) {
	t.Helper()
	for {
		select {
		case ev, ok := <-c.Events():
			if !ok {
				t.Fatal("events channel closed while waiting for a video.stream event")
			}
			if cmd, ok := addonapi.VideoStreamCommandOf(ev); ok {
				return cmd, addonapi.VideoStreamState{}
			}
			if st, ok := addonapi.VideoStreamStateOf(ev); ok {
				return addonapi.VideoStreamCommand{}, st
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for a video.stream event")
		}
	}
}

// playingStream opens and shows a stream (controls says whether the add-on takes the device's
// controls) and returns the client, the backend and the stream id.
func playingStream(t *testing.T, controls bool) (*addonapi.Client, *fakeVideoStreamBackend, string) {
	c, vs, id, _ := playingStreamOn(t, controls)
	return c, vs, id
}

// playingStreamOn is playingStream that also gives the server, for its browse timings.
func playingStreamOn(t *testing.T, controls bool) (*addonapi.Client, *fakeVideoStreamBackend, string, *Server) {
	t.Helper()
	oldTimeout := seatDisableTimeout
	seatDisableTimeout = 50 * time.Millisecond
	t.Cleanup(func() { seatDisableTimeout = oldTimeout })
	r := newRig(t, func(dir string) Grant {
		g := everything(dir)
		g.Caps = append(g.Caps, addonapi.CapVideoStream)
		return g
	})
	dev := &fakeSeatDev{}
	r.s.seatOps = dev.ops(t)
	vs := &fakeVideoStreamBackend{available: true}
	r.s.SetScreen(&sink{})
	r.s.SetPanel(&fakePanel{})
	r.s.SetVideoStream(vs)
	c := r.dial()
	r.s.Asked("meals")
	lease, err := c.PanelTake(ctx(t))
	if err != nil {
		t.Fatalf("PanelTake: %v", err)
	}
	var seatMu sync.Mutex
	var seatLog []string
	blockDisable := false
	t.Cleanup(startAutoSeatClient(t, lease.SeatSocket, &blockDisable, &seatMu, &seatLog))
	opened, err := c.VideoStreamOpen(ctx(t), addonapi.VideoStreamOpen{Codec: "h264", Container: "fmp4", Width: 854, Height: 480, FPS: 30, Controls: controls})
	if err != nil {
		t.Fatalf("VideoStreamOpen: %v", err)
	}
	vconn, err := net.Dial("unix", opened.Socket)
	if err != nil {
		t.Fatalf("dial video.sock: %v", err)
	}
	t.Cleanup(func() { vconn.Close() })
	_, _ = vconn.Write([]byte("ftypmoov"))
	if err := c.VideoStreamControl(ctx(t), opened.ID, addonapi.VideoStreamActionShow); err != nil {
		t.Fatalf("show: %v", err)
	}
	if st := nextVideoStreamState(t, c); st.State != addonapi.VideoStreamStatePlaying {
		t.Fatalf("state %+v, want playing", st)
	}
	_ = vs.takeEvents()
	return c, vs, opened.ID, r.s
}

func (b *fakeVideoStreamBackend) commandHook() func(action string, to time.Duration) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.command
}

// Without Controls the backend gets no command hook: a tap still ends the stream as before.
func TestVideoStreamNoControls(t *testing.T) {
	_, vs, _ := playingStream(t, false)
	if vs.commandHook() != nil {
		t.Fatal("a stream opened without controls got a command hook")
	}
}

// With Controls, the device's play, pause and seek reach the add-on as video.stream.command events,
// and a clock report's duration reaches the backend.
func TestVideoStreamCommands(t *testing.T) {
	c, vs, id := playingStream(t, true)
	cmd := vs.commandHook()
	if cmd == nil {
		t.Fatal("a stream opened with controls got no command hook")
	}
	if !cmd(addonapi.VideoStreamCommandPause, 0) {
		t.Fatal("pause not sent")
	}
	if got, _ := nextVideoStreamEvent(t, c); got.ID != id || got.Action != addonapi.VideoStreamCommandPause || got.PositionMS != nil {
		t.Fatalf("pause event %+v", got)
	}
	if !cmd(addonapi.VideoStreamCommandSeek, 90500*time.Millisecond) {
		t.Fatal("seek not sent")
	}
	if got, _ := nextVideoStreamEvent(t, c); got.Action != addonapi.VideoStreamCommandSeek || got.PositionMS == nil || *got.PositionMS != 90500 {
		t.Fatalf("seek event %+v", got)
	}
	if cmd("rewind", 0) {
		t.Fatal("an unknown action went out")
	}
	if err := c.VideoStreamClockDuration(ctx(t), id, 1000, 600000, false, 1); err != nil {
		t.Fatalf("clock with duration: %v", err)
	}
	if evs := vs.takeEvents(); len(evs) != 2 || evs[0] != "duration:600000" || !strings.HasPrefix(evs[1], "clock:") {
		t.Fatalf("events %v, want duration:600000 then a clock", evs)
	}
	bad := -5.0
	ms := 1000.0
	err := c.Call(ctx(t), addonapi.OpVideoStreamControl, addonapi.VideoStreamControl{ID: id, Action: addonapi.VideoStreamActionClock, ClockMS: &ms, DurationMS: &bad}, nil)
	if addonapi.CodeOf(err) != addonapi.CodeBadRequest {
		t.Fatalf("negative duration: %v, want bad_request", err)
	}
}

// Stop on the device's controls ("browse"): the add-on is asked to pause, and once its clock says
// it stands still it is told "browse"; an add-on that does not stop the stream itself is stopped
// with reason "tap" after the handover time.
func TestVideoStreamBrowseWaitsForPause(t *testing.T) {
	c, vs, id, srv := playingStreamOn(t, true)
	srv.browseWait = 5 * time.Second // the paused clock, not the time-out, must end the wait
	srv.handover = 50 * time.Millisecond
	if !vs.commandHook()(addonapi.VideoStreamCommandBrowse, 0) {
		t.Fatal("browse not taken")
	}
	if got, _ := nextVideoStreamEvent(t, c); got.Action != addonapi.VideoStreamCommandPause {
		t.Fatalf("first event %+v, want pause", got)
	}
	// Further commands are refused while the stream is on its way out.
	if vs.commandHook()(addonapi.VideoStreamCommandPlay, 0) {
		t.Fatal("play went out during browse")
	}
	start := time.Now()
	if err := c.VideoStreamClock(ctx(t), id, 2000, true, 1); err != nil {
		t.Fatalf("paused clock: %v", err)
	}
	if got, _ := nextVideoStreamEvent(t, c); got.Action != addonapi.VideoStreamCommandBrowse || got.ID != id {
		t.Fatalf("second event %+v, want browse", got)
	}
	if _, st := nextVideoStreamEvent(t, c); st.State != addonapi.VideoStreamStateStopped || st.Reason != addonapi.VideoStreamReasonTap {
		t.Fatalf("state %+v, want stopped by tap", st)
	}
	if waited := time.Since(start); waited > 2*time.Second {
		t.Fatalf("browse waited %v after the paused clock", waited)
	}
}

// A player that never says it paused still gets its screen back after videoStreamBrowseWait.
func TestVideoStreamBrowseTimesOut(t *testing.T) {
	c, vs, _, srv := playingStreamOn(t, true)
	srv.browseWait = 50 * time.Millisecond
	srv.handover = 50 * time.Millisecond
	vs.commandHook()(addonapi.VideoStreamCommandBrowse, 0)
	if got, _ := nextVideoStreamEvent(t, c); got.Action != addonapi.VideoStreamCommandPause {
		t.Fatalf("first event %+v, want pause", got)
	}
	if got, _ := nextVideoStreamEvent(t, c); got.Action != addonapi.VideoStreamCommandBrowse {
		t.Fatalf("second event %+v, want browse", got)
	}
	if _, st := nextVideoStreamEvent(t, c); st.Reason != addonapi.VideoStreamReasonTap {
		t.Fatalf("state %+v, want stopped by tap", st)
	}
}

// An add-on that takes its screen back itself after "browse" (stop once its picture is ready) ends
// the stream as its own stop: no tap stop follows.
func TestVideoStreamBrowseAddonStops(t *testing.T) {
	c, vs, id, srv := playingStreamOn(t, true)
	srv.browseWait = 50 * time.Millisecond
	srv.handover = 5 * time.Second // the add-on's stop, not the time-out, must end it
	vs.commandHook()(addonapi.VideoStreamCommandBrowse, 0)
	if got, _ := nextVideoStreamEvent(t, c); got.Action != addonapi.VideoStreamCommandPause {
		t.Fatalf("first event %+v, want pause", got)
	}
	if got, _ := nextVideoStreamEvent(t, c); got.Action != addonapi.VideoStreamCommandBrowse {
		t.Fatalf("second event %+v, want browse", got)
	}
	start := time.Now()
	if err := c.VideoStreamControl(ctx(t), id, addonapi.VideoStreamActionStop); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if _, st := nextVideoStreamEvent(t, c); st.State != addonapi.VideoStreamStateStopped || st.Reason == addonapi.VideoStreamReasonTap {
		t.Fatalf("state %+v, want stopped by the add-on", st)
	}
	select {
	case ev := <-c.Events():
		if st, ok := addonapi.VideoStreamStateOf(ev); ok {
			t.Fatalf("a second stop came: %+v", st)
		}
	case <-time.After(200 * time.Millisecond):
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("the add-on's stop waited for the handover time")
	}
}

// A seek from the device's controls: the add-on stopping its stream to restart it from the new
// place keeps the screen (no resume, compositor kept paused); with no new stream within the hold
// the add-on gets its screen back.
func TestVideoStreamSeekHoldsTheScreen(t *testing.T) {
	c, vs, id, srv := playingStreamOn(t, true)
	srv.seekHold = 100 * time.Millisecond
	if !vs.commandHook()(addonapi.VideoStreamCommandSeek, time.Minute) {
		t.Fatal("seek not sent")
	}
	if got, _ := nextVideoStreamEvent(t, c); got.Action != addonapi.VideoStreamCommandSeek {
		t.Fatalf("event %+v, want seek", got)
	}
	_ = vs.takeEvents()
	if err := c.VideoStreamClose(ctx(t), id); err != nil {
		t.Fatalf("close: %v", err)
	}
	if _, st := nextVideoStreamEvent(t, c); st.State != addonapi.VideoStreamStateStopped {
		t.Fatalf("state %+v, want stopped", st)
	}
	for _, e := range vs.takeEvents() {
		if strings.HasPrefix(e, "resume:") {
			t.Fatalf("the screen went back on the seek's restart: %s", e)
		}
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		evs := vs.takeEvents()
		if slices.ContainsFunc(evs, func(e string) bool { return strings.HasPrefix(e, "resume:") }) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the screen never went back after the hold")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Without a seek from the controls, the add-on stopping its stream hands the screen back at once.
func TestVideoStreamStopWithoutSeekResumes(t *testing.T) {
	c, vs, id, _ := playingStreamOn(t, true)
	if err := c.VideoStreamClose(ctx(t), id); err != nil {
		t.Fatalf("close: %v", err)
	}
	if _, st := nextVideoStreamEvent(t, c); st.State != addonapi.VideoStreamStateStopped {
		t.Fatalf("state %+v, want stopped", st)
	}
	if !slices.ContainsFunc(vs.takeEvents(), func(e string) bool { return strings.HasPrefix(e, "resume:") }) {
		t.Fatal("the screen was not handed back")
	}
}

// Back on the controls soon after a seek is not a seek's restart: the add-on's stop hands the
// screen back at once.
func TestVideoStreamBrowseAfterSeekResumes(t *testing.T) {
	c, vs, id, srv := playingStreamOn(t, true)
	srv.browseWait = 20 * time.Millisecond
	srv.seekHold = 5 * time.Second
	vs.commandHook()(addonapi.VideoStreamCommandSeek, time.Minute)
	if got, _ := nextVideoStreamEvent(t, c); got.Action != addonapi.VideoStreamCommandSeek {
		t.Fatalf("event %+v, want seek", got)
	}
	vs.commandHook()(addonapi.VideoStreamCommandBrowse, 0)
	for _, want := range []string{addonapi.VideoStreamCommandPause, addonapi.VideoStreamCommandBrowse} {
		if got, _ := nextVideoStreamEvent(t, c); got.Action != want {
			t.Fatalf("event %+v, want %s", got, want)
		}
	}
	_ = vs.takeEvents()
	if err := c.VideoStreamControl(ctx(t), id, addonapi.VideoStreamActionStop); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if _, st := nextVideoStreamEvent(t, c); st.State != addonapi.VideoStreamStateStopped {
		t.Fatalf("state %+v", st)
	}
	if !slices.ContainsFunc(vs.takeEvents(), func(e string) bool { return strings.HasPrefix(e, "resume:") }) {
		t.Fatal("back after a seek held the screen instead of handing it back")
	}
}

// Home on the controls goes the way of back: pause first, then "home", then the hand-over.
func TestVideoStreamHomeLikeBrowse(t *testing.T) {
	c, vs, _, srv := playingStreamOn(t, true)
	srv.browseWait = 20 * time.Millisecond
	srv.handover = 50 * time.Millisecond
	if !vs.commandHook()(addonapi.VideoStreamCommandHome, 0) {
		t.Fatal("home not taken")
	}
	for _, want := range []string{addonapi.VideoStreamCommandPause, addonapi.VideoStreamCommandHome} {
		if got, _ := nextVideoStreamEvent(t, c); got.Action != want {
			t.Fatalf("event %+v, want %s", got, want)
		}
	}
	if _, st := nextVideoStreamEvent(t, c); st.State != addonapi.VideoStreamStateStopped {
		t.Fatalf("state %+v, want stopped", st)
	}
}

// A seek hold that runs out while the next stream is still starting keeps the screen for it, and
// hands it back once that show has failed.
func TestVideoStreamSeekHoldWaitsForAStartingShow(t *testing.T) {
	c, vs, id, srv := playingStreamOn(t, true)
	srv.seekHold = 50 * time.Millisecond
	if !vs.commandHook()(addonapi.VideoStreamCommandSeek, time.Minute) {
		t.Fatal("seek not sent")
	}
	if got, _ := nextVideoStreamEvent(t, c); got.Action != addonapi.VideoStreamCommandSeek {
		t.Fatalf("event %+v, want seek", got)
	}
	// The next stream, opened and on its way to the screen, stands in place before the hold runs out.
	starting := &videoStreamSession{showing: true}
	srv.mu.Lock()
	var a *addon
	for _, x := range srv.addons {
		a = x
	}
	srv.mu.Unlock()
	if err := c.VideoStreamClose(ctx(t), id); err != nil {
		t.Fatalf("close: %v", err)
	}
	if _, st := nextVideoStreamEvent(t, c); st.State != addonapi.VideoStreamStateStopped {
		t.Fatalf("state %+v, want stopped", st)
	}
	srv.mu.Lock()
	a.videoStream = starting
	srv.mu.Unlock()
	defer func() {
		srv.mu.Lock()
		if a.videoStream == starting {
			a.videoStream = nil
		}
		srv.mu.Unlock()
	}()
	resumed := func() bool {
		return slices.ContainsFunc(vs.takeEvents(), func(e string) bool { return strings.HasPrefix(e, "resume:") })
	}
	time.Sleep(4 * srv.seekHold)
	if resumed() {
		t.Fatal("the screen went back under a stream still starting")
	}
	// Its show fails: the hold hands the screen back.
	starting.mu.Lock()
	starting.showing = false
	starting.mu.Unlock()
	deadline := time.Now().Add(2 * time.Second)
	for !resumed() {
		if time.Now().After(deadline) {
			t.Fatal("the screen never went back after the starting show failed")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A seek's restart keeps the stream's place (StopForSeek, where it goes); the controls meanwhile reach
// the add-on addressed to that stream, a seek waits afresh, and Back gives the add-on its screen back
// once it has had waitLeave to draw it.
func TestVideoStreamSeekWaitCarriesTheControls(t *testing.T) {
	c, vs, id, srv := playingStreamOn(t, true)
	srv.seekHold = 5 * time.Second
	srv.waitLeave = 50 * time.Millisecond
	if !vs.commandHook()(addonapi.VideoStreamCommandSeek, time.Minute) {
		t.Fatal("seek not sent")
	}
	if got, _ := nextVideoStreamEvent(t, c); got.Action != addonapi.VideoStreamCommandSeek {
		t.Fatalf("event %+v, want seek", got)
	}
	_ = vs.takeEvents()
	if err := c.VideoStreamClose(ctx(t), id); err != nil {
		t.Fatalf("close: %v", err)
	}
	if _, st := nextVideoStreamEvent(t, c); st.State != addonapi.VideoStreamStateStopped {
		t.Fatalf("state %+v, want stopped", st)
	}
	if evs := vs.takeEvents(); !slices.Contains(evs, "stop-for-seek:60000") {
		t.Fatalf("events %v, want the place kept for the stream from 1 minute", evs)
	}
	vs.mu.Lock()
	wait := vs.waitCommand
	vs.mu.Unlock()
	if wait == nil {
		t.Fatal("no controls for the wait")
	}
	if !wait(addonapi.VideoStreamCommandSeek, 2*time.Minute) {
		t.Fatal("a seek while waiting was refused")
	}
	if got, _ := nextVideoStreamEvent(t, c); got.Action != addonapi.VideoStreamCommandSeek || got.ID != id ||
		got.PositionMS == nil || *got.PositionMS != 120000 {
		t.Fatalf("event %+v, want a seek to 2 minutes for %s", got, id)
	}
	if !wait(addonapi.VideoStreamCommandBrowse, 0) {
		t.Fatal("Back while waiting was refused")
	}
	if got, _ := nextVideoStreamEvent(t, c); got.Action != addonapi.VideoStreamCommandBrowse || got.ID != id {
		t.Fatalf("event %+v, want browse for %s", got, id)
	}
	if wait(addonapi.VideoStreamCommandHome, 0) || wait(addonapi.VideoStreamCommandSeek, time.Minute) {
		t.Fatal("a control after Back went out for the same wait")
	}
	deadline := time.Now().Add(2 * time.Second)
	var evs []string
	for {
		evs = append(evs, vs.takeEvents()...)
		if slices.ContainsFunc(evs, func(e string) bool { return strings.HasPrefix(e, "resume:") }) {
			if !slices.Contains(evs, "stop") {
				t.Fatalf("events %v: the screen went back without the wait ended", evs)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the screen never went back after Back while waiting")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if wait(addonapi.VideoStreamCommandHome, 0) {
		t.Fatal("a control after the wait was over went out")
	}
}

// A seek during a seek's wait is answered by the stream that comes next: that stream's own later stop
// is not a seek's restart, so it hands the screen back instead of holding it again.
func TestVideoStreamSeekDuringWaitIsNotTheNextStreamsRestart(t *testing.T) {
	c, vs, id, srv := playingStreamOn(t, true)
	srv.seekHold = 5 * time.Second
	if !vs.commandHook()(addonapi.VideoStreamCommandSeek, time.Minute) {
		t.Fatal("seek not sent")
	}
	if got, _ := nextVideoStreamEvent(t, c); got.Action != addonapi.VideoStreamCommandSeek {
		t.Fatalf("event %+v, want seek", got)
	}
	if err := c.VideoStreamClose(ctx(t), id); err != nil {
		t.Fatalf("close: %v", err)
	}
	if _, st := nextVideoStreamEvent(t, c); st.State != addonapi.VideoStreamStateStopped {
		t.Fatalf("state %+v, want stopped", st)
	}
	vs.mu.Lock()
	wait := vs.waitCommand
	vs.mu.Unlock()
	if wait == nil || !wait(addonapi.VideoStreamCommandSeek, 2*time.Minute) {
		t.Fatal("a seek while waiting was refused")
	}
	if got, _ := nextVideoStreamEvent(t, c); got.Action != addonapi.VideoStreamCommandSeek {
		t.Fatalf("event %+v, want seek", got)
	}

	// The stream from the new place shows, then the add-on stops it on its own.
	opened, err := c.VideoStreamOpen(ctx(t), addonapi.VideoStreamOpen{Codec: "h264", Container: "fmp4", Width: 854, Height: 480, FPS: 30, Controls: true})
	if err != nil {
		t.Fatalf("VideoStreamOpen: %v", err)
	}
	vconn, err := net.Dial("unix", opened.Socket)
	if err != nil {
		t.Fatalf("dial video.sock: %v", err)
	}
	defer vconn.Close()
	_, _ = vconn.Write([]byte("ftypmoov"))
	if err := c.VideoStreamControl(ctx(t), opened.ID, addonapi.VideoStreamActionShow); err != nil {
		t.Fatalf("show: %v", err)
	}
	if st := nextVideoStreamState(t, c); st.State != addonapi.VideoStreamStatePlaying {
		t.Fatalf("state %+v, want playing", st)
	}
	_ = vs.takeEvents()
	if err := c.VideoStreamClose(ctx(t), opened.ID); err != nil {
		t.Fatalf("close: %v", err)
	}
	if st := nextVideoStreamState(t, c); st.State != addonapi.VideoStreamStateStopped {
		t.Fatalf("state %+v, want stopped", st)
	}
	evs := vs.takeEvents()
	if slices.ContainsFunc(evs, func(e string) bool { return strings.HasPrefix(e, "stop-for-seek:") }) {
		t.Fatalf("events %v: an ordinary stop held the screen for a seek", evs)
	}
	if !slices.ContainsFunc(evs, func(e string) bool { return strings.HasPrefix(e, "resume:") }) {
		t.Fatalf("events %v: the screen was not handed back", evs)
	}
}
