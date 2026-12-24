package nearest

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/announce"
	"github.com/HuskerMinion/techo5/echod/internal/feature/web"
)

const word = "lantern"

var stateOnce sync.Once

// house is a device taking part, with one other device to ask and the clock and the window in the
// test's hands. What it would do to the turn is written down instead of done.
type house struct {
	n      *Nearest
	now    time.Time
	later  []func()
	opened []time.Time
	faint  []time.Time
	// clarity is what each turn opened by wokeClear was told the wake was heard with, chimedAt when
	// its sound had played (zero: the turn plays it), and overTurn whether any claim in the contest
	// was made over a running turn (#102).
	clarity   []float64
	chimedAt  []time.Time
	overTurn  []bool
	faintOver []bool
	// chimes is the wake sounds played as the word was heard (#727), by slot; noChime makes chime play
	// none, as the voice feature does over a ring, a call slot or a muted microphone.
	chimes     []int
	noChime    bool
	at0        int
	sent       []claim
	sentTurns  []turnState
	refreshers []func()
	mine       *pending
}

func newHouse(t *testing.T) *house {
	t.Helper()
	stateOnce.Do(func() { config.Use(filepath.Join(t.TempDir(), "state.json")) })
	if err := config.Set().Home().HouseWord(word); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Nearest().WindowMs(300); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Nearest().Offset(0); err != nil {
		t.Fatal(err)
	}
	h := &house{now: time.Date(2026, 10, 17, 7, 0, 0, 0, time.UTC)}
	n := build()
	n.enabled = true
	n.busy = func() bool { return false }
	n.cancel = func() {}
	n.canAnswer = func(int) bool { return true }
	n.wakeWord = func(int) string { return "okay_nabu" }
	n.score = func() float64 { return 20 }
	n.hears = func() bool { return true }
	n.onCall = func() bool { return false }
	n.interrupting = func() bool { return false }
	n.peers = func() []announce.Peer { return []announce.Peer{{Name: "Kitchen", Address: "192.0.2.1", Port: 8181}} }
	n.fanout = func(_ []announce.Peer, mine *pending) { h.sent = append(h.sent, mine.claim); h.mine = mine }
	n.tellTurn = func(_ []announce.Peer, ts turnState) { h.sentTurns = append(h.sentTurns, ts) }
	n.now = func() time.Time { return h.now }
	n.after = func(_ time.Duration, f func()) { h.later = append(h.later, f) }
	n.afterRefresh = func(_ time.Duration, f func()) func() {
		active := true
		h.refreshers = append(h.refreshers, func() {
			if active {
				f()
			}
		})
		return func() { active = false }
	}
	n.woke = func(_ int, at time.Time) { h.opened = append(h.opened, at) }
	n.wokeNow = func(int) { h.at0++ }
	n.wokeClear = func(_ int, at time.Time, clarity float64, chimed time.Time, overTurn bool) {
		h.opened = append(h.opened, at)
		h.clarity = append(h.clarity, clarity)
		h.chimedAt = append(h.chimedAt, chimed)
		h.overTurn = append(h.overTurn, overTurn)
	}
	n.chime = func(slot int) time.Time {
		if h.noChime {
			return time.Time{}
		}
		h.chimes = append(h.chimes, slot)
		return h.now
	}
	n.faint = func(_ int, at time.Time, _ float64, overTurn bool) {
		h.faint = append(h.faint, at)
		h.faintOver = append(h.faintOver, overTurn)
	}
	h.n = n
	return h
}

// wait lets the window go by.
func (h *house) wait(d time.Duration) {
	h.now = h.now.Add(d)
	for _, f := range h.later {
		f()
	}
	h.later = nil
}

// claimFrom is a claim from another device arriving now, and whether it was told the word was answered
// here.
func (h *house) claimFrom(name string, score float64) bool {
	return h.n.took(claim{From: name, Turn: "t", Word: "okay_nabu", Score: score})
}

func TestOffAnswersAtOnce(t *testing.T) {
	h := newHouse(t)
	h.n.enabled = false
	h.n.Woke(0)
	if h.at0 != 1 || len(h.later) != 0 {
		t.Errorf("off: answered at once %d times, waiting %d", h.at0, len(h.later))
	}
}

func TestNobodyToAskAnswersAtOnce(t *testing.T) {
	h := newHouse(t)
	h.n.peers = func() []announce.Peer { return nil }
	h.n.Woke(0)
	if h.at0 != 1 || len(h.sent) != 0 {
		t.Errorf("alone: answered at once %d times, sent %d claims", h.at0, len(h.sent))
	}
}

