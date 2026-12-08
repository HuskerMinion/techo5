package nearest

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/announce"
)

// logEntry is one slog record captured by captureLogs for checking log levels and fields.
type logEntry struct {
	level slog.Level
	msg   string
	attrs map[string]any
}

type logRecorder struct {
	mu      sync.Mutex
	entries []logEntry
}

func (r *logRecorder) Enabled(context.Context, slog.Level) bool { return true }

func (r *logRecorder) Handle(_ context.Context, rec slog.Record) error {
	attrs := map[string]any{}
	rec.Attrs(func(a slog.Attr) bool {
		attrs[a.Key] = a.Value.Any()
		return true
	})
	r.mu.Lock()
	r.entries = append(r.entries, logEntry{level: rec.Level, msg: rec.Message, attrs: attrs})
	r.mu.Unlock()
	return nil
}

func (r *logRecorder) WithAttrs([]slog.Attr) slog.Handler { return r }
func (r *logRecorder) WithGroup(string) slog.Handler      { return r }

func (r *logRecorder) snapshot() []logEntry {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]logEntry, len(r.entries))
	copy(out, r.entries)
	return out
}

func (r *logRecorder) reset() {
	r.mu.Lock()
	r.entries = nil
	r.mu.Unlock()
}

func captureLogs(t *testing.T) *logRecorder {
	t.Helper()
	rec := &logRecorder{}
	prev := slog.Default()
	slog.SetDefault(slog.New(rec))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return rec
}

// Turn-state messages use the same house signing and verification as claims: signed messages from this
// house are accepted, while unsigned messages, messages from another house, replays, wrong-target
// signatures, malformed bodies and non-POST requests are refused (#102).
func TestReceiveTurnSigningAndValidation(t *testing.T) {
	h := newHouse(t)
	send := func(method, header string, body []byte) int {
		req := httptest.NewRequest(method, turnPath, bytes.NewReader(body))
		if header != "" {
			req.Header.Set(authHeader, header)
		}
		w := httptest.NewRecorder()
		h.n.receiveTurn(w, req)
		return w.Code
	}
	me := config.Get().Device.Name
	body, _ := json.Marshal(turnState{From: "Kitchen", Running: true, Seq: 1})

	// Unsigned and wrong-house messages are refused before recording anything.
	if code := send(http.MethodPost, "", body); code != http.StatusForbidden {
		t.Errorf("unsigned turn state: %d, want %d", code, http.StatusForbidden)
	}
	if code := send(http.MethodPost, sign("other", me, body, time.Now()), body); code != http.StatusForbidden {
		t.Errorf("other house turn state: %d, want %d", code, http.StatusForbidden)
	}
	if code := send(http.MethodPost, sign(word, me+"-not", body, time.Now()), body); code != http.StatusForbidden {
		t.Errorf("wrong target turn state: %d, want %d", code, http.StatusForbidden)
	}
	if code := send(http.MethodGet, "", nil); code != http.StatusMethodNotAllowed {
		t.Errorf("GET turn state: %d, want %d", code, http.StatusMethodNotAllowed)
	}
	h.n.mu.Lock()
	running := h.n.runningPeer(h.now)
	h.n.mu.Unlock()
	if running != "" {
		t.Fatalf("refused messages recorded running peer %q", running)
	}

	// A properly signed message is accepted; replaying the exact same header is refused.
	goodHeader := sign(word, me, body, time.Now())
	if code := send(http.MethodPost, goodHeader, body); code != http.StatusNoContent {
		t.Fatalf("signed turn state: %d, want %d", code, http.StatusNoContent)
	}
	if code := send(http.MethodPost, goodHeader, body); code != http.StatusForbidden {
		t.Errorf("replayed turn state: %d, want %d", code, http.StatusForbidden)
	}
	h.n.mu.Lock()
	running = h.n.runningPeer(h.now)
	h.n.mu.Unlock()
	if running != "Kitchen" {
		t.Errorf("running peer = %q, want Kitchen", running)
	}

	// Signed invalid bodies (bad JSON, missing from, zero seq) are rejected as 400.
	for _, bad := range [][]byte{
		[]byte(`not json`),
		[]byte(`{"running":true,"seq":2}`),
		[]byte(`{"from":"Kitchen","running":true,"seq":0}`),
	} {
		if code := send(http.MethodPost, sign(word, me, bad, time.Now()), bad); code != http.StatusBadRequest {
			t.Errorf("signed bad body %s: %d, want %d", bad, code, http.StatusBadRequest)
		}
	}
}

