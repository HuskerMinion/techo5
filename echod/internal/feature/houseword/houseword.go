// Package houseword adds a new device to the house from one already in it: the house's device hands it
// the house word, so nobody types the word again on every device (#786).
//
// It is never automatic. A device with no word is opened to join a house at the device, from its own
// setup page behind the let-in, for three minutes (OpenJoin); only then does it say on the network that
// it has no word (announce's "word=0") or take an offer. The setup page of a device that has the word
// lists it as a new device nearby, with Add to this house: only somebody already let into that page can
// press it. The two devices then run an exchange of fresh keys
// (crypto.go) and both show the same six-digit code. The new device asks whether to allow it, answered
// the way the setup page's let-in is, a tap on the screen or the action button on a device without one;
// the house's setup page asks whether the codes match. Only with both answers is the word sent, sealed
// with a key from the exchange, and the new device keeps it as if it had been typed.
//
// An offer lasts three minutes and carries one handover. A device that has a word takes none this way,
// so nothing can change a word already set. Either side can cancel. Nothing of the word, the keys or the
// code is ever logged.
package houseword

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/announce"
	"github.com/HuskerMinion/techo5/echod/internal/feature/diag"
	"github.com/HuskerMinion/techo5/echod/internal/feature/web"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hook"
)

const (
	// path is where a new device takes the handover, while it has no word.
	path = "/houseword/"

	// offerFor is how long an offer stands from the moment it arrives: long enough to walk to the other
	// device and read the code, and then it is gone.
	offerFor = 3 * time.Minute

	// revealWithin is how long the house's device has to show the key it committed to. It does so at
	// once; an offer never shown takes nothing of offerFor from the next one.
	revealWithin = 15 * time.Second

	// joinFor is how long a device stays open to join a house once that is asked for at the device:
	// outside it, no offer is taken, and its record does not say it has no word.
	joinFor = 3 * time.Minute

	// fromOneAtMost offers in offerWindow from one place on the network, and offersAtMost from all of
	// them, and a new device takes no more until the window has moved on: nothing can keep putting the
	// question on its screen, and one sender running out does not stop another.
	fromOneAtMost = 3
	offersAtMost  = 12
	offerWindow   = 10 * time.Minute

	// addsAtMost Adds in addWindow on the house's side.
	addsAtMost = 5
	addWindow  = 10 * time.Minute

	// maxBody is more than any message here: a name, a key, a nonce and a sealed word.
	maxBody = 4 << 10

	// readWithin is how long a message has to arrive whole, and sendWait how long one send may take.
	readWithin = 10 * time.Second
	sendWait   = 10 * time.Second

	// pressGrace is how long after a press was taken here it still counts as this package's (setup's
	// TookPress says why).
	pressGrace = 50 * time.Millisecond

	// pressSettle is how long an offer has to have been asking before a press of the action button
	// allows it, and before the ring pulses for it: a press on its way as the offer came is not taken
	// for it, as a tap on the screen is not (display's askLatch).
	pressSettle = 2 * time.Second

	// lookHeard is how long after an offer's code is shown the look it asked for has been heard: a
	// look lasts three seconds (announce), and the screen is told then if it reads otherwise.
	lookHeard = 5 * time.Second

	// checkWait is how long the house's side waits to hear whether the new device has been allowed,
	// as the setup page is drawn (Check).
	checkWait = 3 * time.Second

	// longestWord is the most of a word taken: far more than anybody types.
	longestWord = 1024

	// longestName is the most of a device name taken in an offer.
	longestName = 64
)