// Only devices that can hear are asked: a Skylight never claims a wake word, so a house of it alone is
// a house of one, and the turn opens at once. A device that says nothing either way is asked.
func TestADeviceThatCannotHearIsNotAsked(t *testing.T) {
	h := newHouse(t)
	h.n.peers = func() []announce.Peer {
		return []announce.Peer{{Name: "Office Skylight", Address: "192.0.2.2", NoMicrophone: true}}
	}
	h.n.Woke(0)
	if h.at0 != 1 || len(h.sent) != 0 || len(h.later) != 0 {
		t.Errorf("with only a Skylight: answered at once %d times, sent %d claims, waiting %d", h.at0, len(h.sent), len(h.later))
	}

	h = newHouse(t)
	var asked []announce.Peer
	h.n.peers = func() []announce.Peer {
		return []announce.Peer{{Name: "Kitchen", Address: "192.0.2.1"}, {Name: "Office Skylight", Address: "192.0.2.2", NoMicrophone: true}}
	}
	h.n.fanout = func(p []announce.Peer, mine *pending) { asked = p; h.sent = append(h.sent, mine.claim) }
	h.n.Woke(0)
	if h.at0 != 0 || len(asked) != 1 || asked[0].Name != "Kitchen" {
		t.Errorf("asked %v, answered at once %d times; want only the Kitchen asked", asked, h.at0)
	}
}

// A device without microphones takes no claims: it has no wake word to weigh them against.
func TestADeviceWithoutMicrophonesTakesNoClaims(t *testing.T) {
	h := newHouse(t)
	if !h.n.open() {
		t.Fatal("not open with a house word and the switch on")
	}
	h.n.hears = func() bool { return false }
	if h.n.open() {
		t.Error("a Skylight takes claims")
	}
}

func TestNoHouseWordAnswersAtOnce(t *testing.T) {
	h := newHouse(t)
	if err := config.Set().Home().HouseWord(""); err != nil {
		t.Fatal(err)
	}
	h.n.Woke(0)
	if h.at0 != 1 {
		t.Error("with no house word to sign with, the device did not answer at once")
	}
}

// A wake word heard while a turn is running here (listening) is claimed with no lead (#102), rather
// than passed straight to the turn without a decision.
func TestBusyWakeWordIsClaimed(t *testing.T) {
	h := newHouse(t)
	h.n.busy = func() bool { return true }
	h.n.Woke(0)
	if h.at0 != 0 || len(h.sent) != 1 || h.sent[0].Score != 20 {
		t.Errorf("busy wake: answered at once %d times, claims %+v; want one claim at 20", h.at0, h.sent)
	}
}

// A device that could not answer does not claim, so it cannot silence one that could.
func TestADeviceThatCannotAnswerDoesNotClaim(t *testing.T) {
	h := newHouse(t)
	h.n.canAnswer = func(int) bool { return false }
	h.n.Woke(0)
	if len(h.sent) != 0 || h.at0 != 1 {
		t.Errorf("sent %d claims, passed on %d times; want none sent and passed on as before", len(h.sent), h.at0)
	}
}

func TestNoAnswerFromTheOthersAnswersAfterTheWindow(t *testing.T) {
	h := newHouse(t)
	heard := h.now
	h.n.Woke(0)
	if len(h.sent) != 1 || h.sent[0].Score != 20 {
		t.Fatalf("claims sent: %+v", h.sent)
	}
	if len(h.opened) != 0 {
		t.Fatal("the turn opened before the window ended")
	}
	h.wait(300 * time.Millisecond)
	if len(h.opened) != 1 || !h.opened[0].Equal(heard) {
		t.Errorf("after the window with nothing heard: opened %v, want once, at the wake", h.opened)
	}
}

func TestABetterClaimInTheWindowStandsThisOneDown(t *testing.T) {
	h := newHouse(t)
	h.n.Woke(0)
	h.now = h.now.Add(120 * time.Millisecond)
	h.claimFrom("Kitchen", 26)
	h.wait(180 * time.Millisecond)
	if len(h.opened) != 0 {
		t.Error("answered though another device heard it better")
	}
}

func TestAWorseClaimDoesNot(t *testing.T) {
	h := newHouse(t)
	h.n.Woke(0)
	h.claimFrom("Kitchen", 12)
	h.wait(300 * time.Millisecond)
	if len(h.opened) != 1 {
		t.Error("a device that heard it worse kept this one from answering")
	}
}

// A device that heard the word first and better has already claimed it by the time this one hears it.
func TestABetterClaimJustBeforeCounts(t *testing.T) {
	h := newHouse(t)
	h.claimFrom("Kitchen", 30)
	h.now = h.now.Add(200 * time.Millisecond)
	h.n.Woke(0)
	h.wait(300 * time.Millisecond)
	if len(h.opened) != 0 {
		t.Error("a better claim from just before this wake did not count")
	}
}

func TestAnOldClaimDoesNotCount(t *testing.T) {
	h := newHouse(t)
	h.claimFrom("Kitchen", 30)
	h.now = h.now.Add(2 * time.Second)
	h.n.Woke(0)
	h.wait(300 * time.Millisecond)
	if len(h.opened) != 1 {
		t.Error("a claim from an earlier wake word kept this one from answering")
	}
}