// Started records a peer as running and a newer ended clears it, matching peer names without regard to
// case (#102).
func TestTurnStateStartedThenEndedClears(t *testing.T) {
	h := newHouse(t)
	h.n.tookTurn(turnState{From: "Kitchen", Running: true, Seq: 10})
	h.n.mu.Lock()
	got := h.n.runningPeer(h.now)
	h.n.mu.Unlock()
	if got != "Kitchen" {
		t.Fatalf("after started: runningPeer = %q, want Kitchen", got)
	}

	h.n.tookTurn(turnState{From: "kitchen", Running: false, Seq: 11})
	h.n.mu.Lock()
	got = h.n.runningPeer(h.now)
	h.n.mu.Unlock()
	if got != "" {
		t.Fatalf("after ended: runningPeer = %q, want empty", got)
	}
}

// A stale ended (older or equal seq) does not clear a newer started, and a stale started does not
// revive a newer ended (#102).
func TestStaleEndedDoesNotClearNewerStarted(t *testing.T) {
	h := newHouse(t)
	h.n.tookTurn(turnState{From: "Kitchen", Running: true, Seq: 5})
	h.n.tookTurn(turnState{From: "Kitchen", Running: false, Seq: 4})
	h.n.tookTurn(turnState{From: "Kitchen", Running: false, Seq: 5})

	h.n.Woke(0)
	h.wait(300 * time.Millisecond)
	if len(h.opened) != 1 || len(h.overTurn) != 1 || !h.overTurn[0] {
		t.Fatalf("after stale ended: opened=%d overTurn=%v, want overTurn=true", len(h.opened), h.overTurn)
	}

	// A newer ended clears it, and an older started arriving late cannot revive it.
	h.now = h.now.Add(kept)
	h.n.tookTurn(turnState{From: "Kitchen", Running: false, Seq: 6})
	h.n.tookTurn(turnState{From: "Kitchen", Running: true, Seq: 5})

	h.n.Woke(0)
	h.wait(300 * time.Millisecond)
	if len(h.opened) != 2 || len(h.overTurn) != 2 || h.overTurn[1] {
		t.Fatalf("after ended + stale started: opened=%d overTurn=%v, want overTurn=false", len(h.opened), h.overTurn)
	}
}

// A peer's running state expires after turnTTL without a refresh, and a refresh resets the expiry
// clock (#102).
func TestTurnStateExpiryAndRefresh(t *testing.T) {
	t.Run("expires after turnTTL", func(t *testing.T) {
		h := newHouse(t)
		h.n.tookTurn(turnState{From: "Kitchen", Running: true, Seq: 1})

		h.now = h.now.Add(turnTTL - time.Second)
		h.n.mu.Lock()
		before := h.n.runningPeer(h.now)
		h.n.mu.Unlock()
		if before != "Kitchen" {
			t.Fatalf("at turnTTL-1s: runningPeer = %q, want Kitchen", before)
		}

		h.now = h.now.Add(time.Second)
		h.n.Woke(0)
		h.wait(300 * time.Millisecond)
		if len(h.opened) != 1 || len(h.overTurn) != 1 || h.overTurn[0] {
			t.Fatalf("after turnTTL: opened=%d overTurn=%v, want overTurn=false", len(h.opened), h.overTurn)
		}
	})

	t.Run("refresh extends expiry", func(t *testing.T) {
		h := newHouse(t)
		h.n.tookTurn(turnState{From: "Kitchen", Running: true, Seq: 1})

		h.now = h.now.Add(turnRefresh)
		h.n.tookTurn(turnState{From: "Kitchen", Running: true, Seq: 2})

		// Past the original turnTTL (70 s from start, 50 s from refresh): still running.
		h.now = h.now.Add(turnTTL - 10*time.Second)
		h.n.Woke(0)
		h.wait(300 * time.Millisecond)
		if len(h.opened) != 1 || len(h.overTurn) != 1 || !h.overTurn[0] {
			t.Fatalf("50 s after refresh: opened=%d overTurn=%v, want overTurn=true", len(h.opened), h.overTurn)
		}

		// 10 s later (60 s from refresh): expired.
		h.now = h.now.Add(10 * time.Second)
		h.n.Woke(0)
		h.wait(300 * time.Millisecond)
		if len(h.opened) != 2 || len(h.overTurn) != 2 || h.overTurn[1] {
			t.Fatalf("60 s after refresh: opened=%d overTurn=%v, want overTurn=false", len(h.opened), h.overTurn)
		}
	})
}

