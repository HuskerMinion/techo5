package houseword

import (
	"crypto/ecdh"
	"crypto/hmac"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/HuskerMinion/techo5/echod/internal/feature/web"
)

// The new device's side: it is made an offer, shows the code, and takes the word once whoever is at it
// has allowed it.
//
// The messages, each a POST of JSON to path on the new device:
//
//	offer   {from, to, commit}  -> {id, pub, nonce}  the house's device commits to its key; the new one makes its own
//	reveal  {id, pub, nonce}    -> 204               the house's key, shown against the commitment: both have the code
//	ready   {id}                -> {mac}             asked whether it is allowed: 202 while not, signed once it is
//	word    {id, sealed}        -> {mac}             the word, sealed; signed once kept
//	cancel  {id}                -> 204               the house's side gave up
//
// Anything that does not check out ends the offer: a second try at a reveal or a word is a second
// offer, made from the start and answered at the device again.

// phase is how far an offer has come.
type phase int

const (
	offered phase = iota // the commitment taken, the key not shown yet
	asking               // both keys known: the code is shown and the device asks
	allowed              // allowed at the device: waiting for the word
)

// offer is a handover being made to this device.
type offer struct {
	// src is the address it came from (sender): only from there is anything more about it taken.
	id, from, src string
	commit        []byte
	key           *ecdh.PrivateKey
	pub           []byte
	nonce         []byte
	t             []byte
	sec           secrets
	phase         phase
	at            time.Time // when it arrived
	shown         time.Time // when its code was first shown: the key revealed
	// elsewhere and doubled are what the screen was last told of whether it came from where its name
	// is, and why not (relook).
	elsewhere, doubled bool
}

// settled is whether the offer has been asking for pressSettle: a press of the button allows it only
// then, and only then does the ring pulse.
func (o *offer) settled(now time.Time) bool {
	return o.phase == asking && !now.Before(o.shown.Add(pressSettle))
}

// until is when the offer ends.
func (o *offer) until() time.Time {
	if o.phase == offered {
		return o.at.Add(revealWithin)
	}
	return o.at.Add(offerFor)
}

// Ask is an offer as the device shows it: which device makes it, from what address, and the code to
// compare. The zero Ask is none.
type Ask struct {
	ID, From, Address, Code string
	Until                   time.Time
	// Allowed is an offer allowed at the device, waiting for the word.
	Allowed bool
	// Elsewhere is an offer whose sender is not where the device of the name it gave is on the network,
	// as this device last heard it: something may be using the name of a device in the house. Doubled
	// is why, when it is that two devices answer to the name: the sender may be either.
	Elsewhere, Doubled bool
}

// Up is whether there is an offer.
func (a Ask) Up() bool { return a.ID != "" }

// OpenJoin opens this device to join a house for joinFor: asked for at the device (its setup page,
// behind the let-in), and the only time an offer is taken or the record says the device has no word.
// False for a device that has a word.
func (n *Side) OpenJoin() bool {
	if n.word() != "" {
		return false
	}
	n.mu.Lock()
	n.joinUntil, n.collided = n.now().Add(joinFor), false
	n.offers, n.from = nil, nil // the limits count within one opening: a new one starts them again
	n.mu.Unlock()
	slog.Info("houseword: open to join a house", "for", joinFor)
	n.changed()
	if n.wake != nil {
		// And again as it closes, so the port and the record stop saying it at once.
		time.AfterFunc(joinFor+time.Second, n.changed)
	}
	return true
}

// Collided is whether the window was closed by two devices offering at once, until it is opened again.
func (n *Side) Collided() bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.collided
}

// CloseJoin stops this device being open to join a house, and ends an offer standing.
func (n *Side) CloseJoin() {
	n.mu.Lock()
	n.joinUntil = time.Time{}
	n.put(nil)
	n.mu.Unlock()
	n.changed()
}