func TestATieGoesToTheNameThatSortsFirst(t *testing.T) {
	if !better(claim{From: "Den", Score: 20}, claim{From: "Office", Score: 20}, false) {
		t.Error("Den should win a tie with Office")
	}
	if better(claim{From: "Office", Score: 20}, claim{From: "Den", Score: 20}, false) {
		t.Error("Office should lose a tie with Den")
	}
}

// Measured claims compare the score rounded to the dB, then the mean standout, then the exact score, then the name.
func TestTheMeanBreaksANearTie(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	order := []claim{
		{From: "e", Score: 20, Mean: f(1)},   // ahead once rounded to the dB beats a higher mean
		{From: "d", Score: 9.6, Mean: f(8)},  // rounded to the same dB, the mean decides
		{From: "c", Score: 10.4, Mean: f(5)}, // then the exact score
		{From: "a", Score: 10, Mean: f(5)},   // then the name
		{From: "b", Score: 10, Mean: f(5)},
	}
	for i := range order {
		for j := range order {
			if got, want := better(order[i], order[j], true), i < j; got != want {
				t.Fatalf("better(%s, %s) = %v, want %v", order[i].From, order[j].From, got, want)
			}
		}
	}
}

// An older device compares score, then name. Whenever one claim in the contest lacks the mean, a
// newer device must pick the same winner.
func TestOldAndNewDecidersAgree(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	old := func(a, b claim) bool {
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		return a.From < b.From
	}
	winner := func(claims []claim, cmp func(a, b claim) bool) string {
		best := claims[0]
		for _, c := range claims[1:] {
			if cmp(c, best) {
				best = c
			}
		}
		return best.From
	}
	contests := [][]claim{
		{{From: "old", Score: 10.4}, {From: "new", Score: 9.6, Mean: f(80)}},
		{{From: "old", Score: 10}, {From: "new", Score: 10, Mean: f(80)}},
		{{From: "z-old", Score: 10}, {From: "a-new", Score: 10, Mean: f(1)}, {From: "b-new", Score: 10, Mean: f(90)}},
	}
	for _, claims := range contests {
		measured := true
		for _, c := range claims {
			measured = measured && c.Mean != nil
		}
		if o, n := winner(claims, old), winner(claims, func(a, b claim) bool { return better(a, b, measured) }); o != n {
			t.Fatalf("old decider picks %s, new picks %s, for %+v", o, n, claims)
		}
	}
}

func TestAnOlderClaimHasNoMeasurementsOnTheWire(t *testing.T) {
	b, err := json.Marshal(claim{From: "A", Turn: "t", Score: 3})
	if err != nil || strings.Contains(string(b), "mean") {
		t.Fatalf("an unmeasured claim sends measurements: %s, %v", b, err)
	}
	n := &Nearest{mean: func() float64 { return 40 }}
	if n.measured(false) != nil {
		t.Fatal("a word that is not a wake word should not be measured")
	}
	if e := n.measured(true); e == nil || *e != 40 {
		t.Fatal("a wake word should be measured")
	}
}

func TestTheOffsetIsAdded(t *testing.T) {
	h := newHouse(t)
	if err := config.Set().Nearest().Offset(-8); err != nil {
		t.Fatal(err)
	}
	h.n.Woke(0)
	if len(h.sent) != 1 || h.sent[0].Score != 12 {
		t.Errorf("claimed %+v, want 20 - 8 = 12", h.sent)
	}
}

// A device that has answered keeps the turn: a claim that comes after, however much better, is told the
// word was answered here, and that device stands down.
func TestAnAnsweredTurnIsKept(t *testing.T) {
	h := newHouse(t)
	h.n.Woke(0)
	h.wait(300 * time.Millisecond)
	h.now = h.now.Add(100 * time.Millisecond)
	if !h.claimFrom("Kitchen", 25) {
		t.Error("a late claim was not told the word was answered here")
	}
	if len(h.opened) != 1 {
		t.Errorf("opened %v, want the one turn, kept", h.opened)
	}

	// Long after, a claim is about another wake word.
	h.now = h.now.Add(time.Second)
	if h.claimFrom("Kitchen", 25) {
		t.Error("a claim long after the wake was told it was answered here")
	}

	// Before answering, a claim is only a claim.
	h2 := newHouse(t)
	h2.n.Woke(0)
	if h2.claimFrom("Kitchen", 10) {
		t.Error("a claim inside the window was told the word was answered")
	}
}

// The late device, told so, stands down.
func TestToldItWasAnsweredStandsDown(t *testing.T) {
	h := newHouse(t)
	h.n.Woke(0)
	h.n.answeredElsewhere(h.mine, "Kitchen")
	h.wait(300 * time.Millisecond)
	if len(h.opened) != 0 {
		t.Error("answered though another device already had")
	}
}

