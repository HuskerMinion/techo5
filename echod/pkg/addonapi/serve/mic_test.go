package serve

import (
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

type stubMic struct {
	muted atomic.Bool

	mu     sync.Mutex
	active []string
	calls  [][]string
}

func (m *stubMic) Muted() bool { return m.muted.Load() }

func (m *stubMic) ActiveChanged(ids []string) {
	m.mu.Lock()
	m.active = slices.Clone(ids)
	m.calls = append(m.calls, slices.Clone(ids))
	m.mu.Unlock()
}

func (m *stubMic) current() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.active)
}

func makeFrame(seed int16) []int16 {
	s := make([]int16, addonapi.MicFrameSamples)
	for i := range s {
		s[i] = seed + int16(i)
	}
	return s
}

func micGrant(id string, caps ...string) func(string) Grant {
	return func(string) Grant {
		return Grant{ID: id, UID: uint32(os.Getuid()), Caps: caps}
	}
}

func waitMicEvent(t *testing.T, ch <-chan addonapi.Event) addonapi.MicState {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				t.Fatal("events channel closed while waiting for mic.state")
			}
			if st, ok := addonapi.MicStateOf(ev); ok {
				return st
			}
		case <-deadline:
			t.Fatal("timed out waiting for mic.state event")
		}
	}
}

func waitMicRing(t *testing.T, s *Server, id string) *micRing {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		var ring *micRing
		if a := s.addons[id]; a != nil {
			ring = a.mic.ring
		}
		s.mu.Unlock()
		if ring != nil {
			return ring
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s mic.sock connection", id)
	return nil
}

// Capability gate: an add-on without mic.listen gets no mic.sock and is refused mic.start,
// mic.stop and mic.status with denied.
func TestMicCapabilityGate(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("the API refuses root")
	}
	r := newRig(t, micGrant("plain", addonapi.CapTimers))
	t.Cleanup(func() { r.s.Close("plain") })
	r.s.SetMic(&stubMic{})

	micPath := filepath.Join(filepath.Dir(r.path), addonapi.MicSocketName)
	if _, err := os.Stat(micPath); !os.IsNotExist(err) {
		t.Fatalf("mic.sock created without mic.listen: %v", err)
	}

	c := r.dial()
	cctx := ctx(t)
	for name, fn := range map[string]func() error{
		"mic.start":  func() error { _, err := c.MicStart(cctx); return err },
		"mic.stop":   func() error { _, err := c.MicStop(cctx); return err },
		"mic.status": func() error { _, err := c.MicStatus(cctx); return err },
	} {
		if err := fn(); addonapi.CodeOf(err) != addonapi.CodeDenied {
			t.Errorf("%s without mic.listen = %v, want denied", name, err)
		}
	}
}

