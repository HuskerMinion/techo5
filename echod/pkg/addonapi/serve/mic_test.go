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

// Revoking the grant or closing the add-on closes mic.sock and any active reader at once.
func TestMicCloseAndRevokeCloseSocketAtOnce(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("the API refuses root")
	}
	// 1. RevokeMic closes mic.sock immediately and emits released.
	r := newRig(t, micGrant("rev", addonapi.CapMicListen))
	t.Cleanup(func() { r.s.Close("rev") })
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
	waitMicRing(t, r.s, "rev")
	if _, err := c.MicStart(cctx); err != nil {
		t.Fatal(err)
	}
	_ = waitMicEvent(t, c.Events())

	r.s.RevokeMic("rev")
	if ev := waitMicEvent(t, c.Events()); ev != (addonapi.MicState{Flowing: false, Reason: addonapi.MicReasonReleased}) {
		t.Errorf("mic.state on revoke = %+v", ev)
	}
	if _, err := os.Stat(micPath); !os.IsNotExist(err) {
		t.Errorf("mic.sock still exists after revoke: %v", err)
	}
	if _, err := mr.ReadFrame(); err == nil {
		t.Error("mic.sock reader stayed open after revoke")
	}
	if got := mic.current(); len(got) != 0 {
		t.Errorf("active listeners after revoke = %v", got)
	}

	// 2. Server.Close (stop/remove) closes mic.sock immediately.
	r2 := newRig(t, micGrant("stopme", addonapi.CapMicListen))
	t.Cleanup(func() { r2.s.Close("stopme") })
	mic2 := &stubMic{}
	r2.s.SetMic(mic2)
	c2 := r2.dial()
	micPath2 := filepath.Join(filepath.Dir(r2.path), addonapi.MicSocketName)
	mr2, err := addonapi.DialMic(cctx, micPath2)
	if err != nil {
		t.Fatal(err)
	}
	defer mr2.Close()
	waitMicRing(t, r2.s, "stopme")
	if _, err := c2.MicStart(cctx); err != nil {
		t.Fatal(err)
	}
	r2.s.Close("stopme")
	if _, err := os.Stat(micPath2); !os.IsNotExist(err) {
		t.Errorf("mic.sock still exists after Close: %v", err)
	}
	if _, err := mr2.ReadFrame(); err == nil {
		t.Error("mic.sock reader stayed open after Close")
	}
	if got := mic2.current(); len(got) != 0 {
		t.Errorf("active listeners after Close = %v", got)
	}
}