// Turning it off while a wake word waits still answers that wake word.
func TestTurningOffDoesNotLoseAWakeWord(t *testing.T) {
	h := newHouse(t)
	h.n.Woke(0)
	h.n.mu.Lock()
	h.n.enabled = false
	h.n.others = nil
	h.n.mu.Unlock()
	h.wait(300 * time.Millisecond)
	if len(h.opened) != 1 {
		t.Error("a wake word waiting when it was turned off was lost")
	}
}

// A failure deciding still answers.
func TestAPanicDecidingStillAnswers(t *testing.T) {
	h := newHouse(t)
	h.n.Woke(0)
	answered := 0
	h.n.wokeClear = func(int, time.Time, float64, time.Time, bool) {
		answered++
		if answered == 1 {
			panic("boom")
		}
	}
	h.wait(300 * time.Millisecond)
	if answered != 2 {
		t.Errorf("answered %d times; the panic should be followed by an answer", answered)
	}
}

func TestSigning(t *testing.T) {
	now := time.Now()
	body := []byte(`{"from":"Kitchen","turn":"a","score":20}`)
	h := sign(word, "Office", body, now)
	if err := verify(word, "office", h, body, now); err != nil {
		t.Fatalf("a good claim: %v", err)
	}
	if err := verify(word, "Office", h, body, now); err != errReplayed {
		t.Errorf("the same claim again: %v, want replayed", err)
	}
	if err := verify(word, "Den", sign(word, "Office", body, now), body, now); err != errUnsigned {
		t.Errorf("a claim for another device: %v", err)
	}
	if err := verify("other", "Office", sign(word, "Office", body, now), body, now); err != errUnsigned {
		t.Errorf("another house: %v", err)
	}
	if err := verify(word, "Office", sign(word, "Office", body, now), []byte(`{"from":"Kitchen","turn":"a","score":99}`), now); err != errUnsigned {
		t.Errorf("a changed claim: %v", err)
	}
	if err := verify(word, "Office", sign(word, "Office", body, now.Add(-10*time.Second)), body, now); err != errStale {
		t.Errorf("an old claim: %v", err)
	}
	if err := verify("", "Office", sign("", "Office", body, now), body, now); err != errUnsigned {
		t.Errorf("no house word: %v", err)
	}
}

func TestReceive(t *testing.T) {
	h := newHouse(t)
	post := func(header string, body []byte) int {
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
		if header != "" {
			req.Header.Set(authHeader, header)
		}
		w := httptest.NewRecorder()
		h.n.receive(w, req)
		return w.Code
	}
	me := config.Get().Device.Name
	body, _ := json.Marshal(claim{From: "Kitchen", Turn: "x", Score: 22})
	if code := post(sign(word, me, body, time.Now()), body); code != http.StatusNoContent {
		t.Fatalf("a good claim: %d", code)
	}
	if len(h.n.others) != 1 || h.n.others[0].From != "Kitchen" {
		t.Errorf("held %+v", h.n.others)
	}
	if code := post("", body); code != http.StatusForbidden {
		t.Errorf("an unsigned claim: %d", code)
	}
	if code := post(sign("other", me, body, time.Now()), body); code != http.StatusForbidden {
		t.Errorf("another house's claim: %d", code)
	}
	if code := post(sign(word, me+"-not", body, time.Now()), body); code != http.StatusForbidden {
		t.Errorf("a claim for another device: %d", code)
	}
	bad := []byte(`not a claim`)
	if code := post(sign(word, me, bad, time.Now()), bad); code != http.StatusBadRequest {
		t.Errorf("a signed body that is not a claim: %d", code)
	}
}

// A claim to a device that has just answered is told so.
func TestReceiveSaysWhenAnsweredHere(t *testing.T) {
	h := newHouse(t)
	h.n.Woke(0)
	h.wait(300 * time.Millisecond)
	body, _ := json.Marshal(claim{From: "Kitchen", Turn: "y", Word: "okay_nabu", Score: 40})
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
	req.Header.Set(authHeader, sign(word, config.Get().Device.Name, body, time.Now()))
	w := httptest.NewRecorder()
	h.n.receive(w, req)
	if w.Code != http.StatusConflict {
		t.Errorf("a late claim was answered %d, want %d", w.Code, http.StatusConflict)
	}
}

// A device sending bad claims is written down once a minute, not once a claim.
func TestBadClaimsAreLoggedSparingly(t *testing.T) {
	now := time.Date(2026, 10, 17, 7, 0, 0, 0, time.UTC)
	warned.Lock()
	warned.at = time.Time{}
	warned.Unlock()
	n := 0
	for i := range 3 {
		warned.Lock()
		quiet := !warned.at.IsZero() && now.Sub(warned.at) < warnEvery
		warned.Unlock()
		if !quiet {
			n++
		}
		warn(now.Add(time.Duration(i)*time.Second), "test")
	}
	if n != 1 {
		t.Errorf("three bad claims in a moment logged %d times, want 1", n)
	}
}