// Joining is whether this device is open to join a house now.
func (n *Side) Joining() bool {
	if n.word() != "" {
		return false
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.now().Before(n.joinUntil)
}

// JoinUntil is when the device stops being open to join, zero when it is not.
func (n *Side) JoinUntil() time.Time {
	if !n.Joining() {
		return time.Time{}
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.joinUntil
}

// serving is whether the handover's messages are answered at all: while open to join, or while an
// offer made then still stands.
func (n *Side) serving() bool {
	if n.Joining() {
		return true
	}
	return n.word() == "" && n.Offer().Up()
}

// changed tells the screen, the ring, the web port and the record that something moved.
func (n *Side) changed() {
	n.Changed.Emit(struct{}{})
	if n.wake != nil {
		n.wake()
	}
}

// current is the offer standing now, dropping one that has ended. Under mu.
func (n *Side) current(now time.Time) *offer {
	if n.in != nil && !now.Before(n.in.until()) {
		slog.Info("houseword: an offer of the house word ran out", "from", n.in.from)
		n.put(nil)
		go n.Changed.Emit(struct{}{}) // not under mu: a listener asks what is up now
	}
	return n.in
}

// put makes o the offer standing, nil for none, and arms its moments (arm). Under mu.
func (n *Side) put(o *offer) {
	n.in = o
	n.arm(o)
}

// arm stops what was armed for the offer before, and for one asking arms the two moments the ring and
// the screen change at with nobody doing anything: when it has settled, and when it ends. Without the
// second, nothing looked as an offer ran out on a device without a screen, and the ring went on
// pulsing for an offer that was gone. Under mu.
func (n *Side) arm(o *offer) {
	for _, stop := range n.stops {
		stop()
	}
	n.stops = nil
	if o == nil || o.phase == offered || n.after == nil {
		return
	}
	now := n.now()
	for _, at := range []time.Time{o.shown.Add(pressSettle), o.until()} {
		n.stops = append(n.stops, n.after(at.Sub(now), n.tick))
	}
	// And once the look the offer asked for has been heard (takeOffer): whether it came from where its
	// name is may read otherwise then.
	n.stops = append(n.stops, n.after(o.shown.Add(lookHeard).Sub(now), n.relook))
}

// relook tells the screen when whether the offer standing came from where its name is now reads
// otherwise than it did.
func (n *Side) relook() {
	a := n.Offer()
	if !a.Up() {
		return
	}
	n.mu.Lock()
	o := n.current(n.now())
	moved := o != nil && o.id == a.ID && (o.elsewhere != a.Elsewhere || o.doubled != a.Doubled)
	if moved {
		o.elsewhere, o.doubled = a.Elsewhere, a.Doubled
	}
	n.mu.Unlock()
	if moved {
		n.Changed.Emit(struct{}{})
	}
}

// tick is one of those moments: an offer that has ended is dropped, and the ring and the screen look
// again.
func (n *Side) tick() {
	n.Offer()
	n.Changed.Emit(struct{}{})
}

// Offer is the offer standing, asked or allowed, for the setup page.
func (n *Side) Offer() Ask {
	n.mu.Lock()
	o := n.current(n.now())
	if o == nil || o.phase == offered {
		n.mu.Unlock()
		return Ask{}
	}
	a := Ask{ID: o.id, From: o.from, Address: o.src, Code: pretty(o.sec.code), Until: o.until(), Allowed: o.phase == allowed}
	n.mu.Unlock()
	at, doubled := n.namedAt(a.From, a.Address)
	a.Elsewhere, a.Doubled = !at, doubled
	return a
}

// namedAt is whether the device of that name is at that address, as the network last said, and whether
// another record answered to the name too: then it is at none, as a name two devices answer to is no
// proof of which one is which. Nor is it at any while it has lately moved (announce's Was): something
// heard alone at a new address under the name is said here as on the house's page.
//
// An IPv4 sender is at the address its record is reached at, and nowhere else its record lists: the
// house's side sends from its IPv4 address, the one its record is reached at (addrOf goes IPv4 first),
// and a record listing a second IPv4 address may be listing another device's. An IPv6 sender may be at
// any address its record gives: the record has every address the device has, temporary ones too (it
// is made again when they change), and the source is whichever the device picked.
func (n *Side) namedAt(name, addr string) (at, doubled bool) {
	if n.peers == nil {
		return false, false
	}
	for _, p := range n.peers() {
		if strings.EqualFold(p.Name, name) {
			if len(p.Others) > 0 {
				return false, true
			}
			if p.Was != "" {
				return false, false
			}
			if ip := net.ParseIP(addr); ip == nil || ip.To4() != nil {
				return p.Address == addr, false
			}
			return p.Address == addr || slices.Contains(p.Addresses, addr), false
		}
	}
	return false, false
}

// Pressable is whether a press of the action button now allows the offer waiting: one is asking, and
// has been for pressSettle. The ring pulses only then.
func (n *Side) Pressable() bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	now := n.now()
	o := n.current(now)
	return o != nil && o.settled(now)
}

// Asking is the offer waiting for an answer at the device, for the screen: none once it is answered.
func (n *Side) Asking() Ask {
	a := n.Offer()
	if a.Allowed {
		return Ask{}
	}
	return a
}

// Allow is the answer at the device for the offer of that id: the word is taken when it comes.
func (n *Side) Allow(id string) bool {
	n.mu.Lock()
	o := n.current(n.now())
	ok := o != nil && o.phase == asking && o.id == id && id != ""
	if ok {
		o.phase = allowed
		n.took = n.now()
		n.arm(o)
	}
	n.mu.Unlock()
	if ok {
		slog.Info("houseword: allowed at the device", "from", o.from)
		n.Changed.Emit(struct{}{})
	}
	return ok
}

// Decline ends the offer of that id, at the device or on its setup page.
func (n *Side) Decline(id string) bool {
	n.mu.Lock()
	o := n.current(n.now())
	ok := o != nil && o.phase != offered && o.id == id && id != ""
	if ok {
		n.put(nil)
		n.took = n.now()
	}
	n.mu.Unlock()
	if ok {
		slog.Info("houseword: an offer of the house word was declined", "from", o.from)
		n.Changed.Emit(struct{}{})
	}
	return ok
}

// Press is the action button on a device without a screen, and whether the press was the handover's: it
// allows the offer waiting for an answer, once that has settled. A press while one has only just come
// is taken and does nothing: it was on its way before the ring could say what it would answer.
func (n *Side) Press() bool {
	n.mu.Lock()
	now := n.now()
	o := n.current(now)
	if o == nil || o.phase != asking {
		n.mu.Unlock()
		return false
	}
	n.took = now
	if !o.settled(now) {
		n.mu.Unlock()
		slog.Info("houseword: a press as an offer came was not taken for it")
		return true
	}
	o.phase = allowed
	n.arm(o)
	n.mu.Unlock()
	slog.Info("houseword: allowed at the device", "from", o.from)
	n.Changed.Emit(struct{}{})
	return true
}

// TookPress is whether the press being handled now is this package's: while an offer waits for one,
// and for pressGrace after one was taken.
func (n *Side) TookPress() bool {
	if n.Asking().Up() {
		return true
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	return !n.took.IsZero() && n.now().Sub(n.took) < pressGrace
}

type offerMsg struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Commit []byte `json:"commit"`
}

type offerReply struct {
	ID    string `json:"id"`
	Pub   []byte `json:"pub"`
	Nonce []byte `json:"nonce"`
}

type revealMsg struct {
	ID    string `json:"id"`
	Pub   []byte `json:"pub"`
	Nonce []byte `json:"nonce"`
}

type idMsg struct {
	ID string `json:"id"`
}

type wordMsg struct {
	ID     string `json:"id"`
	Sealed []byte `json:"sealed"`
}

type macReply struct {
	MAC []byte `json:"mac"`
}

// serve is a message from a house's device.
func (n *Side) serve(w http.ResponseWriter, r *http.Request) {
	// Within the house only, never from away over the tailnet: the port's own gate turns that away
	// first, and this holds whatever gets past it.
	if web.AwayRequest(r) {
		web.Refuse(w, "404 page not found", http.StatusNotFound)
		return
	}
	if r.Method != http.MethodPost {
		web.Refuse(w, "post a message", http.StatusMethodNotAllowed)
		return
	}
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(readWithin))
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil || len(body) > maxBody {
		web.Refuse(w, "too long, or cut short", http.StatusBadRequest)
		return
	}
	// The device has a word: it takes none this way, whatever was offered before it had one.
	if n.word() != "" {
		n.mu.Lock()
		n.put(nil)
		n.mu.Unlock()
		http.Error(w, "this device has a house word", http.StatusGone)
		return
	}
	var code int
	var reply any
	src := sender(r)
	switch strings.TrimPrefix(r.URL.Path, path) {
	case "offer":
		code, reply = n.takeOffer(src, source(r), body)
	case "reveal":
		code, reply = n.takeReveal(src, body)
	case "ready":
		code, reply = n.takeReady(src, body)
	case "word":
		code, reply = n.takeWord(src, body)
	case "cancel":
		code, reply = n.takeCancel(src, body)
	default:
		http.NotFound(w, r)
		return
	}
	if reply == nil {
		w.WriteHeader(code)
		return
	}
	b, _ := json.Marshal(reply)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_, _ = w.Write(b)
}