// A device winning a wake word skips wake audio when another peer is running a turn even if that peer
// sent no claim (for instance because its own reply drowned the wake word, #102). Command words are
// unaffected.
func TestWinnerSkipsWakeAudioWhenPeerRunningWithNoClaim(t *testing.T) {
	t.Run("Woke", func(t *testing.T) {
		h := newHouse(t)
		h.n.tookTurn(turnState{From: "Kitchen", Running: true, Seq: 1})
		h.n.Woke(0)
		h.wait(300 * time.Millisecond)
		if len(h.opened) != 1 || len(h.overTurn) != 1 || !h.overTurn[0] {
			t.Fatalf("opened=%d overTurn=%v, want one turn with overTurn=true", len(h.opened), h.overTurn)
		}
	})

	t.Run("WokeGated", func(t *testing.T) {
		h := newHouse(t)
		h.n.tookTurn(turnState{From: "Kitchen", Running: true, Seq: 1})
		h.n.WokeGated(0, h.now, func(open func()) { open() })
		h.wait(300 * time.Millisecond)
		if len(h.opened) != 1 || len(h.overTurn) != 1 || !h.overTurn[0] {
			t.Fatalf("opened=%d overTurn=%v, want one turn with overTurn=true", len(h.opened), h.overTurn)
		}
	})

	t.Run("Confirmed", func(t *testing.T) {
		h := newHouse(t)
		h.n.tookTurn(turnState{From: "Kitchen", Running: true, Seq: 1})
		var answer, claimed, overTurn bool
		h.n.Confirmed(0, h.now, 20, 12, nil, func(a, c, o bool) {
			answer, claimed, overTurn = a, c, o
		})
		h.wait(300 * time.Millisecond)
		if !answer || !claimed || !overTurn {
			t.Fatalf("Confirmed: answer=%v claimed=%v overTurn=%v, want all true", answer, claimed, overTurn)
		}
	})

	t.Run("faint win", func(t *testing.T) {
		h := newHouse(t)
		confirmBelow(t, true, 8)
		h.n.score = func() float64 { return 3.7 }
		h.n.tookTurn(turnState{From: "Kitchen", Running: true, Seq: 1})
		h.n.Woke(0)
		h.wait(300 * time.Millisecond)
		if len(h.faint) != 1 || len(h.faintOver) != 1 || !h.faintOver[0] {
			t.Fatalf("faint=%d faintOver=%v, want faintOver=true", len(h.faint), h.faintOver)
		}
	})

	t.Run("command word ignores peer turn state", func(t *testing.T) {
		h := newHouse(t)
		logs := captureLogs(t)
		h.n.tookTurn(turnState{From: "Kitchen", Running: true, Seq: 1})
		acted := 0
		h.n.Answer("command:next_song_word", func() bool { return true }, func() { acted++ })
		h.wait(300 * time.Millisecond)
		if acted != 1 {
			t.Fatalf("acted=%d, want 1", acted)
		}
		for _, e := range logs.snapshot() {
			if e.msg == "nearest device: answering" {
				if over, _ := e.attrs["over_turn"].(bool); over {
					t.Errorf("command word logged over_turn=true: %+v", e.attrs)
				}
			}
		}
	})
}

// Winning keeps wake word audio when no peer is running (never started, or started then ended, #102).
func TestWinnerKeepsWakeAudioWhenNoPeerRunning(t *testing.T) {
	t.Run("no peer turn state", func(t *testing.T) {
		h := newHouse(t)
		h.n.Woke(0)
		h.wait(300 * time.Millisecond)
		if len(h.opened) != 1 || len(h.overTurn) != 1 || h.overTurn[0] {
			t.Fatalf("opened=%d overTurn=%v, want overTurn=false", len(h.opened), h.overTurn)
		}
	})

	t.Run("peer started then ended", func(t *testing.T) {
		h := newHouse(t)
		h.n.tookTurn(turnState{From: "Kitchen", Running: true, Seq: 1})
		h.n.tookTurn(turnState{From: "Kitchen", Running: false, Seq: 2})
		h.n.Woke(0)
		h.wait(300 * time.Millisecond)
		if len(h.opened) != 1 || len(h.overTurn) != 1 || h.overTurn[0] {
			t.Fatalf("opened=%d overTurn=%v, want overTurn=false", len(h.opened), h.overTurn)
		}
	})
}