// Two people saying different wake words to two devices at once both get an answer.
func TestADifferentWakeWordIsAnotherWake(t *testing.T) {
	h := newHouse(t)
	h.n.Woke(0)
	h.n.took(claim{From: "Kitchen", Turn: "t", Word: "hey_jarvis", Score: 40})
	h.wait(300 * time.Millisecond)
	if len(h.opened) != 1 {
		t.Error("a louder claim for another wake word kept this one from answering")
	}
	if h.n.took(claim{From: "Kitchen", Turn: "u", Word: "hey_jarvis", Score: 40}) {
		t.Error("a claim for another wake word was told this one was answered")
	}
}

// A device that can no longer answer by the end of the window does not claim the word as answered, and
// passes it on all the same.
func TestCannotAnswerByTheEndOfTheWindow(t *testing.T) {
	h := newHouse(t)
	h.n.Woke(0)
	h.n.canAnswer = func(int) bool { return false }
	h.wait(300 * time.Millisecond)
	if len(h.opened) != 1 {
		t.Error("the wake word was not passed on")
	}
	if h.claimFrom("Kitchen", 10) {
		t.Error("a device that could not answer told another it had")
	}
}

// A refusal saying the word was answered is believed only with the house's proof on it.
func TestOnlyAProvenRefusalStandsDown(t *testing.T) {
	body := []byte(`{"from":"Office","turn":"a","score":20}`)
	header := sign(word, "Kitchen", body, time.Now())
	good := answeredMAC(word, nonceOf(header), "Office", "Kitchen")
	if !answeredBy(word, header, good, "Office", "Kitchen") {
		t.Error("the house's own proof did not check out")
	}
	if answeredBy(word, header, "", "Office", "Kitchen") {
		t.Error("a refusal with no proof was believed")
	}
	if answeredBy(word, header, answeredMAC("other", nonceOf(header), "Office", "Kitchen"), "Office", "Kitchen") {
		t.Error("another house's proof was believed")
	}
	other := sign(word, "Kitchen", body, time.Now())
	if answeredBy(word, other, good, "Office", "Kitchen") {
		t.Error("a proof for another claim was believed")
	}
}

// The whole way: a peer that answers 409 without proof is not believed, one with it is.
func TestPostBelievesOnlyAProvenRefusal(t *testing.T) {
	newHouse(t)
	me := "Office"
	for _, proven := range []bool{false, true} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if proven {
				w.Header().Set(answeredHeader, answeredMAC(word, nonceOf(r.Header.Get(authHeader)), me, "Kitchen"))
			}
			w.WriteHeader(http.StatusConflict)
		}))
		addr := srv.Listener.Addr().(*net.TCPAddr)
		got := post(announce.Peer{Name: "Kitchen", Address: addr.IP.String(), Port: addr.Port}, claim{From: me, Turn: "t", Score: 1})
		srv.Close()
		if got != proven {
			t.Errorf("a 409 with proof %v: believed %v", proven, got)
		}
	}
}

// A claim in the old form, or signed before this program started, is refused: the first keyed the word
// in one hash, the second could be one replayed across a restart.
func TestOldFormAndBeforeTheStartAreRefused(t *testing.T) {
	now := time.Now()
	body := []byte(`{"from":"Kitchen","turn":"a","score":20}`)
	old := "v1" + sign(word, "Office", body, now)[len(version):]
	if err := verify(word, "Office", old, body, now); err != errUnsigned {
		t.Errorf("a v1 claim: %v", err)
	}
	was := started
	started = now.Add(3 * time.Second)
	t.Cleanup(func() { started = was })
	if err := verify(word, "Office", sign(word, "Office", body, now), body, now.Add(3*time.Second)); err != errStale {
		t.Errorf("a claim from before the start: %v", err)
	}
	// The clock set back an hour after the start: a claim signed by it is taken.
	started = now
	if back := now.Add(-time.Hour); verify(word, "Office", sign(word, "Office", body, back), body, back) != nil {
		t.Error("a clock set back after the start refuses every claim")
	}
}

// A claim whose body never arrives whole is answered once its time is up, and its connection closed:
// nothing that has not signed holds the web port.
func TestASlowClaimIsAnsweredAndLetGo(t *testing.T) {
	h := newHouse(t)
	closed := make(chan struct{}, 4)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(h.n.receive))
	srv.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		// Never waits: httptest calls this with its lock held, and Close needs that lock.
		if s == http.StateClosed {
			select {
			case closed <- struct{}{}:
			default:
			}
		}
	}
	srv.Start()
	t.Cleanup(srv.Close)
	for _, header := range []string{"", sign(word, config.Get().Device.Name, []byte("x"), time.Now())} {
		c, err := net.Dial("tcp", srv.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		req := "POST " + path + " HTTP/1.1\r\nHost: x\r\nContent-Length: 1000\r\n"
		if header != "" {
			req += authHeader + ": " + header + "\r\n"
		}
		if _, err := c.Write([]byte(req + "\r\nab")); err != nil {
			t.Fatal(err)
		}
		_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
		buf := make([]byte, 64)
		n, _ := c.Read(buf)
		if !bytes.HasPrefix(buf[:n], []byte("HTTP/1.1 4")) {
			t.Errorf("signed %v: answered %q, want a refusal", header != "", buf[:n])
		}
		select {
		case <-closed:
		case <-time.After(5 * time.Second):
			t.Errorf("signed %v: the connection was kept", header != "")
		}
		c.Close()
	}
}