// sender is the address a message came from: an offer is held to it, and nothing about the offer is
// taken from anywhere else.
func sender(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	host, _, _ = strings.Cut(host, "%") // a link-local address's zone is no part of who sent it
	return host
}

// source is where a message came from, for its limits: an IPv6 address by its /64, an IPv4 address by
// itself. Every IPv6 address by its /64, unique local and link-local as well as global: a device picks
// addresses within its own /64 as it likes, and could otherwise count as as many senders as it wants.
// Only the limits group them: another device in the same /64 is still another sender (sender).
func source(r *http.Request) string {
	host := sender(r)
	if ip := net.ParseIP(host); ip != nil && ip.To4() == nil {
		return ip.Mask(net.CIDRMask(64, 128)).String() + "/64"
	}
	return host
}

// goodName is a device name an offer may carry: one line of printable text, not too long, with no
// space at either end. Printable leaves out control and format characters, the invisible ones and those
// that turn text around, so the name on the screen is the name that was sent.
func goodName(s string) bool {
	if s == "" || len(s) > longestName || !utf8.ValidString(s) || s != strings.TrimSpace(s) {
		return false
	}
	for _, c := range s {
		if !unicode.IsPrint(c) {
			return false
		}
	}
	return true
}

// offerKey is the new device's key for an offer it takes: newKey, a variable for the tests.
var offerKey = newKey