// Side is one device's part in handovers, either part: a new device taking one (join.go), and a house's
// device giving one (add.go). Its view of the device and the network comes in as functions, so a test
// can have several talking to each other in one process.
type Side struct {
	name    func() string
	word    func() string
	setWord func(string) error
	now     func() time.Time
	peers   func() []announce.Peer
	post    func(ctx context.Context, addr, path string, body []byte) (int, []byte, error)

	// joined is told the name of a device that took the word from here, and gone the name of one that
	// turned an offer away as not open to join.
	joined, gone func(string)

	// look has the devices on the network looked for now, not at the next look minutes away.
	look func()

	// after runs f in d, and gives back what stops it: the moments an offer's ring and screen change at.
	after func(d time.Duration, f func()) func() bool

	// wake has the web port and the record looked at again, when what this device answers changes.
	wake func()

	mu sync.Mutex

	// joinUntil is when this device stops being open to join a house, zero when it is not.
	joinUntil time.Time
	// collided is a window closed by two devices offering at once, said until it is opened again.
	collided bool

	// in is the offer this device has been made, nil for none, and stops what was armed for it (arm);
	// offers are when the last ones came, all of them and by where from, and took when a press was last
	// taken for one.
	in     *offer
	stops  []func() bool
	offers []time.Time
	from   map[string][]time.Time
	took   time.Time

	// out is the handover this device is giving, nil for none, and adds when the last Adds were;
	// checking is a Check under way. adding holds one Add at a time: Add pressed twice cancels the
	// first before making the second, rather than racing it to the new device.
	out      *giving
	adds     []time.Time
	checking bool
	adding   sync.Mutex

	// Changed fires when an offer arrives, is answered, or ends, for the screen to redraw.
	Changed hook.Hook[struct{}]
}

var (
	once   sync.Once
	shared *Side
)

// Get is this device's side.
func Get() *Side {
	once.Do(func() {
		shared = &Side{
			name:    func() string { return config.Get().Device.Name },
			word:    func() string { return config.Get().Home.HouseWord },
			setWord: keepWord,
			now:     time.Now,
			peers:   announce.Peers,
			post:    postHTTP,
			joined:  announce.HasWordNow,
			gone:    announce.NotJoining,
			look:    announce.LookNow,
			after: func(d time.Duration, f func()) func() bool {
				return time.AfterFunc(d, f).Stop
			},
			wake: web.Wake,
		}
	})
	return shared
}

func init() {
	// Served only while this device is open to join a house, or an offer made then is still standing:
	// a device nobody opened answers nothing more than it did before.
	web.Handle(path, "", Get().serving, Get().serve)
	announce.OpenToJoin = Get().Joining
}

// keepWord keeps the word handed over as the setup page keeps a typed one: the web port looks again,
// as what is served on it changes with the word, and Home Assistant's House word sensor is told (#785).
func keepWord(word string) error {
	if err := config.Set().Home().HouseWord(word); err != nil {
		return err
	}
	web.Wake()
	diag.HouseWordChanged()
	return nil
}

// client sends the handover's messages. It follows no redirect: an answer is the device's own or it is
// none, and a message carried on to wherever a redirect points goes somewhere it was never meant for.
var client = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// postHTTP sends one message to another device's web port.
func postHTTP(ctx context.Context, addr, p string, body []byte) (int, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, sendWait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+addr+p, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	reply, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	return resp.StatusCode, reply, err
}

// addrOf is where a peer is reached.
func addrOf(p announce.Peer) string { return net.JoinHostPort(p.Address, strconv.Itoa(p.Port)) }

// newID names one handover: unguessable, so only the two devices in it can speak of it.
func newID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return ""
	}
	return hex.EncodeToString(b)
}

// within is the times in ts no older than window, and whether there is room for one more under most.
func within(ts []time.Time, now time.Time, window time.Duration, most int) ([]time.Time, bool) {
	kept := ts[:0]
	for _, t := range ts {
		if now.Sub(t) < window {
			kept = append(kept, t)
		}
	}
	return kept, len(kept) < most
}

var (
	// ErrNotAllowed is a handover the new device has not been allowed on yet: allow it there, then send.
	ErrNotAllowed = errors.New("not allowed on the new device yet")
	// ErrEnded is a handover that is over: declined on the new device, canceled, or run out of time.
	ErrEnded = errors.New("the offer was declined or has ended")
)
