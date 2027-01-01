package houseword

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/announce"
)

// A small network of devices in one process: each has a name, a word and an address, and a message to an
// address is served by the device there, as the web port would. sent is every message, by path, for the
// tests that something was never sent.
type network struct {
	mu    sync.Mutex
	at    map[string]*Side
	peers []announce.Peer
	sent  []sent
	clock time.Time
}

type sent struct {
	addr, path string
	body       []byte
}

func newNetwork() *network {
	return &network{at: map[string]*Side{}, clock: time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)}
}

func (nw *network) now() time.Time {
	nw.mu.Lock()
	defer nw.mu.Unlock()
	return nw.clock
}

func (nw *network) wait(d time.Duration) {
	nw.mu.Lock()
	nw.clock = nw.clock.Add(d)
	nw.mu.Unlock()
}

// device is a device on the network, with this word ("" for none) and a peer record saying whether it
// has one.
func (nw *network) device(name, word string) (*Side, *string) {
	addr := strings.ToLower(name) + ":8181"
	var mu sync.Mutex
	w := word
	s := &Side{
		name: func() string { return name },
		word: func() string { mu.Lock(); defer mu.Unlock(); return w },
		setWord: func(v string) error {
			mu.Lock()
			defer mu.Unlock()
			w = v
			return nil
		},
		now: nw.now,
		peers: func() []announce.Peer {
			nw.mu.Lock()
			defer nw.mu.Unlock()
			return append([]announce.Peer(nil), nw.peers...)
		},
		// Each device sends from its own place on the network.
		post: func(ctx context.Context, to, p string, body []byte) (int, []byte, error) {
			return nw.postFrom(strings.ToLower(name), to, p, body)
		},
	}
	nw.mu.Lock()
	nw.at[addr] = s
	nw.peers = append(nw.peers, announce.Peer{Name: name, Address: strings.ToLower(name), Port: 8181, NoWord: word == "",
		Addresses: []string{strings.ToLower(name)}, Seen: nw.clock})
	nw.mu.Unlock()
	if word == "" {
		s.OpenJoin() // opened at the device; the tests of the window close it again
	}
	return s, &w
}

// post is a message from somewhere else on the network: not any of the devices.
func (nw *network) post(ctx context.Context, addr, p string, body []byte) (int, []byte, error) {
	return nw.postFrom("stranger", addr, p, body)
}

// postFrom is a message sent from that place on the network.
func (nw *network) postFrom(from, addr, p string, body []byte) (int, []byte, error) {
	nw.mu.Lock()
	s := nw.at[addr]
	nw.sent = append(nw.sent, sent{addr, p, append([]byte(nil), body...)})
	nw.mu.Unlock()
	if s == nil {
		return 0, nil, errors.New("no such device")
	}
	r := httptest.NewRequest(http.MethodPost, p, bytes.NewReader(body))
	r.RemoteAddr = from + ":40000"
	rec := httptest.NewRecorder()
	s.serve(rec, r)
	return rec.Code, rec.Body.Bytes(), nil
}

// sentTo is how many messages went to that path at that address.
func (nw *network) sentTo(addr, p string) int {
	nw.mu.Lock()
	defer nw.mu.Unlock()
	n := 0
	for _, s := range nw.sent {
		if s.addr == addr && s.path == path+p {
			n++
		}
	}
	return n
}

const word = "correct horse battery staple"

func wordOf(w *string) string { return *w }

// The whole of it: Add, both show the same code, Allow on the new device, Send on the house's, and the new
// device has the word.
func TestHandover(t *testing.T) {
	nw := newNetwork()
	house, _ := nw.device("Kitchen", word)
	den, denWord := nw.device("Den", "")
	var joined []string
	house.joined = func(n string) { joined = append(joined, n) }

	if got := house.Nearby(); len(got) != 1 || got[0].Name != "Den" || got[0].Address != "den" {
		t.Fatalf("nearby %q, want Den", got)
	}
	if got := den.Nearby(); got != nil {
		t.Fatalf("a device with no word offers to add %q", got)
	}
	code, err := house.Add(context.Background(), "den", "")
	if err != nil {
		t.Fatal(err)
	}
	ask := den.Asking()
	if !ask.Up() || ask.From != "Kitchen" {
		t.Fatalf("the new device asks %+v", ask)
	}
	if ask.Code != code || len(code) != 7 || house.Giving().Code != code {
		t.Fatalf("codes %q (house) and %q (new device)", code, ask.Code)
	}
	if !den.TookPress() {
		t.Error("a press while asking is not the handover's")
	}
	nw.wait(pressSettle)
	if !den.Press() || !den.Offer().Allowed {
		t.Fatal("the press did not allow it")
	}
	if den.Asking().Up() || !den.Offer().Allowed {
		t.Fatal("still asking once allowed")
	}
	if err := house.Send(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := wordOf(denWord); got != word {
		t.Fatalf("the new device keeps %q", got)
	}
	if den.Offer().Up() || house.Giving().Up() {
		t.Error("the handover is still up after it is done")
	}
	if len(joined) != 1 || joined[0] != "Den" {
		t.Errorf("joined %q", joined)
	}
	// One handover per Add: the same one again sends nothing.
	if err := house.Send(context.Background()); !errors.Is(err, ErrEnded) {
		t.Errorf("a second send: %v", err)
	}
}

// Send before Allow sends no word, and keeps the handover for when it is allowed.
func TestNothingSentBeforeAllow(t *testing.T) {
	nw := newNetwork()
	house, _ := nw.device("Kitchen", word)
	den, denWord := nw.device("Den", "")
	if _, err := house.Add(context.Background(), "Den", ""); err != nil {
		t.Fatal(err)
	}
	if err := house.Send(context.Background()); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("send before allow: %v", err)
	}
	if nw.sentTo("den:8181", "word") != 0 || wordOf(denWord) != "" {
		t.Fatal("the word was sent before the device was allowed")
	}
	if !house.Giving().Up() {
		t.Fatal("the handover was dropped while waiting")
	}
	den.Allow(den.Asking().ID)
	if err := house.Send(context.Background()); err != nil || wordOf(denWord) != word {
		t.Fatalf("after allow: %v, %q", err, wordOf(denWord))
	}
}