// A device on a call leads by onCallLead (6 dB): it wins a wake word another device heard about as well,
// the call being what somebody most likely meant, but not one another device heard clearly better, which
// was somebody in that room talking to that device. That lead stays 6 dB even if a turn is also
// thinking or replying here (#102).
func TestOnCallLeadsByAMargin(t *testing.T) {
	if onCallLead != 6 {
		t.Fatalf("onCallLead = %v, want 6", onCallLead)
	}
	for _, c := range []struct {
		name         string
		interrupting bool
		theirs       float64
		opened       bool
	}{
		{"heard about as well elsewhere", false, 20 + onCallLead - 1, true},
		{"heard clearly better elsewhere", false, 20 + onCallLead + 1, false},
		{"on a call while replying, heard about as well elsewhere", true, 20 + onCallLead - 1, true},
		{"on a call while replying, heard clearly better elsewhere", true, 20 + onCallLead + 1, false},
	} {
		h := newHouse(t)
		h.n.onCall = func() bool { return true }
		if c.interrupting {
			h.n.busy = func() bool { return true }
			h.n.interrupting = func() bool { return true }
		}
		h.n.Woke(0)
		if len(h.sent) != 1 || h.sent[0].Score != 20+onCallLead {
			t.Fatalf("%s: claims sent %+v, want one at %v", c.name, h.sent, 20+onCallLead)
		}
		h.claimFrom("Kitchen", c.theirs)
		h.wait(300 * time.Millisecond)
		if got := len(h.opened) == 1; got != c.opened {
			t.Errorf("%s: opened %v, want %v", c.name, got, c.opened)
		}
	}
}

// The next song word goes through the same claims: the device that heard it best acts, the others do not.
func TestAnswerActsOnlyOnTheNearestDevice(t *testing.T) {
	const w = "command:next_song_word"
	acted := 0
	h := newHouse(t)
	h.n.Answer(w, func() bool { return true }, func() { acted++ })
	if acted != 0 || len(h.sent) != 1 || h.sent[0].Word != w {
		t.Fatalf("acted %d, sent %v: it should claim and wait", acted, h.sent)
	}
	h.n.took(claim{From: "Kitchen", Turn: "t", Word: w, Score: 40})
	h.wait(300 * time.Millisecond)
	if acted != 0 {
		t.Errorf("acted %d times with a device that heard it better", acted)
	}

	h = newHouse(t)
	h.n.Answer(w, func() bool { return true }, func() { acted++ })
	h.n.took(claim{From: "Kitchen", Turn: "t", Word: w, Score: 1})
	h.wait(300 * time.Millisecond)
	if acted != 1 {
		t.Errorf("acted %d times as the nearest, want 1", acted)
	}

	// A wake word's claim is not this word's.
	h = newHouse(t)
	h.n.Answer(w, func() bool { return true }, func() { acted++ })
	h.claimFrom("Kitchen", 40)
	h.wait(300 * time.Millisecond)
	if acted != 2 {
		t.Errorf("a wake word's claim stood the command down")
	}

	// With nobody to ask it acts at once.
	h = newHouse(t)
	h.n.peers = func() []announce.Peer { return nil }
	h.n.Answer(w, func() bool { return true }, func() { acted++ })
	if acted != 3 {
		t.Errorf("alone: acted %d, want at once", acted)
	}
}

// A detector that fires again on the same words (#661): the device that answered goes on saying so while
// its turn is open, so the repeat on another device is told so and stands down.
func TestARepeatFiringOfTheSameWordsOpensNoSecondTurn(t *testing.T) {
	h := newHouse(t)
	h.n.Woke(0)
	h.wait(300 * time.Millisecond)
	busy := true
	h.n.busy = func() bool { return busy }
	h.now = h.now.Add(1500 * time.Millisecond)
	if !h.claimFrom("Kitchen", 25) {
		t.Error("a repeat 1.8 s into the turn was not told the word was answered here")
	}
	busy = false
	if h.claimFrom("Kitchen", 25) {
		t.Error("a claim after the turn ended was told it was answered here")
	}
	busy = true
	h.now = h.now.Add(2 * time.Second)
	if h.claimFrom("Kitchen", 25) {
		t.Error("a claim long after the word was told it was answered here, turn or not")
	}

}