// takeOffer is an offer from src, which counts against the limits as group (source).
func (n *Side) takeOffer(src, group string, body []byte) (int, any) {
	var m offerMsg
	if json.Unmarshal(body, &m) != nil || !goodName(m.From) || len(m.Commit) != 32 {
		return http.StatusBadRequest, nil
	}
	if !strings.EqualFold(m.To, n.name()) {
		return http.StatusNotFound, nil // meant for another device: whatever answered for it is not it
	}
	if !n.Joining() {
		return http.StatusNotFound, nil // nobody opened this device to join: it takes nothing
	}
	if n.look != nil {
		n.look() // for whether the name it gives is where it came from (namedAt), heard fresh
	}
	now := n.now()
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.from == nil {
		n.from = map[string][]time.Time{}
	}
	// Only places that have made an offer lately are kept: the map is no bigger than offersAtMost.
	mine, roomHere := within(n.from[group], now, offerWindow, fromOneAtMost)
	if len(mine) == 0 {
		delete(n.from, group)
	} else {
		n.from[group] = mine
	}
	// One at a time, so whoever is at the device knows which it is answering. A second offer is two
	// devices offering at once, and one of them is not the one somebody pressed Add on: neither is kept,
	// the window closes, and the setup page says to open it again. Letting the newest win let whatever
	// offered last be the one asked about, and be allowed by a press meant for the first; keeping the
	// first let anything that offered first hold the device. That holds for a second offer from the
	// same address too, once the first has shown its code, and for one already allowed: the press may
	// have been for whatever offered first. Only an offer not shown yet is made again from its own
	// address without that: nothing has been shown or answered for it, as with Add pressed twice at once.
	//
	// It is asked before the limits: an offer refused for them still says somebody else is offering, and
	// something that had used up the limits and then offered would otherwise keep its offer standing
	// against the real Add, the ring pulsing for it.
	cur := n.current(now)
	if cur != nil && (cur.phase != offered || cur.src != src) {
		slog.Warn("houseword: two offers of a house word at once; neither is taken", "first_from", cur.from)
		n.joinUntil, n.collided = time.Time{}, true
		n.put(nil)
		go n.changed()
		return http.StatusConflict, nil
	}
	var room bool
	n.offers, room = within(n.offers, now, offerWindow, offersAtMost)
	if !roomHere || !room {
		slog.Warn("houseword: too many offers of a house word; taking no more for a while", "from_one", !roomHere)
		return http.StatusTooManyRequests, nil
	}
	if cur != nil {
		n.put(nil)
	}
	n.offers = append(n.offers, now)
	n.from[group] = append(n.from[group], now)
	// The key is made only for an offer taken: nothing that is turned away costs this device one.
	key, nonce, err := offerKey()
	if err != nil {
		return http.StatusInternalServerError, nil
	}
	o := &offer{id: newID(), from: m.From, src: src, commit: m.Commit, key: key, pub: key.PublicKey().Bytes(), nonce: nonce, at: now}
	if o.id == "" {
		return http.StatusInternalServerError, nil
	}
	n.put(o)
	return http.StatusOK, offerReply{ID: o.id, Pub: o.pub, Nonce: o.nonce}
}