// Receiving a peer's turn-state message never cancels a turn running on this device: two people may be
// talking to two devices in different rooms (#102).
func TestTurnStateDoesNotCancelRunningTurn(t *testing.T) {
	h := newHouse(t)
	h.n.busy = func() bool { return true }
	canceled := 0
	h.n.cancel = func() { canceled++ }

	h.n.tookTurn(turnState{From: "Kitchen", Running: true, Seq: 1})
	h.n.tookTurn(turnState{From: "Kitchen", Running: false, Seq: 2})
	if canceled != 0 {
		t.Errorf("turn-state messages canceled this device's turn %d times, want 0", canceled)
	}
}

// Local turn start/end broadcasts to hearing peers only (not a Skylight without microphones), refreshes
// while running with strictly increasing sequence numbers, stops refreshing once ended, and does nothing
// when nearest device answers is off (#102).
func TestLocalTurnStateBroadcastAndRefresh(t *testing.T) {
	h := newHouse(t)
	var asked [][]announce.Peer
	h.n.peers = func() []announce.Peer {
		return []announce.Peer{
			{Name: "Kitchen", Address: "192.0.2.1", Port: 8181},
			{Name: "Office Skylight", Address: "192.0.2.2", Port: 8181, NoMicrophone: true},
		}
	}
	h.n.tellTurn = func(peers []announce.Peer, ts turnState) {
		asked = append(asked, peers)
		h.sentTurns = append(h.sentTurns, ts)
	}

	var scheduledDur time.Duration
	h.n.afterRefresh = func(d time.Duration, f func()) func() {
		scheduledDur = d
		active := true
		h.refreshers = append(h.refreshers, func() {
			if active {
				f()
			}
		})
		return func() { active = false }
	}

	// Start: sends started once to Kitchen only; duplicate running transitions (e.g. listening -> replying)
	// send nothing extra.
	h.n.turnStateChanged(true)
	h.n.turnStateChanged(true)
	if len(h.sentTurns) != 1 || !h.sentTurns[0].Running || h.sentTurns[0].Seq == 0 {
		t.Fatalf("after start: sentTurns = %+v, want one Running=true with Seq>0", h.sentTurns)
	}
	if len(asked) != 1 || len(asked[0]) != 1 || asked[0][0].Name != "Kitchen" {
		t.Fatalf("asked peers = %+v, want only Kitchen", asked)
	}
	if scheduledDur != turnRefresh {
		t.Fatalf("refresh scheduled for %v, want %v", scheduledDur, turnRefresh)
	}

	// Periodic refresh while running sends Running=true with a strictly higher Seq.
	h.now = h.now.Add(turnRefresh)
	due := h.refreshers
	h.refreshers = nil
	for _, f := range due {
		f()
	}
	if len(h.sentTurns) != 2 || !h.sentTurns[1].Running || h.sentTurns[1].Seq <= h.sentTurns[0].Seq {
		t.Fatalf("after refresh: sentTurns = %+v, want second Running=true with higher Seq", h.sentTurns)
	}

	// End: sends Running=false with a strictly higher Seq and cancels the pending refresh timer.
	h.n.turnStateChanged(false)
	h.n.turnStateChanged(false)
	if len(h.sentTurns) != 3 || h.sentTurns[2].Running || h.sentTurns[2].Seq <= h.sentTurns[1].Seq {
		t.Fatalf("after end: sentTurns = %+v, want Running=false with higher Seq", h.sentTurns)
	}
	for _, f := range h.refreshers {
		f()
	}
	if len(h.sentTurns) != 3 {
		t.Fatalf("canceled refresh still sent: %+v", h.sentTurns)
	}

	// Disabled: sends nothing.
	h.n.enabled = false
	h.n.turnStateChanged(true)
	h.n.turnStateChanged(false)
	if len(h.sentTurns) != 3 {
		t.Fatalf("disabled device sent turn state: %+v", h.sentTurns)
	}
}