// Socket permissions and peer authentication: mic.sock is mode 0600, chowned to the add-on's UID,
// and refuses connections from root or another UID.
func TestMicSocketPermissionsAndPeerCheck(t *testing.T) {
	dir, err := os.MkdirTemp("", "amic")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })

	var chownedPath string
	var chownedUID int
	var peer atomic.Uint32
	peer.Store(30002)

	s := New(dir, newFakeDevice(), func(uid uint32) bool { return uid == 30002 })
	s.Chown = func(path string, uid int) error {
		if filepath.Base(path) == addonapi.MicSocketName {
			chownedPath, chownedUID = path, uid
		}
		return nil
	}
	s.PeerUID = func(net.Conn) (uint32, error) { return peer.Load(), nil }
	s.SetMic(&stubMic{})

	apiPath, err := s.Open(Grant{ID: "soundai", UID: 30002, Caps: []string{addonapi.CapMicListen}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close("soundai")

	micPath := filepath.Join(filepath.Dir(apiPath), addonapi.MicSocketName)
	fi, err := os.Stat(micPath)
	if err != nil {
		t.Fatalf("stat mic.sock: %v", err)
	}
	if perm := fi.Mode().Perm(); perm != 0o600 {
		t.Errorf("mic.sock mode = %04o, want 0600", perm)
	}
	if chownedPath != micPath || chownedUID != 30002 {
		t.Errorf("mic.sock chown = (%q, %d), want (%q, 30002)", chownedPath, chownedUID, micPath)
	}

	// Root and wrong UID are disconnected at the door.
	for _, badUID := range []uint32{0, 30099} {
		peer.Store(badUID)
		conn, err := net.Dial("unix", micPath)
		if err != nil {
			t.Fatalf("dial as %d: %v", badUID, err)
		}
		_ = conn.SetReadDeadline(time.Now().Add(time.Second))
		var b [1]byte
		if n, err := conn.Read(b[:]); err == nil || n != 0 {
			t.Errorf("uid %d was not refused on mic.sock (n=%d, err=%v)", badUID, n, err)
		}
		conn.Close()
	}
}

// Frame format, start/stop/status lifecycle, flags, and mute boundary:
// - no frames flow before mic.start or after mic.stop
// - while muted, zero frames are sent (not even zeroed frames), mic.state says muted, active list is empty
// - after unmute, frames flow again automatically and mic.state says started
func TestMicFlowAndMuteBoundary(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("the API refuses root")
	}
	r := newRig(t, micGrant("soundai", addonapi.CapMicListen))
	t.Cleanup(func() { r.s.Close("soundai") })
	mic := &stubMic{}
	r.s.SetMic(mic)

	cctx := ctx(t)
	c := r.dial()

	micPath := filepath.Join(filepath.Dir(r.path), addonapi.MicSocketName)
	mr, err := addonapi.DialMic(cctx, micPath)
	if err != nil {
		t.Fatalf("DialMic: %v", err)
	}
	defer mr.Close()
	waitMicRing(t, r.s, "soundai")

	// Before mic.start: status is stopped, pushing frames sends nothing.
	st, err := c.MicStatus(cctx)
	if err != nil || st.Flowing || st.Reason != addonapi.MicReasonStopped {
		t.Fatalf("initial status = %+v, %v", st, err)
	}
	r.s.PushMicFrame(makeFrame(1), 0)

	// Start listening.
	st, err = c.MicStart(cctx)
	if err != nil || !st.Flowing || st.Reason != addonapi.MicReasonStarted {
		t.Fatalf("MicStart = %+v, %v", st, err)
	}
	if ev := waitMicEvent(t, c.Events()); ev != (addonapi.MicState{Flowing: true, Reason: addonapi.MicReasonStarted}) {
		t.Errorf("mic.state after start = %+v", ev)
	}
	if got := mic.current(); !slices.Equal(got, []string{"soundai"}) {
		t.Errorf("active listeners = %v, want [soundai]", got)
	}

	want1 := makeFrame(100)
	want2 := makeFrame(-200)
	r.s.PushMicFrame(want1, addonapi.MicFlagSpeakerPlaying)
	r.s.PushMicFrame(want2, addonapi.MicFlagVoiceTurn)

	f1, err := mr.ReadFrame()
	if err != nil {
		t.Fatalf("read frame 1: %v", err)
	}
	if f1.Seq != 1 || !f1.SpeakerPlaying() || f1.VoiceTurn() || !slices.Equal(f1.Samples, want1) {
		t.Errorf("frame 1 = seq:%d flags:%#x", f1.Seq, f1.Flags)
	}
	f2, err := mr.ReadFrame()
	if err != nil {
		t.Fatalf("read frame 2: %v", err)
	}
	if f2.Seq != 2 || f2.SpeakerPlaying() || !f2.VoiceTurn() || !slices.Equal(f2.Samples, want2) {
		t.Errorf("frame 2 = seq:%d flags:%#x", f2.Seq, f2.Flags)
	}

	// Mute: mic.state says muted, active list clears, and pushing frames sends NOTHING (not zeroed frames).
	mic.muted.Store(true)
	r.s.MicMuted(true)
	if ev := waitMicEvent(t, c.Events()); ev != (addonapi.MicState{Flowing: false, Reason: addonapi.MicReasonMuted}) {
		t.Errorf("mic.state on mute = %+v", ev)
	}
	if got := mic.current(); len(got) != 0 {
		t.Errorf("active listeners while muted = %v, want empty", got)
	}
	st, err = c.MicStatus(cctx)
	if err != nil || st.Flowing || st.Reason != addonapi.MicReasonMuted {
		t.Errorf("status while muted = %+v, %v", st, err)
	}

	// Push frames while muted — none may arrive.
	for range 10 {
		r.s.PushMicFrame(makeFrame(999), 0)
	}
	readCh := make(chan addonapi.MicFrame, 1)
	errCh := make(chan error, 1)
	go func() {
		f, err := mr.ReadFrame()
		if err != nil {
			errCh <- err
			return
		}
		readCh <- f
	}()
	select {
	case f := <-readCh:
		t.Fatalf("received frame while muted: seq=%d", f.Seq)
	case err := <-errCh:
		t.Fatalf("unexpected read error while muted: %v", err)
	case <-time.After(60 * time.Millisecond):
	}

	// Unmute: mic.state says started, active list restores, and the next pushed frame arrives.
	mic.muted.Store(false)
	r.s.MicMuted(false)
	if ev := waitMicEvent(t, c.Events()); ev != (addonapi.MicState{Flowing: true, Reason: addonapi.MicReasonStarted}) {
		t.Errorf("mic.state on unmute = %+v", ev)
	}
	if got := mic.current(); !slices.Equal(got, []string{"soundai"}) {
		t.Errorf("active listeners after unmute = %v, want [soundai]", got)
	}
	want3 := makeFrame(333)
	r.s.PushMicFrame(want3, 0)
	select {
	case f3 := <-readCh:
		if f3.Seq != 3 || !slices.Equal(f3.Samples, want3) {
			t.Errorf("frame after unmute = seq:%d sample[0]:%d, want seq:3 sample[0]:%d", f3.Seq, f3.Samples[0], want3[0])
		}
	case err := <-errCh:
		t.Fatalf("read after unmute failed: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for frame after unmute")
	}

	// Stop listening.
	st, err = c.MicStop(cctx)
	if err != nil || st.Flowing || st.Reason != addonapi.MicReasonStopped {
		t.Fatalf("MicStop = %+v, %v", st, err)
	}
	if ev := waitMicEvent(t, c.Events()); ev != (addonapi.MicState{Flowing: false, Reason: addonapi.MicReasonStopped}) {
		t.Errorf("mic.state after stop = %+v", ev)
	}
	if got := mic.current(); len(got) != 0 {
		t.Errorf("active listeners after stop = %v, want empty", got)
	}
}