// Declined at the device, or with a wrong id, nothing is sent.
func TestDeclinedSendsNothing(t *testing.T) {
	nw := newNetwork()
	house, _ := nw.device("Kitchen", word)
	den, denWord := nw.device("Den", "")
	if _, err := house.Add(context.Background(), "Den", ""); err != nil {
		t.Fatal(err)
	}
	if den.Allow("not-the-id") {
		t.Fatal("allowed an offer by another id")
	}
	if !den.Decline(den.Asking().ID) {
		t.Fatal("decline did not take")
	}
	if err := house.Send(context.Background()); !errors.Is(err, ErrEnded) {
		t.Fatalf("send after decline: %v", err)
	}
	if nw.sentTo("den:8181", "word") != 0 || wordOf(denWord) != "" {
		t.Fatal("the word was sent to a device that declined")
	}
}

// Cancel on the house's side ends it on the new device too.
func TestCancelOnTheHouseSide(t *testing.T) {
	nw := newNetwork()
	house, _ := nw.device("Kitchen", word)
	den, _ := nw.device("Den", "")
	if _, err := house.Add(context.Background(), "Den", ""); err != nil {
		t.Fatal(err)
	}
	house.CancelAdd(context.Background())
	if den.Offer().Up() || house.Giving().Up() {
		t.Fatal("still up after cancel")
	}
}

// A device that has a word takes none this way: not offered, and refused if asked anyway, even one that
// was typed after the offer came.
func TestADeviceWithAWordTakesNone(t *testing.T) {
	nw := newNetwork()
	house, _ := nw.device("Kitchen", word)
	_, attic := nw.device("Attic", "our own word")
	if _, err := house.Add(context.Background(), "Attic", ""); err == nil {
		t.Fatal("offered to a device that has a word")
	}
	// Its record said it had none (an old record, or a lie): it still refuses.
	nw.mu.Lock()
	for i := range nw.peers {
		nw.peers[i].NoWord = true
	}
	nw.mu.Unlock()
	if _, err := house.Add(context.Background(), "Attic", ""); err == nil {
		t.Fatal("a device with a word took the offer")
	}
	if *attic != "our own word" {
		t.Fatalf("the word was changed to %q", *attic)
	}

	den, denWord := nw.device("Den", "")
	if _, err := house.Add(context.Background(), "Den", ""); err != nil {
		t.Fatal(err)
	}
	den.Allow(den.Asking().ID)
	_ = den.setWord("typed on its page")
	if err := house.Send(context.Background()); err == nil {
		t.Fatal("sent to a device that has a word now")
	}
	if *denWord != "typed on its page" {
		t.Fatalf("the typed word was replaced with %q", *denWord)
	}
}

// An offer runs out after three minutes, and nothing is taken for it after.
func TestAnOfferRunsOut(t *testing.T) {
	nw := newNetwork()
	house, _ := nw.device("Kitchen", word)
	den, denWord := nw.device("Den", "")
	if _, err := house.Add(context.Background(), "Den", ""); err != nil {
		t.Fatal(err)
	}
	den.Allow(den.Asking().ID)
	g := house.out
	nw.wait(offerFor)
	if den.Offer().Up() || house.Giving().Up() {
		t.Fatal("still up after three minutes")
	}
	// Sent anyway, as the house's side had it: refused.
	house.mu.Lock()
	house.out, g.until = g, nw.now().Add(time.Minute)
	house.mu.Unlock()
	if err := house.Send(context.Background()); err == nil || wordOf(denWord) != "" {
		t.Fatalf("an offer that ran out took the word: %v", err)
	}
}

// A message heard on the network and sent again is refused: the word once kept, and before that an offer
// already answered.
func TestReplayRefused(t *testing.T) {
	nw := newNetwork()
	house, _ := nw.device("Kitchen", word)
	den, denWord := nw.device("Den", "")
	if _, err := house.Add(context.Background(), "Den", ""); err != nil {
		t.Fatal(err)
	}
	// The reveal again, on an offer that has had it.
	reveal := lastSent(nw, "reveal")
	if code, _, _ := nw.postFrom("kitchen", "den:8181", path+"reveal", reveal); code != http.StatusGone {
		t.Errorf("a second reveal: %d", code)
	}
	den.Allow(den.Asking().ID)
	if err := house.Send(context.Background()); err != nil {
		t.Fatal(err)
	}
	// The device clears its word (a reset) and hears the old word message again.
	_ = den.setWord("")
	if code, _, _ := nw.postFrom("kitchen", "den:8181", path+"word", lastSent(nw, "word")); code != http.StatusGone {
		t.Errorf("a replayed word: %d", code)
	}
	if wordOf(denWord) != "" {
		t.Fatal("a replayed word was kept")
	}
}

func lastSent(nw *network, p string) []byte {
	nw.mu.Lock()
	defer nw.mu.Unlock()
	for i := len(nw.sent) - 1; i >= 0; i-- {
		if nw.sent[i].path == path+p {
			return nw.sent[i].body
		}
	}
	return nil
}

