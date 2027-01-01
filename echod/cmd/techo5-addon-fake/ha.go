package main

import (
	"context"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// fakeHA is Home Assistant as the fake has it: the states typed at the keyboard (ha ENTITY VALUE), and
// every call the add-on makes written in the log and kept, run as if Home Assistant ran it, or refused as
// a device whose Home Assistant does not let it perform actions is (actions off).
type fakeHA struct {
	d *fake

	mu      sync.Mutex
	states  map[string]string // by entity or entity:attribute
	refused bool
	calls   []string // each call as the log says it
}

func newFakeHA(d *fake) *fakeHA { return &fakeHA{d: d, states: map[string]string{}} }

func (h *fakeHA) State(entity, attribute string) (string, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	v, ok := h.states[addonapi.HARef(entity, attribute)]
	return v, ok
}

func (h *fakeHA) Call(ctx context.Context, id, action string, entities []string, data map[string]string) error {
	var b strings.Builder
	b.WriteString(action)
	if len(entities) > 0 {
		b.WriteString(" on " + strings.Join(entities, ", "))
	}
	keys := make([]string, 0, len(data))
	for k := range data {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		b.WriteString(" " + k + "=" + data[k])
	}
	call := b.String()
	h.mu.Lock()
	refused := h.refused
	h.calls = append(h.calls, call)
	h.mu.Unlock()
	if refused {
		h.d.say("asks Home Assistant to run %s; Home Assistant does not let the device perform actions (type actions on)", call)
		return addonapi.Errorf(addonapi.CodeUnavailable, "Home Assistant did not answer: it lets this device perform actions only with \"Allow the device to perform Home Assistant actions\" on")
	}
	h.d.say("asks Home Assistant to run %s", call)
	return nil
}

// Calls is every call the add-on made, as the log said it.
func (h *fakeHA) Calls() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.calls)
}

// keys is the keyboard's ha, actions and calls: a state Home Assistant sends, whether it runs calls, and
// the calls so far.
func (h *fakeHA) keys(verb, rest string, reads []string) {
	switch verb {
	case "calls":
		calls := h.Calls()
		h.d.say("the add-on asked Home Assistant to run %d actions", len(calls))
		for _, c := range calls {
			h.d.say("  %s", c)
		}
	case "actions":
		switch rest {
		case "on", "off":
			h.mu.Lock()
			h.refused = rest == "off"
			h.mu.Unlock()
			h.d.say("Home Assistant %s the device perform actions", map[bool]string{true: "lets", false: "does not let"}[rest == "on"])
		default:
			h.d.say("actions takes on or off")
		}
	case "ha":
		ref, value, _ := strings.Cut(rest, " ")
		entity, attribute, err := addonapi.ParseHARead(ref)
		if err != nil {
			h.d.say("ha takes ENTITY[:ATTRIBUTE] VALUE: %v", err)
			return
		}
		if !slices.Contains(reads, ref) {
			h.d.say("the add-on does not read %s (its ha_read: %s); Home Assistant sends the device nothing of it", ref, strings.Join(reads, ", "))
			return
		}
		h.mu.Lock()
		h.states[ref] = value
		h.mu.Unlock()
		h.d.say("Home Assistant says %s is %q", ref, value)
		h.d.srv.HAChanged(entity, attribute, value)
	}
}