// Slow reader drops frames instead of blocking PushMicFrame, and the reader observes sequence gaps.
func TestMicSlowReaderDropsInsteadOfBlocking(t *testing.T) {
	// Direct ring buffer test: exactly MicRingFrames fit, further pushes return false and never block.
	ring := newMicRing()
	s := makeFrame(1)
	for i := uint64(1); i <= addonapi.MicRingFrames; i++ {
		if !ring.push(i, 0, s) {
			t.Fatalf("ring rejected frame %d before full", i)
		}
	}
	if ring.push(addonapi.MicRingFrames+1, 0, s) {
		t.Fatal("ring accepted frame past MicRingFrames")
	}
	if ring.droppedCount() != 1 {
		t.Errorf("ring dropped = %d, want 1", ring.droppedCount())
	}
	ring.close()

	if os.Getuid() == 0 {
		t.Skip("the API refuses root")
	}
	// End-to-end test over mic.sock: push 600 frames (~390 KB, well past kernel send buffer + 16-frame ring)
	// without reading. PushMicFrame must return immediately, and once the reader resumes it observes
	// a sequence gap.
	r := newRig(t, micGrant("slow", addonapi.CapMicListen))
	t.Cleanup(func() { r.s.Close("slow") })
	r.s.SetMic(&stubMic{})

	cctx := ctx(t)
	c := r.dial()
	micPath := filepath.Join(filepath.Dir(r.path), addonapi.MicSocketName)
	mr, err := addonapi.DialMic(cctx, micPath)
	if err != nil {
		t.Fatal(err)
	}
	defer mr.Close()
	if _, err := c.MicStart(cctx); err != nil {
		t.Fatal(err)
	}
	connRing := waitMicRing(t, r.s, "slow")

	const burst = 600
	start := time.Now()
	for i := 1; i <= burst; i++ {
		r.s.PushMicFrame(makeFrame(int16(i)), 0)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("PushMicFrame blocked on slow reader: took %v", elapsed)
	}
	if connRing.droppedCount() == 0 {
		t.Fatal("expected slow reader ring to drop frames, got 0 drops")
	}

	// Keep feeding frames slowly while the reader catches up so we deterministically see a sequence jump.
	stopFeed := make(chan struct{})
	defer close(stopFeed)
	go func() {
		tick := time.NewTicker(5 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-stopFeed:
				return
			case <-tick.C:
				r.s.PushMicFrame(makeFrame(7777), 0)
			}
		}
	}()

	var prev uint64
	sawGap := false
	for range burst {
		f, err := mr.ReadFrame()
		if err != nil {
			t.Fatalf("ReadFrame after pause: %v", err)
		}
		if prev != 0 && f.Seq > prev+1 {
			sawGap = true
			break
		}
		prev = f.Seq
	}
	if !sawGap {
		t.Errorf("reader did not observe a sequence gap (last seq=%d, dropped=%d)", prev, connRing.droppedCount())
	}
}

