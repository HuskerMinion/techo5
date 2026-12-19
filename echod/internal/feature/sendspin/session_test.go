package sendspin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Sendspin/sendspin-go/pkg/protocol"
	ssync "github.com/Sendspin/sendspin-go/pkg/sync"
	"github.com/gorilla/websocket"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
)

// What an end gives back, and when. A stream ending is what a skip and a pause both look like from here,
// so a release inside a live session is held back far enough that a skip does not flash the clock, and
// it is not made at all for a pause the room asked for - that one keeps the track on the screen with
// play offered. The connection going is the one case that takes the room back whatever was asked for.
//
// The bug this replaces zeroed the claim before the pause branch returned, so the room was held for the
// life of the daemon: the idle screen stuck on the now-playing page, the media player entity reading
// Paused forever, every transport press going to a session that was gone, and only a restart clearing it.
func TestWhatAnEndGivesBack(t *testing.T) {
	for _, tc := range []struct {
		name      string
		claim     uint64
		asked     string
		now       bool
		wantClaim uint64
		wantAfter time.Duration
	}{
		{"nothing held gives nothing back", 0, "", false, 0, 0},
		{"a stream ending gives the room back after the grace", 1, "", false, 1, changeGrace},
		{"a skip the room asked for still gives it back after the grace", 2, "next", false, 2, changeGrace},
		{"a pause the room asked for holds the room", 3, "pause", false, 0, 0},
		{"the connection going gives it back however it was left", 4, "pause", true, 4, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &session{}
			s.claim = tc.claim
			s.asked.Store(tc.asked)

			claim, after := s.released(tc.now)

			if claim != tc.wantClaim || after != tc.wantAfter {
				t.Errorf("released(now = %v) = (%d, %v), want (%d, %v)",
					tc.now, claim, after, tc.wantClaim, tc.wantAfter)
			}
		})
	}
}

// A stop the room asked for is given back at once, on its own request rather than on the server's answer
// to it. Music Assistant has usually ended the stream already — that is what a pause on its side is — and
// it sends only what changes, so it answers a stop with silence. A release waiting for that answer left
// the room held, showing a track nobody could get rid of, until the connection dropped.
//
// At once, and not after the grace, because the grace is for a handover: it is there so a skip does not
// flash the clock on the way to the next stream, and nothing follows a stop. Held back, it showed the
// stopped track for two seconds after the press, which is the defect finish() had and was measured with.
// The claim is written on the session's own goroutine, so what is tested here is the hand-over of the
// ask; what the run loop then does with it is stopRelease's, tested below.
func TestAStopAsksTheSessionForTheRoom(t *testing.T) {
	s := &session{releaseAsked: make(chan struct{}, 1)}

	s.askRelease()
	select {
	case <-s.releaseAsked:
	default:
		t.Fatal("a stop did not reach the session")
	}

	// A second ask while one is pending is the same ask, and the goroutine that asked is never waited on.
	s.askRelease()
	s.askRelease()
	select {
	case <-s.releaseAsked:
	default:
		t.Fatal("the pending ask was lost")
	}
	select {
	case <-s.releaseAsked:
		t.Error("a second ask was queued behind the first")
	default:
	}
}

// A stop with nothing decoding gives the room back at once; one that arrives while a stream is still
// arriving does not, because what is already buffered would go on playing with the room showing nothing
// and no Stop row left to press. It is remembered instead, and the stream's own end is where it goes back
// — at once rather than after the grace, which ended does when stopAsked is set.
func TestAStopWhileAStreamIsArrivingWaitsForIt(t *testing.T) {
	s := &session{}
	if !s.stopRelease() {
		t.Error("a stop with nothing being decoded waited for a stream")
	}
	if s.stopAsked {
		t.Error("a stop with nothing being decoded was remembered for later")
	}

	s.dec = fakeDecoder{}
	if s.stopRelease() {
		t.Error("a stop went back at once while a stream was still being decoded")
	}
	if !s.stopAsked {
		t.Fatal("the stop was not remembered for the stream's end")
	}
}

// fakeDecoder is a decoder that does nothing, for the tests that only ask whether one is there.
type fakeDecoder struct{}

func (fakeDecoder) decode([]byte) ([]int16, error) { return nil, nil }
func (fakeDecoder) close() error                   { return nil }