// A sealed word changed on the way is refused, and ends the offer: nothing is kept, and no second try.
func TestTamperedWordRefused(t *testing.T) {
	nw := newNetwork()
	house, _ := nw.device("Kitchen", word)
	den, denWord := nw.device("Den", "")
	// Every bit of the sealed word flipped in turn would take a while; a byte in the nonce, one in the
	// ciphertext and one in the tag.
	for _, at := range []int{0, 14, -1} {
		den.OpenJoin()
		if _, err := house.Add(context.Background(), "Den", ""); err != nil {
			t.Fatal(err)
		}
		den.Allow(den.Asking().ID)
		real := house.post
		house.post = func(ctx context.Context, addr, p string, body []byte) (int, []byte, error) {
			if p == path+"word" {
				var m wordMsg
				_ = json.Unmarshal(body, &m)
				i := at
				if i < 0 {
					i = len(m.Sealed) - 1
				}
				m.Sealed[i] ^= 1
				body, _ = json.Marshal(m)
			}
			return real(ctx, addr, p, body)
		}
		if err := house.Send(context.Background()); err == nil {
			t.Fatalf("byte %d: a changed word was taken", at)
		}
		house.post = real
		if wordOf(denWord) != "" || den.Offer().Up() {
			t.Fatalf("byte %d: kept %q, offer up %v", at, wordOf(denWord), den.Offer().Up())
		}
		nw.wait(offerWindow) // past the offers' limit
	}
}

// The commitment holds the house's side to its key: a reveal of another key ends the offer.
func TestRevealMustMatchCommitment(t *testing.T) {
	nw := newNetwork()
	_, _ = nw.device("Kitchen", word)
	den, _ := nw.device("Den", "")
	key, nonce, _ := newKey()
	other, _, _ := newKey()
	b, _ := json.Marshal(offerMsg{From: "Kitchen", To: "Den", Commit: commitment(key.PublicKey().Bytes(), nonce)})
	code, body, _ := nw.post(context.Background(), "den:8181", path+"offer", b)
	if code != http.StatusOK {
		t.Fatalf("offer: %d", code)
	}
	var r offerReply
	_ = json.Unmarshal(body, &r)
	b, _ = json.Marshal(revealMsg{ID: r.ID, Pub: other.PublicKey().Bytes(), Nonce: nonce})
	if code, _, _ := nw.post(context.Background(), "den:8181", path+"reveal", b); code != http.StatusForbidden {
		t.Fatalf("a reveal of another key: %d", code)
	}
	if den.Offer().Up() {
		t.Fatal("the offer stands after a reveal that did not match")
	}
}

// A device in the middle, running an exchange of its own with each side, ends up with two different
// codes: the person comparing them sees it. The middle device is as able as either real one, and passes
// everything on as it is meant to.
func TestMiddleGetsTwoCodes(t *testing.T) {
	for range 8 { // a match is one in a million; eight in a row would be one in 10^48
		nw := newNetwork()
		house, _ := nw.device("Kitchen", word)
		den, denWord := nw.device("Den", "")
		// The middle answers for Den towards Kitchen (a record of its own, at its own address) and makes
		// Kitchen's offer to Den itself, as Kitchen.
		toHouse, _ := nw.device("Mallory", "")
		toHouse.name = func() string { return "Den" }
		toDen, _ := nw.device("Mallory2", "stolen-or-ours")
		toDen.name = func() string { return "Kitchen" }
		nw.mu.Lock()
		nw.peers = []announce.Peer{{Name: "Den", Address: "mallory", Port: 8181, NoWord: true}}
		nw.mu.Unlock()

		// Kitchen's offer reaches the middle, which makes its own to Den at once.
		houseCode, err := house.Add(context.Background(), "Den", "")
		if err != nil {
			t.Fatal(err)
		}
		nw.mu.Lock()
		nw.peers = []announce.Peer{{Name: "Den", Address: "den", Port: 8181, NoWord: true}}
		nw.mu.Unlock()
		denCode, err := toDen.Add(context.Background(), "Den", "")
		if err != nil {
			t.Fatal(err)
		}
		if toHouse.Asking().Code != houseCode || den.Asking().Code != denCode {
			t.Fatal("the two exchanges do not show their own codes")
		}
		if houseCode == denCode {
			t.Fatalf("the middle got the same code on both sides: %s", houseCode)
		}
		// Somebody not comparing presses Allow on Den, and Send on Kitchen: the middle gets Kitchen's word
		// sealed for its own exchange only, and can hand Den nothing but its own word, which is what the
		// codes are there to stop. The word sealed for one exchange does not open in the other.
		toHouse.Allow(toHouse.Asking().ID)
		if err := house.Send(context.Background()); err != nil {
			t.Fatal(err)
		}
		sealedForMiddle := lastSent(nw, "word")
		var m wordMsg
		_ = json.Unmarshal(sealedForMiddle, &m)
		den.Allow(den.Asking().ID)
		b, _ := json.Marshal(wordMsg{ID: den.Offer().ID, Sealed: m.Sealed})
		if code, _, _ := nw.postFrom("mallory2", "den:8181", path+"word", b); code != http.StatusForbidden {
			t.Fatalf("a word sealed for another exchange: %d", code)
		}
		if wordOf(denWord) != "" {
			t.Fatal("Den kept a word sealed for another exchange")
		}
	}
}

