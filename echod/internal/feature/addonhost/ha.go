package addonhost

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	esphome "github.com/ygelfand/go-esphome-device"
	pb "github.com/ygelfand/go-esphome-device/api"
	"google.golang.org/protobuf/proto"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addons"
	"github.com/HuskerMinion/techo5/echod/internal/feature/api"
	"github.com/HuskerMinion/techo5/echod/internal/feature/hastate"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// Home Assistant for add-ons (stage 3): what an add-on with ha.read reads is followed through hastate,
// over the device's own ESPHome link, and what one with ha.call calls goes through the device's own
// action path (component.CallService), as a camera button's does. The add-on is handed values and
// answers, never the link, the device's key or a Home Assistant token: it talks to this daemon, and the
// daemon talks to Home Assistant.
//
// Home Assistant runs a device's actions only when "Allow the device to perform Home Assistant actions"
// is on for it, and otherwise logs the call and tells the device nothing. So each call asks for Home
// Assistant's answer (a call id); Home Assistant answers one it ran, or one that failed, and only a
// device it lets perform actions. A call with no answer within its time, on a connection that has never
// answered one, is taken as Home Assistant not letting the device perform actions, and the add-on's
// calls are refused at once, saying so, for haRetry: Home Assistant is not sent call after call to
// refuse, each one a line in its log and a repair. A new connection (the option turned on reloads the
// device's entry, which reconnects) tries again at once.

// haOwner is the name add-ons' reads are followed under in hastate.
const haOwner = "addons"

// haRetry is how long calls are refused at once after one went unanswered.
var haRetry = time.Minute

// errHANotAllowed is a call Home Assistant did not answer, on a connection where it never has.
var errHANotAllowed = addonapi.Errorf(addonapi.CodeUnavailable,
	"Home Assistant did not answer: it lets this device perform actions only with \"Allow the device to perform Home Assistant actions\" "+
		"on in the device's ESPHome options (or the action took longer than %v); calls are refused for %v, or until Home Assistant reconnects",
	addonapi.HACallWait, time.Minute)

// haLink is Home Assistant as add-ons reach it (serve.HA).
type haLink struct {
	// connected, send and now are the device's: variables, so a test needs no Home Assistant.
	connected func() bool
	send      func(component.Call)
	now       func() time.Time

	mu           sync.Mutex
	waiting      map[uint32]chan *pb.HomeassistantActionResponse
	answered     bool      // Home Assistant has answered a call since it last connected
	refusedUntil time.Time // a call went unanswered: refuse at once until then
}

func newHALink() *haLink {
	return &haLink{connected: func() bool { return api.Get().Connected() }, send: component.CallService.Emit,
		now: time.Now, waiting: map[uint32]chan *pb.HomeassistantActionResponse{}}
}

// State is the last value Home Assistant sent of what an add-on reads.
func (l *haLink) State(entity, attribute string) (string, bool) {
	return hastate.Get().Value(entity, attribute)
}

// subscribed is Home Assistant connecting again: what it answered or did not before says nothing of now.
func (l *haLink) subscribed() {
	l.mu.Lock()
	l.answered, l.refusedUntil = false, time.Time{}
	l.mu.Unlock()
}

// answer is Home Assistant's answer to one of the calls, handed to the call waiting for it.
func (l *haLink) answer(r *pb.HomeassistantActionResponse) {
	l.mu.Lock()
	ch, ok := l.waiting[r.CallId]
	delete(l.waiting, r.CallId)
	l.mu.Unlock()
	if ok {
		ch <- r // buffered for one
	}
}