// Every device runs bestSince over the claims it heard from the others, and exactly one of them finds
// nobody better: in a near-tie everyone measured, and in one where a claim has no mean (an older
// device, or a wake Home Assistant confirmed).
func TestEachDeviceSeesTheSameWinner(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	at := time.Unix(1000, 0)
	contests := map[string][]claim{
		"measured near-tie": {
			{From: "a", Word: "nora", Score: 10.4, Mean: f(5)},
			{From: "b", Word: "nora", Score: 9.6, Mean: f(8)},
			{From: "c", Word: "nora", Score: 3, Mean: f(9)},
		},
		"one unmeasured": {
			{From: "a", Word: "nora", Score: 10.4, Mean: f(5)},
			{From: "b", Word: "nora", Score: 9.6, Mean: f(8)},
			{From: "old", Word: "nora", Score: 3},
		},
	}
	want := map[string]string{"measured near-tie": "b", "one unmeasured": "a"}
	for name, claims := range contests {
		var winners []string
		for i, mine := range claims {
			n := &Nearest{}
			for j, c := range claims {
				if j != i {
					n.others = append(n.others, arrived{claim: c, at: at})
				}
			}
			if _, beaten := n.bestSince(at.Add(-time.Second), mine); !beaten {
				winners = append(winners, mine.From)
			}
		}
		if len(winners) != 1 || winners[0] != want[name] {
			t.Errorf("%s: devices that think they won: %v, want only %s", name, winners, want[name])
		}
	}
}

// A confirmed claim arrives after one device has decided and before another does. With its mean, every
// device compares the same way, so exactly one of them answers.
func TestALateConfirmedClaimDoesNotSplitTheOrder(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	at := time.Unix(1000, 0)
	a := claim{From: "A", Word: "nora", Score: 10.4, Mean: f(5)}
	b := claim{From: "B", Word: "nora", Score: 9.6, Mean: f(8)}
	u := claim{From: "U", Word: "nora", Score: 9.8, Mean: f(6)}
	views := map[string]struct {
		mine   claim
		others []claim
	}{
		"A, before U's claim": {a, []claim{b}},
		"B, after it":         {b, []claim{a, u}},
		"U":                   {u, []claim{a, b}},
	}
	var winners []string
	for name, v := range views {
		n := &Nearest{}
		for _, c := range v.others {
			n.others = append(n.others, arrived{claim: c, at: at})
		}
		if _, beaten := n.bestSince(at.Add(-time.Second), v.mine); !beaten {
			winners = append(winners, name)
		}
	}
	if len(winners) != 1 || winners[0] != "B, after it" {
		t.Fatalf("devices that answer: %v, want only B", winners)
	}
}

// U runs an older release: its unsure claim comes early with no mean, its confirmed one late. A decides
// before the confirmed claim arrives and B after, but both have seen the unsure one, so both weigh the
// word by score alone, as U does, and only A answers.
func TestAnOlderDevicesUnsureClaimKeepsTheOrder(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	at := time.Unix(1000, 0)
	a := claim{From: "A", Word: "nora", Score: 10.4, Mean: f(5)}
	b := claim{From: "B", Word: "nora", Score: 9.6, Mean: f(8)}
	unsure := claim{From: "U", Word: unsurePrefix + "nora", Score: 9.8}
	u := claim{From: "U", Word: "nora", Score: 9.8}
	views := map[string]struct {
		mine   claim
		others []claim
	}{
		"A, before U's confirmed claim": {a, []claim{unsure, b}},
		"B, after it":                   {b, []claim{unsure, a, u}},
		"U":                             {u, []claim{a, b}},
	}
	var winners []string
	for name, v := range views {
		n := &Nearest{}
		for _, c := range v.others {
			n.others = append(n.others, arrived{claim: c, at: at})
		}
		if _, beaten := n.bestSince(at.Add(-time.Second), v.mine); !beaten {
			winners = append(winners, name)
		}
	}
	if len(winners) != 1 || winners[0] != "A, before U's confirmed claim" {
		t.Fatalf("devices that answer: %v, want only A", winners)
	}
}

// Claims signed with the house word stay on the local network: tailnet and upstream CGNAT addresses are
// refused before connecting, while a home LAN numbered in 100.64.0.0/10 is still let through.
func TestClaimsRefuseTailnetAndCGNATPeers(t *testing.T) {
	wasNets := web.LocalNets
	t.Cleanup(func() { web.LocalNets = wasNets })
	web.LocalNets = func() (bool, []netip.Prefix) {
		return true, []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")}
	}
	for _, bad := range []string{"100.64.0.20:8181", "[fd7a:115c:a1e0::5]:8181", "[::ffff:100.64.0.20]:8181"} {
		if err := claimControl("tcp", bad, nil); err == nil {
			t.Errorf("claimControl(%q) = nil, want refused", bad)
		}
	}
	for _, ok := range []string{"192.0.2.10:8181", "127.0.0.1:8181"} {
		if err := claimControl("tcp", ok, nil); err != nil {
			t.Errorf("claimControl(%q) = %v, want nil", ok, err)
		}
	}

	web.LocalNets = func() (bool, []netip.Prefix) {
		return true, []netip.Prefix{netip.MustParsePrefix("100.64.1.0/24")}
	}
	if err := claimControl("tcp", "100.64.1.41:8181", nil); err != nil {
		t.Errorf("claimControl on a 100.64.1.0/24 home LAN = %v, want nil", err)
	}
	if err := claimControl("tcp", "100.64.0.20:8181", nil); err == nil {
		t.Error("claimControl allowed a tailnet address outside the 100.64.1.0/24 home LAN")
	}
}