// A yes not signed with the exchange's key sends nothing: whatever answered is not the device the code
// was shown on.
func TestUnsignedYesSendsNothing(t *testing.T) {
	nw := newNetwork()
	house, _ := nw.device("Kitchen", word)
	den, _ := nw.device("Den", "")
	if _, err := house.Add(context.Background(), "Den", ""); err != nil {
		t.Fatal(err)
	}
	den.Allow(den.Asking().ID)
	real := house.post
	house.post = func(ctx context.Context, addr, p string, body []byte) (int, []byte, error) {
		if p == path+"ready" {
			b, _ := json.Marshal(macReply{MAC: bytes.Repeat([]byte{7}, 32)})
			return http.StatusOK, b, nil
		}
		return real(ctx, addr, p, body)
	}
	if err := house.Send(context.Background()); err == nil {
		t.Fatal("sent on an unsigned yes")
	}
	if nw.sentTo("den:8181", "word") != 0 {
		t.Fatal("the word went out on an unsigned yes")
	}
}

// A second device offering while one offer stands ends both and closes the window: whichever offered
// last is not taken for the one somebody pressed Add on. The sender of the standing offer may make it
// again.
func TestTwoSendersEndBoth(t *testing.T) {
	nw := newNetwork()
	house, _ := nw.device("Kitchen", word)
	den, denWord := nw.device("Den", "")
	other, _ := nw.device("Hall", word)
	if _, err := house.Add(context.Background(), "Den", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := house.Add(context.Background(), "Den", ""); err != nil {
		t.Fatalf("the same sender offering again: %v", err)
	}
	if _, err := other.Add(context.Background(), "Den", ""); err == nil {
		t.Fatal("a second sender's offer was taken")
	}
	if den.Offer().Up() || den.Joining() || !den.Collided() {
		t.Fatalf("after two senders: offer %v, open %v, collided %v", den.Offer().Up(), den.Joining(), den.Collided())
	}
	if den.Press() {
		t.Fatal("a press allowed something")
	}
	if err := house.Send(context.Background()); !errors.Is(err, ErrEnded) || *denWord != "" {
		t.Fatalf("send after two senders: %v, %q", err, *denWord)
	}
	// Opened again, a single offer goes through, and the collision is no longer said.
	den.OpenJoin()
	if den.Collided() {
		t.Fatal("still said after opening again")
	}
	if _, err := house.Add(context.Background(), "Den", ""); err != nil {
		t.Fatal(err)
	}
	den.Allow(den.Asking().ID)
	if err := house.Send(context.Background()); err != nil || *denWord != word {
		t.Fatalf("a single offer after: %v, %q", err, *denWord)
	}
}

// IPv6 senders count by their /64, whatever kind of address: one device minting addresses is one sender.
func TestSourcesBySlash64(t *testing.T) {
	seen := map[string]bool{}
	for i := range 12 {
		r := httptest.NewRequest(http.MethodPost, path+"offer", nil)
		r.RemoteAddr = fmt.Sprintf("[fd00:1:2:3::%x]:40000", i+1)
		seen[source(r)] = true
		r.RemoteAddr = fmt.Sprintf("[fe80::%x%%wlan0]:40000", i+1)
		seen[source(r)] = true
	}
	if len(seen) != 2 {
		t.Fatalf("12 addresses in each of two /64s counted as %d senders: %v", len(seen), seen)
	}
	r := httptest.NewRequest(http.MethodPost, path+"offer", nil)
	r.RemoteAddr = "192.0.2.7:40000"
	if source(r) != "192.0.2.7" {
		t.Fatal(source(r))
	}
}

// Offers are limited by where they come from, so one sender flooding the device before the real Add
// does not stop it; and the house's side limits its own Adds.
func TestRealAddWhileFlooded(t *testing.T) {
	nw := newNetwork()
	house, _ := nw.device("Kitchen", word)
	den, denWord := nw.device("Den", "")
	flood := func() int {
		key, nonce, _ := newKey()
		b, _ := json.Marshal(offerMsg{From: "Kitchen", To: "Den", Commit: commitment(key.PublicKey().Bytes(), nonce)})
		code, _, _ := nw.post(context.Background(), "den:8181", path+"offer", b)
		nw.wait(revealWithin) // never shown: it runs out, and is not standing when the real one comes
		return code
	}
	var codes []int
	for range fromOneAtMost + 1 {
		codes = append(codes, flood())
	}
	if codes[fromOneAtMost-1] != http.StatusOK || codes[fromOneAtMost] != http.StatusTooManyRequests {
		t.Fatalf("a flood from one place was answered %v", codes)
	}
	if _, err := house.Add(context.Background(), "Den", ""); err != nil {
		t.Fatalf("the real Add during a flood: %v", err)
	}
	den.Allow(den.Asking().ID)
	if err := house.Send(context.Background()); err != nil || *denWord != word {
		t.Fatalf("after the flood: %v, %q", err, *denWord)
	}
	// The flood going on while an offer stands ends it, refused for the limits or not: any second
	// offer is a collision (TestACollisionBeforeTheLimits). That is a join kept from finishing, which
	// anything on the network can do; typing the word is the way round it.
	// Adds on the house's side stop at addsAtMost.
	nw.device("Attic", "")
	var err error
	for range addsAtMost {
		_, err = house.Add(context.Background(), "Attic", "")
	}
	if err == nil {
		t.Fatal("no limit on Adds")
	}
}

// Only the device that made an offer can cancel it, or ask anything more about it.
func TestCancelFromElsewhereRefused(t *testing.T) {
	nw := newNetwork()
	house, _ := nw.device("Kitchen", word)
	den, _ := nw.device("Den", "")
	if _, err := house.Add(context.Background(), "Den", ""); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(idMsg{ID: den.Asking().ID})
	for _, p := range []string{"cancel", "ready"} {
		if code, _, _ := nw.post(context.Background(), "den:8181", path+p, b); code != http.StatusGone {
			t.Errorf("%s from elsewhere: %d", p, code)
		}
	}
	if !den.Asking().Up() {
		t.Fatal("canceled from elsewhere")
	}
}

// Outside the window opened at the device, no offer is taken: not after it is stopped, not once it has
// run out, and never on a device with a word.
func TestOffersOnlyWhileOpenToJoin(t *testing.T) {
	nw := newNetwork()
	house, _ := nw.device("Kitchen", word)
	den, denWord := nw.device("Den", "")
	den.CloseJoin()
	if den.Joining() || den.serving() {
		t.Fatal("still open after it was stopped")
	}
	if _, err := house.Add(context.Background(), "Den", ""); err == nil || den.Offer().Up() {
		t.Fatalf("an offer was taken with the device closed: %v", err)
	}
	den.OpenJoin()
	if !den.Joining() || den.JoinUntil().IsZero() {
		t.Fatal("not open once opened")
	}
	nw.wait(joinFor)
	if den.Joining() {
		t.Fatal("still open after three minutes")
	}
	if _, err := house.Add(context.Background(), "Den", ""); err == nil {
		t.Fatal("an offer was taken after the window ran out")
	}
	if *denWord != "" {
		t.Fatal("a word was kept")
	}
	if house.OpenJoin() || house.Joining() {
		t.Fatal("a device with a word opened to join")
	}
}

// Open to join with no offer waiting, a press is not the handover's: the button does what it always does.
func TestPressWithNothingWaiting(t *testing.T) {
	nw := newNetwork()
	den, _ := nw.device("Den", "")
	if !den.Joining() {
		t.Fatal("not open")
	}
	if den.TookPress() || den.Press() {
		t.Fatal("a press with no offer waiting was taken")
	}
}

// An offer meant for another device, or with no name or a name with a line break in it, is refused.
func TestOfferChecks(t *testing.T) {
	nw := newNetwork()
	den, _ := nw.device("Den", "")
	key, nonce, _ := newKey()
	c := commitment(key.PublicKey().Bytes(), nonce)
	for _, m := range []offerMsg{
		{From: "Kitchen", To: "Attic", Commit: c},
		{From: "", To: "Den", Commit: c},
		{From: "Kit\nchen", To: "Den", Commit: c},
		{From: "Kitchen", To: "Den", Commit: c[:8]},
	} {
		b, _ := json.Marshal(m)
		if code, _, _ := nw.post(context.Background(), "den:8181", path+"offer", b); code == http.StatusOK {
			t.Errorf("%+v was taken", m)
		}
	}
	if den.in != nil {
		t.Fatal("an offer stands")
	}
}

// The code and the keys come from the transcript: change any part of it and they change.
func TestSecretsAreBoundToTheTranscript(t *testing.T) {
	a, an, _ := newKey()
	b, bn, _ := newKey()
	t1 := transcript("Kitchen", "Den", a.PublicKey().Bytes(), an, b.PublicKey().Bytes(), bn)
	s1, err := exchange(a, b.PublicKey().Bytes(), t1)
	if err != nil {
		t.Fatal(err)
	}
	s2, _ := exchange(b, a.PublicKey().Bytes(), t1)
	if s1.code != s2.code || !bytes.Equal(s1.seal, s2.seal) {
		t.Fatal("the two sides disagree")
	}
	if !bytes.Equal(t1, transcript("kitchen", "DEN", a.PublicKey().Bytes(), an, b.PublicKey().Bytes(), bn)) {
		t.Fatal("names are not compared without regard to case")
	}
	t2 := transcript("Kitchen", "Attic", a.PublicKey().Bytes(), an, b.PublicKey().Bytes(), bn)
	s3, _ := exchange(a, b.PublicKey().Bytes(), t2)
	if bytes.Equal(s1.seal, s3.seal) {
		t.Fatal("the key does not change with the names")
	}
	sealed, _ := seal(s1.seal, t1, word)
	if _, err := open(s1.seal, t2, sealed); err == nil {
		t.Fatal("a word sealed under one transcript opened under another")
	}
	if got, err := open(s2.seal, t1, sealed); err != nil || got != word {
		t.Fatalf("open: %q, %v", got, err)
	}
	// A key of low order gives everybody the same secret, and is refused.
	if _, err := exchange(a, make([]byte, 32), t1); err == nil {
		t.Fatal("a zero key was taken")
	}
}

func TestPretty(t *testing.T) {
	if got := pretty("012345"); got != "012 345" {
		t.Fatal(got)
	}
}

// offerFrom makes an offer to den from that place on the network, as the named device, and shows its
// key when reveal is set: the codes are up from then.
func offerFrom(t *testing.T, nw *network, from, as string, reveal bool) (int, offerReply) {
	t.Helper()
	key, nonce, _ := newKey()
	pub := key.PublicKey().Bytes()
	b, _ := json.Marshal(offerMsg{From: as, To: "Den", Commit: commitment(pub, nonce)})
	code, body, _ := nw.postFrom(from, "den:8181", path+"offer", b)
	var r offerReply
	_ = json.Unmarshal(body, &r)
	if code != http.StatusOK || !reveal {
		return code, r
	}
	b, _ = json.Marshal(revealMsg{ID: r.ID, Pub: pub, Nonce: nonce})
	if code, _, _ := nw.postFrom(from, "den:8181", path+"reveal", b); code != http.StatusNoContent {
		t.Fatalf("reveal: %d", code)
	}
	return http.StatusOK, r
}

// Send is offered only once the new device has said, signed, that it was allowed there: the house's
// page asks (Check) until it has.
func TestSendHeldUntilAllowed(t *testing.T) {
	nw := newNetwork()
	house, _ := nw.device("Kitchen", word)
	den, _ := nw.device("Den", "")
	if _, err := house.Add(context.Background(), "Den", ""); err != nil {
		t.Fatal(err)
	}
	house.Check(context.Background())
	if g := house.Giving(); !g.Up() || g.Allowed || g.Address != "den" {
		t.Fatalf("before allow: %+v", g)
	}
	den.Allow(den.Asking().ID)
	house.Check(context.Background())
	if !house.Giving().Allowed {
		t.Fatal("not allowed after the device allowed it")
	}
	// Declined there, the page stops showing the handover at the next look.
	if _, err := house.Add(context.Background(), "Den", ""); err != nil {
		t.Fatal(err)
	}
	den.Decline(den.Asking().ID)
	house.Check(context.Background())
	if house.Giving().Up() {
		t.Fatal("still adding a device that declined")
	}
}

// A yes not signed with the exchange's key does not make Send come up.
func TestCheckWantsASignedYes(t *testing.T) {
	nw := newNetwork()
	house, _ := nw.device("Kitchen", word)
	nw.device("Den", "")
	if _, err := house.Add(context.Background(), "Den", ""); err != nil {
		t.Fatal(err)
	}
	inner := house.post
	house.post = func(ctx context.Context, addr, p string, body []byte) (int, []byte, error) {
		if p == path+"ready" {
			b, _ := json.Marshal(macReply{MAC: make([]byte, 32)})
			return http.StatusOK, b, nil
		}
		return inner(ctx, addr, p, body)
	}
	house.Check(context.Background())
	if house.Giving().Allowed {
		t.Fatal("an unsigned yes counted")
	}
}

// The page lists each device nearby with its address and what the network says that is not right about
// it; one not heard saying it is open for longer than a window lasts is not listed; and asking has the
// network looked at.
func TestNearbySaysWhereAndWarns(t *testing.T) {
	nw := newNetwork()
	house, _ := nw.device("Kitchen", word)
	nw.device("Den", "")
	looks := 0
	house.look = func() { looks++ }
	nw.mu.Lock()
	nw.peers[1].Others, nw.peers[1].Was = []string{"mallory"}, "old"
	nw.peers = append(nw.peers, announce.Peer{Name: "Attic", Address: "attic", NoWord: true, Seen: nw.clock.Add(-joinFor)})
	nw.mu.Unlock()
	got := house.Nearby()
	if len(got) != 1 || got[0].Name != "Den" || got[0].Address != "den" || len(got[0].Others) != 1 || got[0].Was != "old" {
		t.Fatalf("nearby %+v", got)
	}
	if looks != 1 {
		t.Fatalf("%d looks", looks)
	}
	if _, err := house.Add(context.Background(), "Den", "den"); err != nil {
		t.Fatal(err)
	}
	if g := house.Giving(); len(g.Others) != 1 || g.Was != "old" {
		t.Fatalf("giving %+v", g)
	}
	// The name answering somewhere else than where the offer went is said too.
	nw.mu.Lock()
	nw.peers[1].Others, nw.peers[1].Was, nw.peers[1].Address = nil, "", "elsewhere"
	nw.mu.Unlock()
	if g := house.Giving(); len(g.Others) != 1 || g.Others[0] != "elsewhere" {
		t.Fatalf("giving after the name moved %+v", g)
	}
}

// Add goes only to the address the page showed: the name somewhere else now is not offered the word.
func TestAddHeldToTheAddressShown(t *testing.T) {
	nw := newNetwork()
	house, _ := nw.device("Kitchen", word)
	nw.device("Den", "")
	if _, err := house.Add(context.Background(), "Den", "mallory"); err == nil {
		t.Fatal("added a device at another address than shown")
	}
	if nw.sentTo("den:8181", "offer") != 0 {
		t.Fatal("an offer went out")
	}
}

// A device whose window has shut turns the offer away, and is not listed again until it says it is open.
func TestAShutWindowIsNotListed(t *testing.T) {
	nw := newNetwork()
	house, _ := nw.device("Kitchen", word)
	den, _ := nw.device("Den", "")
	den.CloseJoin()
	var gone []string
	house.gone = func(name string) { gone = append(gone, name) }
	if _, err := house.Add(context.Background(), "Den", ""); err == nil {
		t.Fatal("added a device not open to join")
	}
	if len(gone) != 1 || gone[0] != "Den" {
		t.Fatalf("gone %q", gone)
	}
}

// Once an offer has shown its code, any second offer ends both and shuts the window, even from the same
// address: a press may have been meant for either. Before it has, its own sender may make it again.
func TestASecondOfferAfterTheCodeEndsBoth(t *testing.T) {
	for _, allow := range []bool{false, true} {
		nw := newNetwork()
		den, _ := nw.device("Den", "")
		offerFrom(t, nw, "kitchen", "Kitchen", true)
		if allow {
			den.Allow(den.Asking().ID)
		}
		if code, _ := offerFrom(t, nw, "kitchen", "Kitchen", false); code != http.StatusConflict {
			t.Fatalf("allowed %v: a second offer from the same address: %d", allow, code)
		}
		if den.Offer().Up() || den.Joining() || !den.Collided() {
			t.Fatalf("allowed %v: the first still stands, or the window is open", allow)
		}
	}
	nw := newNetwork()
	den, _ := nw.device("Den", "")
	offerFrom(t, nw, "kitchen", "Kitchen", false)
	if code, _ := offerFrom(t, nw, "kitchen", "Kitchen", true); code != http.StatusOK || !den.Asking().Up() || den.Collided() {
		t.Fatalf("made again before its code: %d", code)
	}
}

// An offer is held to the exact address it came from: another in the same /64 counts with it against
// the limits, but cannot show its key or cancel it.
func TestAnOfferIsHeldToItsAddress(t *testing.T) {
	nw := newNetwork()
	den, _ := nw.device("Den", "")
	key, nonce, _ := newKey()
	pub := key.PublicKey().Bytes()
	b, _ := json.Marshal(offerMsg{From: "Kitchen", To: "Den", Commit: commitment(pub, nonce)})
	code, body, _ := nw.postFrom("[fd00:1:2:3::1]", "den:8181", path+"offer", b)
	var r offerReply
	_ = json.Unmarshal(body, &r)
	if code != http.StatusOK {
		t.Fatal(code)
	}
	b, _ = json.Marshal(revealMsg{ID: r.ID, Pub: pub, Nonce: nonce})
	if code, _, _ := nw.postFrom("[fd00:1:2:3::2]", "den:8181", path+"reveal", b); code != http.StatusGone {
		t.Fatalf("a reveal from a neighbor in the /64: %d", code)
	}
	if code, _, _ := nw.postFrom("[fd00:1:2:3::1]", "den:8181", path+"reveal", b); code != http.StatusNoContent {
		t.Fatalf("the reveal from the sender: %d", code)
	}
	if a := den.Asking(); a.Address != "fd00:1:2:3::1" {
		t.Fatalf("shown from %q", a.Address)
	}
}

// A press of the button as an offer has only just come is taken, and allows nothing; once it has been up
// pressSettle, a press allows it. The ring pulses from then (Pressable).
func TestAPressWaitsForTheOfferToSettle(t *testing.T) {
	nw := newNetwork()
	house, _ := nw.device("Kitchen", word)
	den, _ := nw.device("Den", "")
	if _, err := house.Add(context.Background(), "Den", ""); err != nil {
		t.Fatal(err)
	}
	if den.Pressable() {
		t.Fatal("pressable at once")
	}
	if !den.Press() || den.Offer().Allowed {
		t.Fatal("a press at once was not taken, or allowed it")
	}
	nw.wait(pressSettle - time.Millisecond)
	if den.Pressable() || (den.Press() && den.Offer().Allowed) {
		t.Fatal("allowed before it settled")
	}
	nw.wait(time.Millisecond)
	if !den.Pressable() || !den.Press() || !den.Offer().Allowed {
		t.Fatal("a press once settled did not allow it")
	}
	if den.Pressable() {
		t.Fatal("still pressable once allowed")
	}
}

// The moments an offer changes at with nobody doing anything are armed when its code is shown: settled,
// and its end, which tells the ring and the screen it has gone. They are stopped as it ends otherwise.
func TestAnOfferArmsItsEnd(t *testing.T) {
	nw := newNetwork()
	house, _ := nw.device("Kitchen", word)
	den, _ := nw.device("Den", "")
	var armed []time.Duration
	var fire []func()
	stopped := 0
	den.after = func(d time.Duration, f func()) func() bool {
		armed, fire = append(armed, d), append(fire, f)
		return func() bool { stopped++; return true }
	}
	// Counted as listeners run: some are run from goroutines of their own.
	var changed atomic.Int32
	den.Changed.Listen(func(struct{}) { changed.Add(1) })
	if _, err := house.Add(context.Background(), "Den", ""); err != nil {
		t.Fatal(err)
	}
	if len(armed) != 3 || armed[0] != pressSettle || armed[1] != offerFor || armed[2] != lookHeard {
		t.Fatalf("armed %v", armed)
	}
	nw.wait(offerFor)
	changed.Store(0)
	fire[1]()
	if den.Offer().Up() || changed.Load() == 0 {
		t.Fatalf("at its end: up %v, changed %d", den.Offer().Up(), changed.Load())
	}
	if stopped != 3 {
		t.Fatalf("%d stopped as it ran out", stopped)
	}
	// Declined, what was armed for it is stopped.
	nw2 := newNetwork()
	house, _ = nw2.device("Kitchen", word)
	den, _ = nw2.device("Den", "")
	stopped = 0
	den.after = func(d time.Duration, f func()) func() bool { return func() bool { stopped++; return true } }
	if _, err := house.Add(context.Background(), "Den", ""); err != nil {
		t.Fatal(err)
	}
	den.Decline(den.Asking().ID)
	if stopped != 3 {
		t.Fatalf("%d stopped on decline", stopped)
	}
}

// The offer says the address it came from, and whether that is where the device of the name it gives is:
// a name given from elsewhere, or one two devices answer to, is flagged.
func TestAnOfferFromElsewhereIsFlagged(t *testing.T) {
	nw := newNetwork()
	nw.device("Kitchen", word)
	den, _ := nw.device("Den", "")
	offerFrom(t, nw, "stranger", "Kitchen", true)
	if a := den.Asking(); a.Address != "stranger" || !a.Elsewhere {
		t.Fatalf("from elsewhere: %+v", a)
	}
	den.Decline(den.Asking().ID)
	offerFrom(t, nw, "kitchen", "Kitchen", true)
	if a := den.Asking(); a.Address != "kitchen" || a.Elsewhere {
		t.Fatalf("from where it is: %+v", a)
	}
	nw.mu.Lock()
	nw.peers[0].Others = []string{"stranger"}
	nw.mu.Unlock()
	if a := den.Asking(); !a.Elsewhere || !a.Doubled {
		t.Fatal("a name two devices answer to was not flagged as that")
	}
}

// An offer turned away makes no key: not one outside the window, and not one over the limits.
func TestNoKeyForAnOfferTurnedAway(t *testing.T) {
	made := 0
	offerKey = func() (*ecdh.PrivateKey, []byte, error) { made++; return newKey() }
	t.Cleanup(func() { offerKey = newKey })
	nw := newNetwork()
	den, _ := nw.device("Den", "")
	den.CloseJoin()
	offerFrom(t, nw, "kitchen", "Kitchen", false)
	den.OpenJoin()
	for range fromOneAtMost + 2 {
		offerFrom(t, nw, "kitchen", "Kitchen", false)
	}
	if made != fromOneAtMost {
		t.Fatalf("%d keys made for %d offers taken", made, fromOneAtMost)
	}
}

// The house's side follows no redirect: a message goes to the device it was sent to, or nowhere.
func TestNoRedirectFollowed(t *testing.T) {
	hit := false
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hit = true }))
	defer elsewhere.Close()
	there := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer there.Close()
	code, _, err := postHTTP(context.Background(), strings.TrimPrefix(there.URL, "http://"), path+"ready", []byte("{}"))
	if err != nil || code != http.StatusTemporaryRedirect || hit {
		t.Fatalf("answered %d, %v; followed %v", code, err, hit)
	}
}

