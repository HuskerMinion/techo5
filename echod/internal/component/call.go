package component

import (
	"encoding/json"
	"errors"
	"sync/atomic"

	"github.com/HuskerMinion/techo5/echod/internal/lib/hook"
)

// Call is a Home Assistant action the device wants run — a script, a service — with its data. Home
// Assistant only honors these when "Allow the device to perform Home Assistant actions" is on for
// the ESPHome entry, which the radio page needs.
//
// A hook for the same reason as Fire: the server imports the features, so they cannot import it.
type Call struct {
	Service string
	Data    map[string]string

	// Templates are fields Home Assistant renders before the call, for a value that must not arrive as
	// text: every field in Data is a string, and an action that validates a bool strictly refuses
	// "false" where "{{ false }}" renders to the real thing.
	Templates map[string]string

	// Unheard, when set, is called on the caller's goroutine, before Emit returns, when the call went to
	// nobody: no Home Assistant was connected to the device to take it. Nothing calls it where nothing
	// serves the device's API at all, since nothing is known then.
	Unheard func()

	// CallID, when not 0, asks Home Assistant to answer whether the action ran, with a
	// HomeassistantActionResponse of that id (feature/addonhost waits for it). Home Assistant answers
	// only a device it lets perform actions.
	CallID uint32

	// Quiet keeps the call out of the log above Debug: an add-on's calls, which it makes as often as its
	// limits allow, are never logged one by one.
	Quiet bool

	// Secret keeps the call's data out of the log: it carries a code (an alarm panel's keypad), which is
	// never written anywhere. The service is logged as for any call.
	Secret bool

	// Reply, when set, asks Home Assistant for what the action returned and is called with it, or with
	// why there is nothing: no Home Assistant new enough is connected, the action failed, or no answer
	// came. It is called once, on a goroutine of its own, and never before Emit returns. A call with a
	// Reply goes to one Home Assistant, not to every one connected: an action that creates something
	// must not create it twice.
	Reply func(response json.RawMessage, err error)

	// ResponseTemplate is rendered by Home Assistant over what the action returned, as response, and
	// is what Reply gets instead: a template that picks out an id spares the device the action's whole
	// answer. Without one, Reply is only told whether the action worked: an action that returns nothing
	// fails when it is asked for what it returned.
	ResponseTemplate string

	// MinVersion is the oldest Home Assistant, as "2026.12", that a call with a Reply goes to. Empty for
	// any. One older than this is not asked at all: an action it does not have would only fail there,
	// or raise a repair there about a device asking for actions.
	MinVersion string
}

var CallService hook.Hook[Call]

var (
	// ErrNoHomeAssistant is what a Call's Reply gets when there was nobody to ask: no Home Assistant at
	// least its MinVersion is connected. Nothing was sent, so nothing is known about the actions.
	ErrNoHomeAssistant = errors.New("api: no Home Assistant connected that can answer")

	// ErrNoAnswer is what a Call's Reply gets when it was sent and never answered, which is what Home
	// Assistant does when the device is not allowed to perform actions.
	ErrNoAnswer = errors.New(`api: Home Assistant did not answer; is "Allow the device to perform Home Assistant actions" on?`)
)

// NextCallID is a call id no other question to Home Assistant waiting for its answer has. Home Assistant
// answers a call by its id, and every handler on the link sees every answer: feature/addonhost's calls
// and the ones with a Reply each take the answers to their own ids, so the ids come from one counter.
func NextCallID() uint32 {
	for {
		// Zero is a call that wants no answer.
		if id := callIDs.Add(1); id != 0 {
			return id
		}
	}
}

var callIDs atomic.Uint32