// stateSent is the first client/state a session sends when act runs, read off a real socket.
func stateSent(t *testing.T, clock *ssync.ClockSync, act func(*session)) (payload map[string]any, raw []byte) {
	t.Helper()
	got := make(chan []byte, 1)
	up := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		_, b, err := c.ReadMessage()
		if err == nil {
			got <- b
		}
	}))
	defer srv.Close()

	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	s := &session{client: protocol.NewClientFromConn(protocol.Config{}, conn), clock: clock}
	act(s)

	var b []byte
	select {
	case b = <-got:
	case <-time.After(5 * time.Second):
		t.Fatal("no client/state arrived")
	}
	var msg struct {
		Type    string         `json:"type"`
		Payload map[string]any `json:"payload"`
	}
	if err := json.Unmarshal(b, &msg); err != nil {
		t.Fatal(err)
	}
	if msg.Type != "client/state" {
		t.Fatalf("type = %q: %s", msg.Type, b)
	}
	return msg.Payload, b
}

// converged is a clock filter that has had a few good rounds, as the clock loop leaves it.
func converged() *ssync.ClockSync {
	c := ssync.NewClockSync()
	now := time.Now().UnixMicro()
	for i := range int64(8) {
		t1 := now + i*1000
		c.ProcessSyncResponse(t1, t1+500, t1+600, t1+1100)
	}
	return c
}

// sampled is the clock loop after a burst whose best round took rtt in the network: the round goes in
// through feed, as measure has it, and noteClock follows.
func sampled(rtt time.Duration) func(*session) {
	return func(s *session) {
		t1 := time.Now().UnixMicro()
		s.feed(t1, t1+rtt.Microseconds()/2, t1+rtt.Microseconds()/2+100, t1+rtt.Microseconds()+100)
		s.noteClock()
	}
}

// A player that lists the volume and mute commands says both in every client/state, the off and zero
// values too. The library's PlayerState drops them, so after a mute, an unmute and a volume change,
// Music Assistant showed the device muted while it played, and aiosendspin called it non-compliant.
// This reads what actually crossed the socket.
func TestStateSaysMutedAndVolumeEvenWhenOff(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	if err := config.Set().Speaker().Volume(0); err != nil {
		t.Fatal(err)
	}

	payload, b := stateSent(t, ssync.NewClockSync(), sampled(time.Millisecond))
	p, _ := payload["player"].(map[string]any)
	if m, ok := p["muted"]; !ok || m != false {
		t.Errorf("muted = %v (present %v), want false: %s", m, ok, b)
	}
	if v, ok := p["volume"]; !ok || v != float64(0) {
		t.Errorf("volume = %v (present %v), want 0: %s", v, ok, b)
	}
	if p["state"] != "synchronized" || payload["available"] != true {
		t.Errorf("state = %v, available = %v, want synchronized and true: %s", p["state"], payload["available"], b)
	}
}

// A level moved on the device - Home Assistant, the buttons, a voice request - goes to the server at the
// level just applied, not the saved one, which is written only after the hook has run. Music Assistant's
// slider stayed where it was before this (techo5-athena#3).
func TestALevelMovedOnTheDeviceIsReported(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	if err := config.Set().Speaker().Volume(0); err != nil {
		t.Fatal(err)
	}

	step := speaker.VolumeSteps / 2
	payload, b := stateSent(t, converged(), func(s *session) {
		telling(t, s)
		s.levelMoved(step)
	})
	p, _ := payload["player"].(map[string]any)
	if v := p["volume"]; v != float64(step*100/speaker.VolumeSteps) {
		t.Errorf("volume = %v, want %d: %s", v, step*100/speaker.VolumeSteps, b)
	}
}

// What answers a command, and what a new connection says, is the level the speaker is at too: an add-on's
// level is saved only once it has settled, so the saved one can be seconds old.
func TestReportedSaysTheLevelNotTheSavedOne(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	if err := config.Set().Speaker().Volume(0); err != nil {
		t.Fatal(err)
	}

	step := speaker.VolumeSteps / 2
	payload, b := stateSent(t, converged(), func(s *session) {
		s.levelMoved(step)
		s.reported()
	})
	p, _ := payload["player"].(map[string]any)
	if v := p["volume"]; v != float64(step*100/speaker.VolumeSteps) {
		t.Errorf("volume = %v, want %d: %s", v, step*100/speaker.VolumeSteps, b)
	}
}

// A mute or unmute on the device - Home Assistant, or a volume button bringing a muted speaker back -
// goes to the server too. Before, the state carried only the mute the server had set, so a button press
// after Music Assistant's mute told it muted again while the speaker played.
func TestAMuteOnTheDeviceIsReported(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))

	payload, b := stateSent(t, converged(), func(s *session) {
		telling(t, s)
		s.muteMoved(true)
	})
	p, _ := payload["player"].(map[string]any)
	if p["muted"] != true {
		t.Errorf("muted = %v, want true: %s", p["muted"], b)
	}
}