// With the limits used up, an offer standing is still ended by the next one, which is refused: the real
// Add coming late is not turned away for the limits while something else's offer stands.
func TestACollisionBeforeTheLimits(t *testing.T) {
	nw := newNetwork()
	house, _ := nw.device("Kitchen", word)
	den, _ := nw.device("Den", "")
	for i := range offersAtMost - 1 {
		offerFrom(t, nw, fmt.Sprintf("spent%d", i), "Kitchen", false)
		nw.wait(revealWithin)
	}
	if code, _ := offerFrom(t, nw, "rogue", "Kitchen", true); code != http.StatusOK || !den.Asking().Up() {
		t.Fatalf("the last offer the limits allow: %d", code)
	}
	if _, err := house.Add(context.Background(), "Den", ""); err == nil {
		t.Fatal("taken")
	}
	if den.Asking().Up() || !den.Collided() || den.Joining() {
		t.Fatal("the standing offer outlived the real Add")
	}
}

// Once the look an offer asked for is heard, the screen is told if it now reads otherwise, and only
// then.
func TestRelookTellsTheScreen(t *testing.T) {
	nw := newNetwork()
	nw.device("Kitchen", word)
	den, _ := nw.device("Den", "")
	var relook func()
	den.after = func(d time.Duration, f func()) func() bool {
		if d == lookHeard {
			relook = f
		}
		return func() bool { return true }
	}
	var changed atomic.Int32
	den.Changed.Listen(func(struct{}) { changed.Add(1) })
	offerFrom(t, nw, "kitchen", "Kitchen", true)
	if den.Asking().Elsewhere || relook == nil {
		t.Fatal("flagged from where it is, or no relook armed")
	}
	changed.Store(0)
	relook()
	if changed.Load() != 0 {
		t.Fatal("told with nothing changed")
	}
	nw.mu.Lock()
	nw.peers[0].Others = []string{"stranger"}
	nw.mu.Unlock()
	relook()
	if changed.Load() != 1 {
		t.Fatalf("told %d times once it read otherwise", changed.Load())
	}
	// From elsewhere already, and then two devices on the name: other words, so told again.
	den.Decline(den.Asking().ID)
	nw.mu.Lock()
	nw.peers[0].Others = nil
	nw.mu.Unlock()
	offerFrom(t, nw, "stranger", "Kitchen", true)
	if a := den.Asking(); !a.Elsewhere || a.Doubled {
		t.Fatalf("from elsewhere: %+v", a)
	}
	nw.mu.Lock()
	nw.peers[0].Others = []string{"stranger"}
	nw.mu.Unlock()
	changed.Store(0)
	relook()
	if changed.Load() != 1 {
		t.Fatalf("told %d times once it was two devices on the name", changed.Load())
	}
}

// An IPv4 sender is at its name only from the address the record is reached at, not another IPv4 address
// the record lists beside it; an IPv6 sender may be at any the record gives. A name that moved lately is
// at none.
func TestNamedAtByKindOfAddress(t *testing.T) {
	n := &Side{peers: func() []announce.Peer {
		return []announce.Peer{{Name: "Kitchen", Address: "192.0.2.6", Addresses: []string{"192.0.2.6", "192.0.2.66", "2001:db8::6", "2001:db8::7"}},
			{Name: "Den", Address: "192.0.2.5", Addresses: []string{"192.0.2.5"}, Was: "192.0.2.4"}}
	}}
	for _, c := range []struct {
		name, addr string
		at         bool
	}{
		{"Kitchen", "192.0.2.6", true},
		{"Kitchen", "192.0.2.66", false},
		{"Kitchen", "2001:db8::7", true},
		{"Kitchen", "2001:db8::8", false},
		{"Den", "192.0.2.5", false},
	} {
		if at, doubled := n.namedAt(c.name, c.addr); at != c.at || doubled {
			t.Errorf("%s at %s: %v %v, want %v", c.name, c.addr, at, doubled, c.at)
		}
	}
}