// Call asks Home Assistant to run an add-on's action as the device's own, and waits for its answer.
func (l *haLink) Call(ctx context.Context, id, action string, entities []string, data map[string]string) error {
	if !l.connected() {
		return addonapi.Errorf(addonapi.CodeUnavailable, "Home Assistant is not connected")
	}
	l.mu.Lock()
	if l.now().Before(l.refusedUntil) {
		l.mu.Unlock()
		return errHANotAllowed
	}
	// From the device's one counter: the timer list's questions are answered over the same link.
	cid := component.NextCallID()
	ch := make(chan *pb.HomeassistantActionResponse, 1)
	l.waiting[cid] = ch
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		delete(l.waiting, cid)
		l.mu.Unlock()
	}()

	d := maps.Clone(data)
	if d == nil {
		d = map[string]string{}
	}
	if len(entities) > 0 {
		// Home Assistant reads a comma-separated list of entity ids as it reads one written in YAML.
		d["entity_id"] = strings.Join(entities, ", ")
	}
	heard := true
	l.send(component.Call{Service: action, Data: d, CallID: cid, Quiet: true, Unheard: func() { heard = false }})
	if !heard {
		return addonapi.Errorf(addonapi.CodeUnavailable, "Home Assistant is not connected")
	}
	select {
	case r := <-ch:
		l.mu.Lock()
		l.answered, l.refusedUntil = true, time.Time{}
		l.mu.Unlock()
		if !r.Success {
			return addonapi.Errorf(addonapi.CodeBadRequest, "Home Assistant did not run %s: %s", action, haWords(r.ErrorMessage))
		}
		return nil
	case <-ctx.Done():
		if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return addonapi.Errorf(addonapi.CodeUnavailable, "the call was let go before Home Assistant answered")
		}
		l.mu.Lock()
		answered := l.answered
		if !answered {
			l.refusedUntil = l.now().Add(haRetry)
		}
		l.mu.Unlock()
		if !answered {
			return errHANotAllowed
		}
		return addonapi.Errorf(addonapi.CodeUnavailable, "Home Assistant did not answer within %v; the action may still run", addonapi.HACallWait)
	}
}

// haWords is Home Assistant's words for a call it did not run, as the add-on is told them: at most 200
// characters, without control characters.
func haWords(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, strings.TrimSpace(s))
	if s == "" {
		return "it gave no reason"
	}
	if utf8.RuneCountInString(s) > 200 {
		s = string([]rune(s)[:200]) + "…"
	}
	return s
}

// Handle takes Home Assistant's answers to add-ons' calls off the device's ESPHome link; every other
// message is someone else's.
func (h *Host) Handle(_ context.Context, _ *esphome.Conn, msg proto.Message) error {
	if r, ok := msg.(*pb.HomeassistantActionResponse); ok {
		h.ha.answer(r)
	}
	return nil
}

// haGranted is what of list an add-on was granted: its manifest's, where the owner agreed to it, and
// only with the capability.
func haGranted(g addons.APIGrant, c string, list, agreed []string) []string {
	if !has(g.Capabilities(), c) {
		return nil
	}
	var out []string
	for _, x := range list {
		if slices.Contains(agreed, x) {
			out = append(out, x)
		}
	}
	return out
}

// haReads is what g reads from Home Assistant; haCalls the actions it may call.
func haReads(g addons.APIGrant) []string {
	return haGranted(g, addonapi.CapHARead, g.Man.HARead, g.Agreed.HARead)
}

func haCalls(g addons.APIGrant) []string {
	return haGranted(g, addonapi.CapHACall, g.Man.HACall, g.Agreed.HACall)
}

// follow has hastate follow what the installed add-ons read. Home Assistant is told what to follow as it
// connects, so it runs as the entity list is read, before a connection: an install, an update that reads
// more and a removal each ask for the reconnect that brings it (feature/addons).
func (h *Host) follow(grants []addons.APIGrant) {
	var keys []hastate.Key
	for _, g := range grants {
		for _, r := range haReads(g) {
			entity, attribute, err := addonapi.ParseHARead(r)
			if err == nil {
				keys = append(keys, hastate.Key{Entity: entity, Attribute: attribute})
			}
		}
	}
	hastate.Get().Follow(haOwner, keys...)
}

// bleNames is the Bluetooth LE devices g may connect to (ble1): those its addon.json lists that the
// owner agreed to.
func bleNames(g addons.APIGrant) []string {
	return haGranted(g, addonapi.CapBLEConnect, g.Man.BLE, g.Agreed.BLE)
}