// Closing the add-on (stop/remove) or reopening it without mic.listen (grant revoked) closes
// mic.sock and any active reader at once.
func TestMicCloseClosesSocketAtOnce(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("the API refuses root")
	}
	cctx := ctx(t)

	// 1. Server.Close (stop/remove) closes mic.sock immediately.
	r := newRig(t, micGrant("stopme", addonapi.CapMicListen))
	t.Cleanup(func() { r.s.Close("stopme") })
	mic := &stubMic{}
	r.s.SetMic(mic)
	c := r.dial()
	micPath := filepath.Join(filepath.Dir(r.path), addonapi.MicSocketName)
	mr, err := addonapi.DialMic(cctx, micPath)
	if err != nil {
		t.Fatal(err)
	}
	defer mr.Close()
	waitMicRing(t, r.s, "stopme")
	if _, err := c.MicStart(cctx); err != nil {
		t.Fatal(err)
	}
	r.s.Close("stopme")
	if _, err := os.Stat(micPath); !os.IsNotExist(err) {
		t.Errorf("mic.sock still exists after Close: %v", err)
	}
	if _, err := mr.ReadFrame(); err == nil {
		t.Error("mic.sock reader stayed open after Close")
	}
	if got := mic.current(); len(got) != 0 {
		t.Errorf("active listeners after Close = %v, want empty", got)
	}

	// 2. Reopening without mic.listen (grant revoked) closes mic.sock and refuses mic.start.
	r2 := newRig(t, micGrant("rev", addonapi.CapMicListen))
	t.Cleanup(func() { r2.s.Close("rev") })
	mic2 := &stubMic{}
	r2.s.SetMic(mic2)
	c2 := r2.dial()
	micPath2 := filepath.Join(filepath.Dir(r2.path), addonapi.MicSocketName)
	mr2, err := addonapi.DialMic(cctx, micPath2)
	if err != nil {
		t.Fatal(err)
	}
	defer mr2.Close()
	waitMicRing(t, r2.s, "rev")
	if _, err := c2.MicStart(cctx); err != nil {
		t.Fatal(err)
	}
	newPath, err := r2.s.Open(Grant{ID: "rev", UID: uint32(os.Getuid()), Caps: []string{addonapi.CapTimers}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(micPath2); !os.IsNotExist(err) {
		t.Errorf("mic.sock still exists after reopen without mic.listen: %v", err)
	}
	if _, err := mr2.ReadFrame(); err == nil {
		t.Error("mic.sock reader stayed open after reopen without mic.listen")
	}
	if got := mic2.current(); len(got) != 0 {
		t.Errorf("active listeners after reopen without mic.listen = %v, want empty", got)
	}
	c3, err := addonapi.Dial(cctx, newPath)
	if err != nil {
		t.Fatal(err)
	}
	defer c3.Close()
	if _, err := c3.MicStart(cctx); addonapi.CodeOf(err) != addonapi.CodeDenied {
		t.Errorf("MicStart after reopen without mic.listen = %v, want denied", err)
	}
}

// Generation fence on micRing: a packet already popped by serveMicConn before MicMuted(true) or
// mic.stop calls drain() is dropped instead of written to mic.sock.
func TestMicDrainFenceDropsPoppedPacket(t *testing.T) {
	// Direct ring unit check: drain and close invalidate a previously popped generation.
	ring := newMicRing()
	if !ring.push(1, 0, makeFrame(1)) {
		t.Fatal("push 1 failed")
	}
	var pkt [addonapi.MicPacketSize]byte
	gen1, ok, closed := ring.pop(&pkt)
	if !ok || closed || !ring.current(gen1) {
		t.Fatalf("pop 1 = (gen=%d, ok=%v, closed=%v, current=%v)", gen1, ok, closed, ring.current(gen1))
	}
	ring.drain()
	if ring.current(gen1) {
		t.Fatal("ring.current(gen1) stayed true after drain")
	}
	if !ring.push(2, 0, makeFrame(2)) {
		t.Fatal("push 2 failed")
	}
	gen2, ok, closed := ring.pop(&pkt)
	if !ok || closed || gen2 <= gen1 || !ring.current(gen2) {
		t.Fatalf("pop 2 = (gen=%d, ok=%v, closed=%v, current=%v)", gen2, ok, closed, ring.current(gen2))
	}
	ring.close()
	if ring.current(gen2) {
		t.Fatal("ring.current(gen2) stayed true after close")
	}

	if os.Getuid() == 0 {
		t.Skip("the API refuses root")
	}
	r := newRig(t, micGrant("fence", addonapi.CapMicListen))
	t.Cleanup(func() { r.s.Close("fence") })
	mic := &stubMic{}
	r.s.SetMic(mic)

	cctx := ctx(t)
	c := r.dial()
	micPath := filepath.Join(filepath.Dir(r.path), addonapi.MicSocketName)
	mr, err := addonapi.DialMic(cctx, micPath)
	if err != nil {
		t.Fatal(err)
	}
	defer mr.Close()
	waitMicRing(t, r.s, "fence")
	if _, err := c.MicStart(cctx); err != nil {
		t.Fatal(err)
	}
	_ = waitMicEvent(t, c.Events())

	readCh := make(chan addonapi.MicFrame, 4)
	errCh := make(chan error, 1)
	go func() {
		for {
			f, err := mr.ReadFrame()
			if err != nil {
				select {
				case errCh <- err:
				default:
				}
				return
			}
			readCh <- f
		}
	}()

	pauseNextWrite := func() (popped <-chan struct{}, release func()) {
		pop := make(chan struct{})
		rel := make(chan struct{})
		var popOnce, relOnce sync.Once
		relFn := func() { relOnce.Do(func() { close(rel) }) }
		t.Cleanup(relFn)
		hook := func() {
			popOnce.Do(func() {
				micBeforeWrite.Store(nil)
				close(pop)
				<-rel
			})
		}
		micBeforeWrite.Store(&hook)
		t.Cleanup(func() { micBeforeWrite.Store(nil) })
		return pop, relFn
	}

	// 1. Mute races with an already-popped packet: the popped packet must be dropped.
	popped, release := pauseNextWrite()
	r.s.PushMicFrame(makeFrame(11), 0)
	select {
	case <-popped:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for writer to pop pre-mute packet")
	}
	mic.muted.Store(true)
	r.s.MicMuted(true)
	release()

	select {
	case f := <-readCh:
		t.Fatalf("pre-mute popped packet leaked after MicMuted(true): seq=%d", f.Seq)
	case err := <-errCh:
		t.Fatalf("unexpected read error after mute: %v", err)
	case <-time.After(60 * time.Millisecond):
	}

	// Unmute and confirm the next frame (seq 2) flows cleanly.
	mic.muted.Store(false)
	r.s.MicMuted(false)
	wantAfterMute := makeFrame(22)
	r.s.PushMicFrame(wantAfterMute, 0)
	select {
	case f := <-readCh:
		if f.Seq != 2 || !slices.Equal(f.Samples, wantAfterMute) {
			t.Errorf("frame after unmute = seq:%d sample0:%d, want seq:2 sample0:%d", f.Seq, f.Samples[0], wantAfterMute[0])
		}
	case err := <-errCh:
		t.Fatalf("read after unmute failed: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for frame after unmute")
	}

	// 2. mic.stop races with an already-popped packet: the popped packet must be dropped.
	popped2, release2 := pauseNextWrite()
	r.s.PushMicFrame(makeFrame(33), 0)
	select {
	case <-popped2:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for writer to pop pre-stop packet")
	}
	if _, err := c.MicStop(cctx); err != nil {
		t.Fatal(err)
	}
	release2()

	select {
	case f := <-readCh:
		t.Fatalf("pre-stop popped packet leaked after MicStop: seq=%d", f.Seq)
	case err := <-errCh:
		t.Fatalf("unexpected read error after stop: %v", err)
	case <-time.After(60 * time.Millisecond):
	}
}

// A transient sink.Muted() error during one add-on's mic.start fails closed for that add-on alone,
// never latches server-wide s.micMuted or starves other flowing add-ons, and mic.status reports
// what is actually flowing rather than recomputing from sink.Muted().
func TestMicStartTransientMuteErrorAndStatus(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("the API refuses root")
	}
	r := newRig(t, micGrant("alpha", addonapi.CapMicListen))
	t.Cleanup(func() { r.s.Close("alpha") })
	mic := &stubMic{}
	r.s.SetMic(mic)

	betaAPI, err := r.s.Open(Grant{ID: "beta", UID: uint32(os.Getuid()), Caps: []string{addonapi.CapMicListen}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.s.Close("beta") })

	cctx := ctx(t)
	alpha := r.dial()
	beta, err := addonapi.Dial(cctx, betaAPI)
	if err != nil {
		t.Fatal(err)
	}
	defer beta.Close()

	mrAlpha, err := addonapi.DialMic(cctx, filepath.Join(filepath.Dir(r.path), addonapi.MicSocketName))
	if err != nil {
		t.Fatal(err)
	}
	defer mrAlpha.Close()
	waitMicRing(t, r.s, "alpha")

	mrBeta, err := addonapi.DialMic(cctx, filepath.Join(filepath.Dir(betaAPI), addonapi.MicSocketName))
	if err != nil {
		t.Fatal(err)
	}
	defer mrBeta.Close()
	waitMicRing(t, r.s, "beta")

	// Start alpha while unmuted.
	st, err := alpha.MicStart(cctx)
	if err != nil || !st.Flowing || st.Reason != addonapi.MicReasonStarted {
		t.Fatalf("alpha MicStart = %+v, %v", st, err)
	}

	// Simulate a transient mute-read error (sink.Muted() returns true without MicMuted).
	mic.muted.Store(true)
	st, err = beta.MicStart(cctx)
	if err != nil || st.Flowing || st.Reason != addonapi.MicReasonMuted {
		t.Fatalf("beta MicStart during transient error = %+v, %v, want {false, muted}", st, err)
	}

	// Alpha must stay flowing and continue receiving frames.
	if got := r.s.MicListeners(); !slices.Equal(got, []string{"alpha"}) {
		t.Errorf("MicListeners = %v, want [alpha]", got)
	}
	st, err = alpha.MicStatus(cctx)
	if err != nil || !st.Flowing || st.Reason != addonapi.MicReasonStarted {
		t.Errorf("alpha MicStatus during beta transient error = %+v, %v, want {true, started}", st, err)
	}
	want := makeFrame(55)
	r.s.PushMicFrame(want, 0)
	f, err := mrAlpha.ReadFrame()
	if err != nil {
		t.Fatalf("alpha ReadFrame: %v", err)
	}
	if !slices.Equal(f.Samples, want) {
		t.Errorf("alpha sample[0] = %d, want %d", f.Samples[0], want[0])
	}

	// Transient error clears without a MicMuted event: beta is still not flowing, so mic.status
	// must report {false, muted} rather than {true, started}.
	mic.muted.Store(false)
	st, err = beta.MicStatus(cctx)
	if err != nil || st.Flowing || st.Reason != addonapi.MicReasonMuted {
		t.Errorf("beta MicStatus while not flowing = %+v, %v, want {false, muted}", st, err)
	}

	// Calling mic.start again succeeds for beta now that the transient error cleared, and the first
	// frame beta receives is the one pushed after it started (seq 1), not the earlier frame.
	st, err = beta.MicStart(cctx)
	if err != nil || !st.Flowing || st.Reason != addonapi.MicReasonStarted {
		t.Fatalf("beta retry MicStart = %+v, %v", st, err)
	}
	if got := r.s.MicListeners(); !slices.Equal(got, []string{"alpha", "beta"}) {
		t.Errorf("MicListeners after beta retry = %v, want [alpha beta]", got)
	}
	wantBeta := makeFrame(88)
	r.s.PushMicFrame(wantBeta, 0)
	fBeta, err := mrBeta.ReadFrame()
	if err != nil {
		t.Fatalf("beta ReadFrame after retry: %v", err)
	}
	if fBeta.Seq != 1 || !slices.Equal(fBeta.Samples, wantBeta) {
		t.Errorf("beta first frame = seq:%d sample[0]:%d, want seq:1 sample[0]:%d", fBeta.Seq, fBeta.Samples[0], wantBeta[0])
	}

	// Verify the converse for MicStatus: when server is muted via MicMuted(true) even if
	// sink.Muted() still returns false, MicStatus reports {false, muted}.
	r.s.MicMuted(true)
	st, err = alpha.MicStatus(cctx)
	if err != nil || st.Flowing || st.Reason != addonapi.MicReasonMuted {
		t.Errorf("alpha MicStatus while s.micMuted=true = %+v, %v, want {false, muted}", st, err)
	}
}

