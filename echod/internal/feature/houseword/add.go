package houseword

import (
	"context"
	"crypto/hmac"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/announce"
)

// The house's side: Add on its setup page makes the offer, the page shows the code, and Send, offered
// there once the new device has been allowed (Check), and pressed once the codes match, sends the word.

// giving is a handover this device is making: to the device of that name at that address (host, and
// addr with the port). allowed is a signed yes from it, once Check has had one. Under mu.
type giving struct {
	device, host, addr, id string
	t                      []byte
	sec                    secrets
	until                  time.Time
	allowed                bool
}

// Near is a device the setup page can add: its name, the address it is at, and what the network says
// that is not quite right about it (announce.Peer's Others and Was), for the page to warn of. A device
// posing as the new one has to answer to its name, and that is how it shows.
type Near struct {
	Name, Address string
	Others        []string
	Was           string
}

// Giving is a handover as the setup page shows it: to which device, at what address, the code, until
// when, and whether the new device has said it was allowed there yet. Others and Was are Near's.
type Giving struct {
	Device, Address, Code string
	Until                 time.Time
	Allowed               bool
	Others                []string
	Was                   string
}

// Up is whether there is one.
func (g Giving) Up() bool { return g.Device != "" }

// Nearby is the devices on the network that say they have no house word: the ones that can be added.
// Nothing at all while this device has none to give. Asking has the network looked at now (at most
// every few seconds), so a device opened to join is listed while the page is up, not minutes later;
// one heard saying so longer ago than a window lasts is not listed, its window shut.
func (n *Side) Nearby() []Near {
	if n.word() == "" {
		return nil
	}
	if n.look != nil {
		n.look()
	}
	now := n.now()
	var out []Near
	for _, p := range n.peers() {
		if p.NoWord && !strings.EqualFold(p.Name, n.name()) && now.Sub(p.Seen) < joinFor {
			out = append(out, Near{Name: p.Name, Address: p.Address, Others: p.Others, Was: p.Was})
		}
	}
	slices.SortFunc(out, func(a, b Near) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// Giving is the handover being made, if one is.
func (n *Side) Giving() Giving {
	n.mu.Lock()
	g := n.giving(n.now())
	if g == nil {
		n.mu.Unlock()
		return Giving{}
	}
	out := Giving{Device: g.device, Address: g.host, Code: pretty(g.sec.code), Until: g.until, Allowed: g.allowed}
	n.mu.Unlock()
	for _, p := range n.peers() {
		if strings.EqualFold(p.Name, out.Device) {
			out.Others, out.Was = p.Others, p.Was
			if p.Address != out.Address && !slices.Contains(p.Others, p.Address) {
				// The name is somewhere else now than where the offer went.
				out.Others = append(slices.Clone(p.Others), p.Address)
				slices.Sort(out.Others)
			}
		}
	}
	return out
}

// giving is the handover standing, dropping one that ran out. Under mu.
func (n *Side) giving(now time.Time) *giving {
	if n.out != nil && !now.Before(n.out.until) {
		n.out = nil
	}
	return n.out
}

// Add offers the house word to the device of that name, and hands back the code both now show. at is
// the address the page showed it at: if the name is somewhere else now, nothing is offered, and the page
// is looked at again ("" takes it wherever it is). One being made already is canceled first: one
// handover at a time, and the newest Add is the one meant.
func (n *Side) Add(ctx context.Context, device, at string) (string, error) {
	word := n.word()
	if word == "" {
		return "", errors.New("this device has no house word to give")
	}
	n.adding.Lock()
	defer n.adding.Unlock()
	peers := n.peers()
	i := slices.IndexFunc(peers, func(p announce.Peer) bool { return strings.EqualFold(p.Name, device) })
	if i < 0 {
		return "", fmt.Errorf("%s is not on the network now", device)
	}
	p := peers[i]
	if !p.NoWord {
		return "", fmt.Errorf("%s has a house word already", p.Name)
	}
	if at != "" && p.Address != at {
		return "", fmt.Errorf("%s is at another address now (%s, not %s): check which device that is before adding it", p.Name, p.Address, at)
	}
	now := n.now()
	n.mu.Lock()
	var room bool
	n.adds, room = within(n.adds, now, addWindow, addsAtMost)
	if room {
		n.adds = append(n.adds, now)
	}
	n.mu.Unlock()
	if !room {
		return "", errors.New("too many devices added in the last few minutes; try again in a while")
	}
	n.CancelAdd(ctx)

	key, nonce, err := newKey()
	if err != nil {
		return "", err
	}
	pub := key.PublicKey().Bytes()
	me, addr := n.name(), addrOf(p)
	var r offerReply
	if err := n.send(ctx, addr, "offer", offerMsg{From: me, To: p.Name, Commit: commitment(pub, nonce)}, &r); err != nil {
		if errors.Is(err, errNotHere) && n.gone != nil {
			n.gone(p.Name) // its window has shut: not listed again until it says it is open
		}
		return "", fmt.Errorf("%s did not take the offer: %w", p.Name, err)
	}
	if r.ID == "" || len(r.Pub) != keySize || len(r.Nonce) != nonceSize {
		return "", fmt.Errorf("%s answered with no key", p.Name)
	}
	t := transcript(me, p.Name, pub, nonce, r.Pub, r.Nonce)
	sec, err := exchange(key, r.Pub, t)
	if err != nil {
		return "", fmt.Errorf("%s answered with no key", p.Name)
	}
	if err := n.send(ctx, addr, "reveal", revealMsg{ID: r.ID, Pub: pub, Nonce: nonce}, nil); err != nil {
		return "", fmt.Errorf("%s did not take the offer: %w", p.Name, err)
	}
	n.mu.Lock()
	n.out = &giving{device: p.Name, host: p.Address, addr: addr, id: r.ID, t: t, sec: sec, until: n.now().Add(offerFor)}
	n.mu.Unlock()
	slog.Info("houseword: offering the house word", "to", p.Name)
	return pretty(sec.code), nil
}

// Send sends the word to the device being added, once the codes have been compared and it has been
// allowed there. ErrNotAllowed leaves the handover standing, to send again once it has been; anything
// else ends it.
func (n *Side) Send(ctx context.Context) error {
	n.mu.Lock()
	g := n.giving(n.now())
	n.mu.Unlock()
	if g == nil {
		return ErrEnded
	}
	word := n.word()
	if word == "" {
		n.drop(g)
		return errors.New("this device has no house word to give")
	}
	var ok macReply
	switch err := n.send(ctx, g.addr, "ready", idMsg{ID: g.id}, &ok); {
	case errors.Is(err, errWaiting):
		return ErrNotAllowed
	case err != nil:
		n.drop(g)
		return endedOr(err)
	}
	// The word goes only to the device that signed its yes with the key from this exchange.
	if !hmac.Equal(ok.MAC, answer(g.sec.confirm, g.t, saysAllowed)) {
		n.drop(g)
		slog.Warn("houseword: the device's yes was not signed by the exchange: nothing sent", "to", g.device)
		return fmt.Errorf("%s did not answer as the device the code was shown on", g.device)
	}
	sealed, err := seal(g.sec.seal, g.t, word)
	if err != nil {
		n.drop(g)
		return err
	}
	var kept macReply
	err = n.send(ctx, g.addr, "word", wordMsg{ID: g.id, Sealed: sealed}, &kept)
	n.drop(g)
	if err != nil {
		return endedOr(err)
	}
	if !hmac.Equal(kept.MAC, answer(g.sec.confirm, g.t, saysKept)) {
		return fmt.Errorf("%s did not say it kept the word", g.device)
	}
	slog.Info("houseword: the house word was handed over", "to", g.device)
	if n.joined != nil {
		n.joined(g.device)
	}
	return nil
}

// Check asks the device being added whether it has been allowed there yet, for the setup page to offer
// Send only once it has: the page asks again as it looks again. A yes counts only signed with the key
// from the exchange; once one has come it is not asked again. Send still asks for itself.
func (n *Side) Check(ctx context.Context) {
	n.mu.Lock()
	g := n.giving(n.now())
	if g == nil || g.allowed || n.checking {
		n.mu.Unlock()
		return
	}
	n.checking = true
	n.mu.Unlock()
	defer func() {
		n.mu.Lock()
		n.checking = false
		n.mu.Unlock()
	}()
	ctx, cancel := context.WithTimeout(ctx, checkWait)
	defer cancel()
	var ok macReply
	switch err := n.send(ctx, g.addr, "ready", idMsg{ID: g.id}, &ok); {
	case errors.Is(err, errGone):
		n.drop(g) // declined there, or over: the page says so by no longer showing it
		return
	case err != nil:
		return // not allowed yet, or not answering just now: asked again as the page looks again
	}
	if !hmac.Equal(ok.MAC, answer(g.sec.confirm, g.t, saysAllowed)) {
		return // not the device the code was shown on: Send, never offered, would refuse it anyway
	}
	n.mu.Lock()
	g.allowed = true
	n.mu.Unlock()
}

// CancelAdd gives up the handover being made, and tells the other device.
func (n *Side) CancelAdd(ctx context.Context) {
	n.mu.Lock()
	g := n.giving(n.now())
	n.out = nil
	n.mu.Unlock()
	if g == nil {
		return
	}
	slog.Info("houseword: the offer of the house word was canceled", "to", g.device)
	_ = n.send(ctx, g.addr, "cancel", idMsg{ID: g.id}, nil)
}

// drop forgets g, if it is still the handover standing.
func (n *Side) drop(g *giving) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.out == g {
		n.out = nil
	}
}

// errWaiting is the new device's 202: not allowed there yet.
var errWaiting = errors.New("houseword: not allowed yet")

// errGone is the new device's 410: the offer is over there.
var errGone = errors.New("houseword: the offer is over")

// errNotHere is the new device's 404: not open to join, or not the device named.
var errNotHere = errors.New("it is not open to join a house now, or is not the device named")

func endedOr(err error) error {
	if errors.Is(err, errGone) {
		return ErrEnded
	}
	return err
}

// send posts one message and reads its answer into reply, when there is one to read.
func (n *Side) send(ctx context.Context, addr, what string, msg, reply any) error {
	b, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	code, body, err := n.post(ctx, addr, path+what, b)
	if err != nil {
		return err
	}
	switch code {
	case http.StatusOK, http.StatusNoContent:
	case http.StatusAccepted:
		return errWaiting
	case http.StatusGone:
		return errGone
	case http.StatusConflict:
		return errors.New("it is answering another offer")
	case http.StatusTooManyRequests:
		return errors.New("it has had too many offers; try again in a while")
	case http.StatusNotFound:
		return errNotHere
	default:
		return fmt.Errorf("it answered %d", code)
	}
	if reply == nil || code == http.StatusNoContent {
		return nil
	}
	if err := json.Unmarshal(body, reply); err != nil {
		return errors.New("it answered with nothing readable")
	}
	return nil
}