// telling starts a session's sender, as run does, for as long as the test.
func telling(t *testing.T, s *session) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s.changed = make(chan struct{}, 1)
	s.live.Store(true)
	go s.tell(ctx)
}

// The spec: a player must not say it is available before its clock filter has a first sample. Before
// the first round it says false, and the clock loop says true once one has gone in.
func TestNotAvailableUntilTheClockHasASample(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))

	payload, b := stateSent(t, ssync.NewClockSync(), (*session).reported)
	if payload["available"] != false {
		t.Errorf("available = %v before any clock round, want false: %s", payload["available"], b)
	}

	payload, b = stateSent(t, ssync.NewClockSync(), sampled(time.Millisecond))
	if payload["available"] != true {
		t.Errorf("available = %v after the first clock round, want true: %s", payload["available"], b)
	}
}

// A clock that has not been fed through the clock loop says nothing, even one whose quality reads good:
// it is the first round going in that makes the player available, not a quality reading.
func TestNoteClockWaitsForAFedRound(t *testing.T) {
	s := &session{clock: converged()}
	s.noteClock() // no round fed through the loop: nothing to say, and no client needed
	if s.clocked.Load() {
		t.Fatal("available before the clock loop fed a round")
	}
}

// A server over a VPN at 270 ms: the filter's error starts at half that, far over the 5 ms CheckQuality
// calls lost, and took about two hours of rounds to come under it, while Music Assistant sent nothing to
// a player not available (#943). The first round is enough.
func TestAvailableAfterOneSlowRound(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))

	clock := ssync.NewClockSync()
	payload, b := stateSent(t, clock, sampled(270*time.Millisecond))
	if clock.CheckQuality() != ssync.QualityLost {
		t.Fatal("a 270 ms round should leave the clock reading lost, or this test proves nothing")
	}
	if payload["available"] != true {
		t.Errorf("available = %v after one 270 ms round, want true: %s", payload["available"], b)
	}
}

// Once said, available stays: CheckQuality reads lost again 5 s after a round, and rounds are further
// apart than that, so a player following it would drop out of the group between rounds.
func TestAvailableLatchesOnceSampled(t *testing.T) {
	s := &session{clock: ssync.NewClockSync()}
	s.clocked.Store(true) // as noteClock leaves it after the first round
	s.fed.mark(time.Now().Add(-time.Minute))
	if s.clock.CheckQuality() != ssync.QualityLost {
		t.Fatal("a fresh clock should read lost")
	}
	s.noteClock() // a lost reading between rounds: nothing to say, and no client needed
	if !s.clocked.Load() {
		t.Fatal("available was taken back by a lost reading between rounds")
	}
}

// A connection's first stream follows nothing, so its first chunk is not measured against a previous one.
// It was, against the zero a session starts with: Music Assistant's clock counts from its own start, and
// the log said the previous stream had ended 24 days ago and the new one overlapped it by as much,
// which sent a hang that was the network's looking for a cause in the player (techo5-dot#138).
func TestAConnectionsFirstStreamFollowsNothing(t *testing.T) {
	const now = 2_111_850_806_000 // a server up 24 days, in its microseconds
	s := &session{out: newOut(nil)}

	got := attrs(s.firstChunk(now+263_000, now))
	if _, ok := got["prev_last_lead_ms"]; ok {
		t.Errorf("first stream of a connection: %v, want no prev_last_lead_ms", got)
	}
	if _, ok := got["overlap_ms"]; ok {
		t.Errorf("first stream of a connection: %v, want no overlap_ms", got)
	}
	if got["lead_ms"] != int64(263) {
		t.Errorf("lead_ms = %v, want 263", got["lead_ms"])
	}

	// A stream after one this connection played is measured against that one's last chunk.
	s.lastTS, s.played = now+5_000_000, true
	got = attrs(s.firstChunk(now+1_000_000, now))
	if got["prev_last_lead_ms"] != int64(5000) || got["overlap_ms"] != int64(4000) {
		t.Errorf("a following stream: %v, want prev_last_lead_ms 5000 and overlap_ms 4000", got)
	}
}

func attrs(kv []any) map[string]any {
	m := map[string]any{}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i].(string)] = kv[i+1]
	}
	return m
}