// standing is the offer of that id in the phase given, from where it came from, or nil. Under mu.
func (n *Side) standing(src, id string, want phase) *offer {
	o := n.current(n.now())
	if o == nil || id == "" || !hmac.Equal([]byte(o.id), []byte(id)) || o.phase != want || o.src != src {
		return nil
	}
	return o
}

// end drops the offer for something that did not check out. Under mu.
func (n *Side) end(o *offer, why string) {
	slog.Warn("houseword: an offer of the house word was ended", "from", o.from, "why", why)
	n.put(nil)
	go n.Changed.Emit(struct{}{})
}

func (n *Side) takeReveal(src string, body []byte) (int, any) {
	var m revealMsg
	if json.Unmarshal(body, &m) != nil {
		return http.StatusBadRequest, nil
	}
	n.mu.Lock()
	o := n.standing(src, m.ID, offered)
	if o == nil {
		n.mu.Unlock()
		return http.StatusGone, nil
	}
	if len(m.Pub) != keySize || len(m.Nonce) != nonceSize || !hmac.Equal(commitment(m.Pub, m.Nonce), o.commit) {
		n.end(o, "the key shown is not the one committed to")
		n.mu.Unlock()
		return http.StatusForbidden, nil
	}
	o.t = transcript(o.from, n.name(), m.Pub, m.Nonce, o.pub, o.nonce)
	sec, err := exchange(o.key, m.Pub, o.t)
	if err != nil {
		n.end(o, "the key shown is no key")
		n.mu.Unlock()
		return http.StatusForbidden, nil
	}
	o.sec, o.phase, o.key, o.shown = sec, asking, nil, n.now()
	at, doubled := n.namedAt(o.from, o.src)
	o.elsewhere, o.doubled = !at, doubled
	n.arm(o)
	from := o.from
	n.mu.Unlock()
	slog.Info("houseword: offered the house word, asking at the device", "from", from)
	n.Changed.Emit(struct{}{})
	return http.StatusNoContent, nil
}

func (n *Side) takeReady(src string, body []byte) (int, any) {
	var m idMsg
	if json.Unmarshal(body, &m) != nil {
		return http.StatusBadRequest, nil
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if o := n.standing(src, m.ID, asking); o != nil {
		return http.StatusAccepted, nil
	}
	o := n.standing(src, m.ID, allowed)
	if o == nil {
		return http.StatusGone, nil
	}
	return http.StatusOK, macReply{MAC: answer(o.sec.confirm, o.t, saysAllowed)}
}

func (n *Side) takeWord(src string, body []byte) (int, any) {
	var m wordMsg
	if json.Unmarshal(body, &m) != nil {
		return http.StatusBadRequest, nil
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	o := n.standing(src, m.ID, allowed)
	if o == nil {
		return http.StatusGone, nil
	}
	word, err := open(o.sec.seal, o.t, m.Sealed)
	if err != nil {
		n.end(o, "the word did not open")
		return http.StatusForbidden, nil
	}
	if word == "" || len(word) > longestWord || !utf8.ValidString(word) || strings.ContainsAny(word, "\r\n") {
		n.end(o, "what was sent is not a house word")
		return http.StatusBadRequest, nil
	}
	// Checked again as it is kept: a word typed on the setup page since the offer came stays.
	if n.word() != "" {
		n.end(o, "this device has a house word now")
		return http.StatusGone, nil
	}
	if err := n.setWord(word); err != nil {
		n.end(o, "the word could not be kept")
		return http.StatusInternalServerError, nil
	}
	n.put(nil)
	slog.Info("houseword: the house word was handed over and kept", "from", o.from)
	go n.Changed.Emit(struct{}{})
	return http.StatusOK, macReply{MAC: answer(o.sec.confirm, o.t, saysKept)}
}

func (n *Side) takeCancel(src string, body []byte) (int, any) {
	var m idMsg
	if json.Unmarshal(body, &m) != nil {
		return http.StatusBadRequest, nil
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	o := n.current(n.now())
	if o == nil || m.ID == "" || !hmac.Equal([]byte(o.id), []byte(m.ID)) || o.src != src {
		return http.StatusGone, nil
	}
	slog.Info("houseword: an offer of the house word was canceled by the device making it", "from", o.from)
	n.put(nil)
	go n.Changed.Emit(struct{}{})
	return http.StatusNoContent, nil
}