// An older device that does not know turnPath answers 404; postTurn signs the request properly and
// causes no errors beyond a debug log (#102).
func TestOlderDevice404LogsOnlyDebug(t *testing.T) {
	newHouse(t)
	logs := captureLogs(t)

	var gotPath string
	var verifyErr error
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		body, _ := io.ReadAll(r.Body)
		verifyErr = verify(word, "Kitchen", r.Header.Get(authHeader), body, time.Now())
		http.NotFound(w, r)
	}))
	defer srv.Close()

	addr := srv.Listener.Addr().(*net.TCPAddr)
	postTurn(announce.Peer{Name: "Kitchen", Address: addr.IP.String(), Port: addr.Port},
		turnState{From: "Office", Running: true, Seq: 1})

	if gotPath != turnPath {
		t.Fatalf("posted to %q, want %q", gotPath, turnPath)
	}
	if verifyErr != nil {
		t.Fatalf("outgoing turn-state signature did not verify: %v", verifyErr)
	}
	debugCount := 0
	for _, e := range logs.snapshot() {
		if e.level >= slog.LevelInfo {
			t.Errorf("404 on turnPath logged at %v (%q): want Debug only", e.level, e.msg)
		}
		if e.level == slog.LevelDebug {
			debugCount++
		}
	}
	if debugCount == 0 {
		t.Error("expected a Debug log for 404 on turnPath")
	}
}

// End-to-end postTurn -> receiveTurn: turn-state messages log at Debug only, and the winner's
// "nearest device: answering" Info line logs over_turn=true and over_by="<name>" when a peer is
// mid-turn, and omits over_by when idle (#102).
func TestPostTurnEndToEndAndLoggingLevels(t *testing.T) {
	h := newHouse(t)
	logs := captureLogs(t)

	srv := httptest.NewServer(http.HandlerFunc(h.n.receiveTurn))
	defer srv.Close()
	addr := srv.Listener.Addr().(*net.TCPAddr)
	target := announce.Peer{Name: config.Get().Device.Name, Address: addr.IP.String(), Port: addr.Port}

	postTurn(target, turnState{From: "Kitchen", Running: true, Seq: 1})
	for _, e := range logs.snapshot() {
		if e.level >= slog.LevelInfo {
			t.Errorf("turn-state exchange logged at %v (%q): want Debug only", e.level, e.msg)
		}
	}

	logs.reset()
	h.n.Woke(0)
	h.wait(300 * time.Millisecond)
	if len(h.overTurn) != 1 || !h.overTurn[0] {
		t.Fatalf("overTurn = %v, want [true]", h.overTurn)
	}
	found := false
	for _, e := range logs.snapshot() {
		if e.level == slog.LevelInfo && e.msg == "nearest device: answering" {
			found = true
			if over, _ := e.attrs["over_turn"].(bool); !over {
				t.Errorf("answering log over_turn = %v, want true", e.attrs["over_turn"])
			}
			if by, _ := e.attrs["over_by"].(string); by != "Kitchen" {
				t.Errorf("answering log over_by = %q, want Kitchen", by)
			}
		}
	}
	if !found {
		t.Fatal("missing Info log \"nearest device: answering\"")
	}

	// Send ended over HTTP, verify Debug-only logging, then win while idle and verify over_by is omitted.
	logs.reset()
	postTurn(target, turnState{From: "Kitchen", Running: false, Seq: 2})
	for _, e := range logs.snapshot() {
		if e.level >= slog.LevelInfo {
			t.Errorf("turn-state ended logged at %v (%q): want Debug only", e.level, e.msg)
		}
	}

	logs.reset()
	h.now = h.now.Add(kept)
	h.n.Woke(0)
	h.wait(300 * time.Millisecond)
	if len(h.overTurn) != 2 || h.overTurn[1] {
		t.Fatalf("after ended: overTurn = %v, want [true false]", h.overTurn)
	}
	found = false
	for _, e := range logs.snapshot() {
		if e.level == slog.LevelInfo && e.msg == "nearest device: answering" {
			found = true
			if over, _ := e.attrs["over_turn"].(bool); over {
				t.Errorf("idle answering log over_turn = %v, want false", e.attrs["over_turn"])
			}
			if _, hasBy := e.attrs["over_by"]; hasBy {
				t.Errorf("idle answering log unexpectedly had over_by = %v", e.attrs["over_by"])
			}
		}
	}
	if !found {
		t.Fatal("missing idle Info log \"nearest device: answering\"")
	}
}
