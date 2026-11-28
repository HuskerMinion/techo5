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

// The house's side: Add on its setup page makes the offer, the page shows the code, and Send, pressed
// there once the codes match and the new device has been allowed, sends the word.

// giving is a handover this device is making.
type giving struct {
	device, addr, id string
	t                []byte
	sec              secrets
	until            time.Time
}

// Giving is a handover as the setup page shows it: to which device, the code, and until when.
type Giving struct {
	Device, Code string
	Until        time.Time
}

// Up is whether there is one.
func (g Giving) Up() bool { return g.Device != "" }

// Nearby is the devices on the network that say they have no house word: the ones that can be added.
// Nothing at all while this device has none to give.
func (n *Side) Nearby() []string {
	if n.word() == "" {
		return nil
	}
	var out []string
	for _, p := range n.peers() {
		if p.NoWord && !strings.EqualFold(p.Name, n.name()) {
			out = append(out, p.Name)
		}
	}
	slices.Sort(out)
	return out
}

// Giving is the handover being made, if one is.
func (n *Side) Giving() Giving {
	n.mu.Lock()
	defer n.mu.Unlock()
	g := n.giving(n.now())
	if g == nil {
		return Giving{}
	}
	return Giving{Device: g.device, Code: pretty(g.sec.code), Until: g.until}
}

// giving is the handover standing, dropping one that ran out. Under mu.
func (n *Side) giving(now time.Time) *giving {
	if n.out != nil && !now.Before(n.out.until) {
		n.out = nil
	}
	return n.out
}

// Add offers the house word to the device of that name, and hands back the code both now show. One
// being made already is canceled first: one handover at a time, and the newest Add is the one meant.
func (n *Side) Add(ctx context.Context, device string) (string, error) {
	word := n.word()
	if word == "" {
		return "", errors.New("this device has no house word to give")
	}
	i := slices.IndexFunc(n.peers(), func(p announce.Peer) bool { return strings.EqualFold(p.Name, device) })
	if i < 0 {
		return "", fmt.Errorf("%s is not on the network now", device)
	}
	p := n.peers()[i]
	if !p.NoWord {
		return "", fmt.Errorf("%s has a house word already", p.Name)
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
	n.out = &giving{device: p.Name, addr: addr, id: r.ID, t: t, sec: sec, until: n.now().Add(offerFor)}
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
		return errors.New("it has a house word, or is not the device named")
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