type blockingTone struct {
	onClear func()
}

func (b *blockingTone) SetTone(filters []addonapi.ToneFilter) {
	if len(filters) == 0 && b.onClear != nil {
		b.onClear()
	}
}

// Reconnecting and calling mic.start while the previous last connection is still finishing close()
// (between removing itself from a.conns and calling micDrop) must not have its mic state or
// mic.sock stream cleared by the old connection's micDrop.
func TestMicDropDoesNotClearReconnectedStart(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("the API refuses root")
	}
	r := newRig(t, micGrant("recon", addonapi.CapMicListen, addonapi.CapSoundTone))
	t.Cleanup(func() { r.s.Close("recon") })
	mic := &stubMic{}
	r.s.SetMic(mic)

	inToneDrop := make(chan struct{})
	releaseToneDrop := make(chan struct{})
	var dropOnce, releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseToneDrop) }) }
	t.Cleanup(release)
	r.s.SetTone(&blockingTone{onClear: func() {
		dropOnce.Do(func() {
			close(inToneDrop)
			<-releaseToneDrop
		})
	}})

	cctx := ctx(t)
	c1 := r.dial()
	if err := c1.SetTone(cctx, []addonapi.ToneFilter{{FreqHz: 1000, GainDB: 1, Q: 1}}); err != nil {
		t.Fatalf("c1 SetTone: %v", err)
	}
	if _, err := c1.MicStart(cctx); err != nil {
		t.Fatalf("c1 MicStart: %v", err)
	}

	// Closing c1 removes it from a.conns (last == true) and pauses inside toneDrop right before
	// micDrop runs.
	c1.Close()
	select {
	case <-inToneDrop:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for c1 close to enter toneDrop")
	}

	// Reconnect on a new API connection and mic.sock and call mic.start before c1 runs micDrop.
	c2 := r.dial()
	micPath := filepath.Join(filepath.Dir(r.path), addonapi.MicSocketName)
	mr2, err := addonapi.DialMic(cctx, micPath)
	if err != nil {
		t.Fatalf("c2 DialMic: %v", err)
	}
	defer mr2.Close()
	waitMicRing(t, r.s, "recon")

	st, err := c2.MicStart(cctx)
	if err != nil || !st.Flowing || st.Reason != addonapi.MicReasonStarted {
		t.Fatalf("c2 MicStart = %+v, %v", st, err)
	}
	if ev := waitMicEvent(t, c2.Events()); ev != st {
		t.Errorf("c2 mic.state = %+v, want %+v", ev, st)
	}

	// Let c1 finish toneDrop and run micDrop.
	release()
	waitForLock(&r.s.toneMu) // c1's toneDrop holds it until it is done
	time.Sleep(20 * time.Millisecond)

	// c2's mic session must still be flowing, have stateSent set, and receive frames.
	st, err = c2.MicStatus(cctx)
	if err != nil || !st.Flowing || st.Reason != addonapi.MicReasonStarted {
		t.Errorf("c2 MicStatus after c1 micDrop = %+v, %v, want {true, started}", st, err)
	}
	if got := r.s.MicListeners(); !slices.Equal(got, []string{"recon"}) {
		t.Errorf("MicListeners after c1 micDrop = %v, want [recon]", got)
	}
	r.s.mu.Lock()
	stateSent := r.s.addons["recon"].mic.stateSent
	r.s.mu.Unlock()
	if !stateSent {
		t.Error("a.mic.stateSent was reset by c1's micDrop")
	}
	want := makeFrame(77)
	r.s.PushMicFrame(want, 0)
	f, err := mr2.ReadFrame()
	if err != nil {
		t.Fatalf("c2 ReadFrame after c1 micDrop: %v", err)
	}
	if !slices.Equal(f.Samples, want) {
		t.Errorf("c2 frame sample[0] = %d, want %d", f.Samples[0], want[0])
	}
}