// WokeAddon passes its exact crossing token when this device wins and drops the crossing at once
// when another device wins the claim.
func TestWokeAddonTokenAndDropOnLoss(t *testing.T) {
	h := newHouse(t)
	var wonTokens []uint64
	var dropped []uint64
	h.n.wokeAddonClear = func(_ int, _ time.Time, _ float64, _ time.Time, _ bool, token uint64) {
		wonTokens = append(wonTokens, token)
	}
	h.n.dropCrossing = func(_ int, token uint64) {
		dropped = append(dropped, token)
	}

	// Lost to a stronger peer claim -> crossing dropped, turn not opened.
	h.n.WokeAddon(0, h.now, 42, false, nil)
	h.claimFrom("Kitchen", 30)
	h.wait(300 * time.Millisecond)
	if len(dropped) != 1 || dropped[0] != 42 || len(wonTokens) != 0 {
		t.Fatalf("on loss: dropped=%v won=%v, want dropped=[42] won=[]", dropped, wonTokens)
	}

	// Won -> exact token passed to wokeAddonClear, nothing dropped.
	h.wait(kept + time.Second)
	h.n.WokeAddon(0, h.now, 43, false, nil)
	h.wait(300 * time.Millisecond)
	if len(wonTokens) != 1 || wonTokens[0] != 43 || len(dropped) != 1 {
		t.Fatalf("on win: dropped=%v won=%v, want dropped=[42] won=[43]", dropped, wonTokens)
	}
}

// Add-on wake words skip Home Assistant's faint verifier even when OnHA.Confirm and
// ConfirmBelowScore are enabled and the standout clarity is below the threshold: they chime early,
// mark the claim answered (not provisional), and open directly without calling faint.
func TestWokeAddonSkipsFaintConfirm(t *testing.T) {
	h := newHouse(t)
	if err := config.Set().OnHA().Confirm(true); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().OnHA().ConfirmBelowScore(25); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = config.Set().OnHA().Confirm(false)
		_ = config.Set().OnHA().ConfirmBelowScore(0)
	})

	h.n.wakeWord = func(int) string { return "addon_porcupine:jarvis" }
	h.n.score = func() float64 { return 8 } // well below ConfirmBelowScore (25)

	var wonTokens []uint64
	h.n.wokeAddonClear = func(_ int, _ time.Time, _ float64, _ time.Time, _ bool, token uint64) {
		wonTokens = append(wonTokens, token)
	}

	h.n.WokeAddon(0, h.now, 77, false, nil)
	h.wait(300 * time.Millisecond)

	if len(h.faint) != 0 {
		t.Fatalf("add-on wake called faint verifier: %v", h.faint)
	}
	if len(wonTokens) != 1 || wonTokens[0] != 77 {
		t.Fatalf("wonTokens = %v, want [77]", wonTokens)
	}
	if h.mine == nil || h.mine.provisional || !h.mine.answered {
		t.Fatalf("mine = %+v, want answered=true provisional=false", h.mine)
	}
	if len(h.chimes) != 1 || h.chimes[0] != 0 {
		t.Fatalf("early chimes = %v, want [0]", h.chimes)
	}
}

// Gated WokeAddon anchors the nearest-device claim to now even if the caller passes an older endAt,
// so a peer claim arriving at now is weighed in the same window.
func TestWokeAddonGatedUsesNowNotOldEndAt(t *testing.T) {
	h := newHouse(t)
	var wonTokens, dropped []uint64
	h.n.wokeAddonClear = func(_ int, _ time.Time, _ float64, _ time.Time, _ bool, token uint64) {
		wonTokens = append(wonTokens, token)
	}
	h.n.dropCrossing = func(_ int, token uint64) {
		dropped = append(dropped, token)
	}

	oldEndAt := h.now.Add(-3500 * time.Millisecond)
	h.n.WokeAddon(0, oldEndAt, 88, true, func(open func()) { open() })
	if h.mine == nil || !h.mine.at.Equal(h.now) {
		t.Fatalf("gated WokeAddon mine.at = %v, want now %v", h.mine.at, h.now)
	}
	h.claimFrom("Kitchen", 35)
	h.wait(300 * time.Millisecond)
	if len(dropped) != 1 || dropped[0] != 88 || len(wonTokens) != 0 {
		t.Fatalf("gated loss: dropped=%v won=%v, want dropped=[88] won=[]", dropped, wonTokens)
	}
}