// waitForLock returns once whoever holds mu has let it go.
func waitForLock(mu *sync.Mutex) {
	mu.Lock()
	defer mu.Unlock()
}

// A stale mic.stop from a closed connection must be refused under s.mu so it cannot stop a mic
// session started on a newer connection.
func TestMicStopFromClosedConnRefused(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("the API refuses root")
	}
	r := newRig(t, micGrant("soundai", addonapi.CapMicListen))
	t.Cleanup(func() { r.s.Close("soundai") })
	r.s.SetMic(&stubMic{})

	cctx := ctx(t)
	c := r.dial()
	if st, err := c.MicStart(cctx); err != nil || !st.Flowing {
		t.Fatalf("MicStart = %+v, %v", st, err)
	}

	r.s.mu.Lock()
	a := r.s.addons["soundai"]
	r.s.mu.Unlock()

	gone := make(chan struct{})
	close(gone)
	stale := &conn{s: r.s, a: a, gone: gone}
	if _, err := r.s.micOp(stale, addonapi.Request{Op: addonapi.OpMicStop}); code(err) != addonapi.CodeUnavailable {
		t.Fatalf("stale mic.stop = %v, want CodeUnavailable", err)
	}

	if st, err := c.MicStatus(cctx); err != nil || !st.Flowing || st.Reason != addonapi.MicReasonStarted {
		t.Fatalf("MicStatus after stale mic.stop = %+v, %v, want {true, started}", st, err)
	}
}
