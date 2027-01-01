package serve

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// testHA is Home Assistant as a test has it: states set by hand, calls recorded, and a call held until
// the test lets it go when hold is set.
type testHA struct {
	mu     sync.Mutex
	states map[string]string
	calls  []string
	err    error
	hold   chan struct{}
	held   int // calls waiting on hold now
}

func newTestHA() *testHA { return &testHA{states: map[string]string{}} }

func (h *testHA) State(entity, attribute string) (string, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	v, ok := h.states[addonapi.HARef(entity, attribute)]
	return v, ok
}

func (h *testHA) Call(ctx context.Context, id, action string, entities []string, data map[string]string) error {
	h.mu.Lock()
	hold, err := h.hold, h.err
	line := id + " " + action + " " + strings.Join(entities, ",")
	if v, ok := data["brightness_pct"]; ok {
		line += " brightness_pct=" + v
	}
	h.calls = append(h.calls, line)
	if hold != nil {
		h.held++
	}
	h.mu.Unlock()
	if hold != nil {
		defer func() { h.mu.Lock(); h.held--; h.mu.Unlock() }()
		select {
		case <-hold:
		case <-ctx.Done():
			return addonapi.Errorf(addonapi.CodeUnavailable, "let go: %v", ctx.Err())
		}
	}
	return err
}

func (h *testHA) recorded() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.calls...)
}

func (h *testHA) waiting() int { h.mu.Lock(); defer h.mu.Unlock(); return h.held }

// reader is a grant that reads two entities and an attribute from Home Assistant and may call two
// actions.
func reader(dir string) Grant {
	g := everything(dir)
	g.HARead = []string{"light.example", "sensor.example_power", "weather.example:temperature"}
	g.HACall = []string{"light.turn_on", "script.example"}
	return g
}

func haRig(t *testing.T, g func(string) Grant) (*rig, *testHA) {
	r := newRig(t, g)
	ha := newTestHA()
	r.s.HA = ha
	return r, ha
}

// Without the capability, ha.get and ha.call are refused, whatever the grant lists.
func TestHADenied(t *testing.T) {
	r, ha := haRig(t, func(dir string) Grant {
		g := reader(dir)
		g.Caps = []string{addonapi.CapTimers}
		return g
	})
	c := r.dial()
	if _, err := c.HAGet(ctx(t), "light.example", ""); code(err) != addonapi.CodeDenied {
		t.Errorf("ha.get without ha.read: %v", err)
	}
	if err := c.HACall(ctx(t), "light.turn_on", []string{"light.example"}, nil); code(err) != addonapi.CodeDenied {
		t.Errorf("ha.call without ha.call: %v", err)
	}
	if n := len(ha.recorded()); n != 0 {
		t.Errorf("%d calls reached Home Assistant", n)
	}
}

// Only what the add-on lists is read, and only listed actions on entities it reads are called.
func TestHAUnlisted(t *testing.T) {
	r, ha := haRig(t, reader)
	ha.states["light.other"] = "on"
	ha.states["weather.example"] = "sunny"
	c := r.dial()
	for _, q := range []addonapi.HAGet{
		{Entity: "light.other"},
		{Entity: "weather.example"}, // its temperature is read, not its state
		{Entity: "light.example", Attribute: "brightness"},
		{Entity: "light.example:brightness"},
	} {
		if _, err := c.HAGet(ctx(t), q.Entity, q.Attribute); code(err) != addonapi.CodeDenied {
			t.Errorf("ha.get %+v: %v", q, err)
		}
	}
	for _, call := range []addonapi.HACall{
		{Action: "light.turn_off", EntityID: []string{"light.example"}},
		{Action: "homeassistant.restart"},
		{Action: "light.turn_on", EntityID: []string{"light.other"}},
		{Action: "light.turn_on", EntityID: []string{"light.example", "all"}},
	} {
		if err := c.Call(ctx(t), addonapi.OpHACall, call, nil); code(err) != addonapi.CodeDenied {
			t.Errorf("ha.call %+v: %v", call, err)
		}
	}
	// Targets go in entity_id alone; any other way of naming one is refused, as is data of another kind.
	for _, data := range []map[string]any{
		{"entity_id": "light.other"},
		{"area_id": "kitchen"},
		{"target": "light.other"},
		{"color": []any{"red"}},
		{"name": "a\nb"},
		{"name": strings.Repeat("x", addonapi.MaxHADataValue+1)},
	} {
		if err := c.HACall(ctx(t), "light.turn_on", []string{"light.example"}, data); code(err) != addonapi.CodeBadRequest {
			t.Errorf("ha.call with %v: %v", data, err)
		}
	}
	if got := ha.recorded(); len(got) != 0 {
		t.Errorf("calls reached Home Assistant: %v", got)
	}
}

// A grant could never list an action no add-on may call, but should one, it is refused all the same.
func TestHAUncallableEvenWhenGranted(t *testing.T) {
	r, ha := haRig(t, func(dir string) Grant {
		g := reader(dir)
		g.HACall = []string{"homeassistant.restart", "scene.apply"}
		return g
	})
	c := r.dial()
	for _, a := range []string{"homeassistant.restart", "scene.apply"} {
		if err := c.HACall(ctx(t), a, nil, nil); code(err) != addonapi.CodeDenied {
			t.Errorf("%s: %v", a, err)
		}
	}
	if len(ha.recorded()) != 0 {
		t.Error("an uncallable action reached Home Assistant")
	}
}

func TestHAGet(t *testing.T) {
	r, ha := haRig(t, reader)
	ha.states["light.example"] = "on"
	ha.states["weather.example:temperature"] = strings.Repeat("é", addonapi.MaxHAValue) // past the limit, in two bytes each
	c := r.dial()
	st, err := c.HAGet(ctx(t), "light.example", "")
	if err != nil || st.State != "on" || !st.Known || st.Entity != "light.example" {
		t.Errorf("ha.get: %+v %v", st, err)
	}
	st, err = c.HAGet(ctx(t), "sensor.example_power", "")
	if err != nil || st.Known || st.State != "" {
		t.Errorf("ha.get of one not arrived yet: %+v %v", st, err)
	}
	st, err = c.HAGet(ctx(t), "weather.example", "temperature")
	if err != nil || !st.Cut || len(st.State) > addonapi.MaxHAValue || !strings.HasPrefix(st.State, "éé") || st.Attribute != "temperature" {
		t.Errorf("a long value: cut %v, %d bytes, %v", st.Cut, len(st.State), err)
	}
	// Without Home Assistant behind the server, unavailable.
	r.s.HA = nil
	if _, err := c.HAGet(ctx(t), "light.example", ""); code(err) != addonapi.CodeUnavailable {
		t.Errorf("without HA: %v", err)
	}
}

func nextHA(t *testing.T, c *addonapi.Client) addonapi.HAState {
	t.Helper()
	for {
		select {
		case ev := <-c.Events():
			if st, ok := addonapi.HAStateOf(ev); ok {
				return st
			}
		case <-time.After(5 * time.Second):
			t.Fatal("no ha.state")
		}
	}
}

// A change is sent to the add-on that reads it, and to no other; a fast one's changes are gathered and
// the latest sent.
func TestHAStateEvents(t *testing.T) {
	r, _ := haRig(t, reader)
	c := r.dial()
	r.s.HAChanged("light.other", "", "on") // not read
	r.s.HAChanged("light.example", "", "on")
	if st := nextHA(t, c); st.Entity != "light.example" || st.State != "on" || !st.Known {
		t.Errorf("first: %+v", st)
	}
	r.s.HAChanged("weather.example", "temperature", "21.5")
	if st := nextHA(t, c); st.Entity != "weather.example" || st.Attribute != "temperature" || st.State != "21.5" {
		t.Errorf("attribute: %+v", st)
	}
	// Ten changes at once: the first is sent, the rest gathered into the latest.
	r.freeze()
	for i := range 10 {
		r.s.HAChanged("sensor.example_power", "", string(rune('0'+i)))
	}
	if st := nextHA(t, c); st.State != "0" {
		t.Errorf("the first of a burst: %+v", st)
	}
	if st := nextHA(t, c); st.State != "9" {
		t.Errorf("the burst gathered: %+v", st)
	}
	select {
	case ev := <-c.Events():
		t.Errorf("more after the latest: %+v", ev)
	case <-time.After(3 * addonapi.HAStateEvery):
	}
}

// A call goes to Home Assistant with its targets and its data as text, and what Home Assistant says is
// the add-on's answer.
func TestHACall(t *testing.T) {
	r, ha := haRig(t, reader)
	c := r.dial()
	if err := c.HACall(ctx(t), "light.turn_on", []string{"light.example", "light.example"}, map[string]any{"brightness_pct": 40.0}); err != nil {
		t.Fatal(err)
	}
	if err := c.HACall(ctx(t), "script.example", nil, map[string]any{"loud": true}); err != nil {
		t.Fatal(err)
	}
	got := ha.recorded()
	if len(got) != 2 || got[0] != "meals light.turn_on light.example brightness_pct=40" || got[1] != "meals script.example " {
		t.Errorf("calls %q", got)
	}
	// A device whose Home Assistant does not let it perform actions: the add-on is told so.
	ha.mu.Lock()
	ha.err = addonapi.Errorf(addonapi.CodeUnavailable, "Home Assistant does not let this device perform actions")
	ha.mu.Unlock()
	err := c.HACall(ctx(t), "light.turn_on", []string{"light.example"}, nil)
	if code(err) != addonapi.CodeUnavailable || !strings.Contains(err.Error(), "perform actions") {
		t.Errorf("not allowed: %v", err)
	}
	r.s.HA = nil
	if err := c.HACall(ctx(t), "light.turn_on", []string{"light.example"}, nil); code(err) != addonapi.CodeUnavailable {
		t.Errorf("without HA: %v", err)
	}
}

// ha.call is held to its rate, and to MaxHACallsWaiting waiting for Home Assistant at once.
func TestHACallLimits(t *testing.T) {
	r, ha := haRig(t, reader)
	r.freeze()
	c := r.dial()
	limited := 0
	for range addonapi.HACallBurst + 3 {
		if err := c.HACall(ctx(t), "script.example", nil, nil); code(err) == addonapi.CodeRateLimited {
			limited++
		}
	}
	if limited != 3 {
		t.Errorf("past the burst of %d, %d were limited", addonapi.HACallBurst, limited)
	}

	r.advance(time.Minute)
	ha.mu.Lock()
	ha.hold = make(chan struct{})
	ha.mu.Unlock()
	// Each connection answers one request at a time: MaxConns connections hold one call each.
	var cs []*addonapi.Client
	for range addonapi.MaxHACallsWaiting - 1 {
		cs = append(cs, r.dial())
	}
	cs = append(cs, c)
	errs := make(chan error, len(cs))
	for _, cc := range cs {
		go func() { errs <- cc.HACall(context.Background(), "script.example", nil, nil) }()
	}
	eventually(t, "the calls to wait", func() bool { return ha.waiting() == addonapi.MaxHACallsWaiting })
	// The server counts them as waiting (TestHACallBusy has one more refused).
	r.s.mu.Lock()
	a := r.s.addons["meals"]
	waiting := a.ha.waiting
	r.s.mu.Unlock()
	if waiting != addonapi.MaxHACallsWaiting {
		t.Errorf("the server counts %d waiting", waiting)
	}
	close(ha.hold)
	for range cs {
		if err := <-errs; err != nil {
			t.Errorf("a held call: %v", err)
		}
	}
	r.s.mu.Lock()
	waiting = a.ha.waiting
	r.s.mu.Unlock()
	if waiting != 0 {
		t.Errorf("%d still counted waiting", waiting)
	}
}

// The busy answer, with the count at its cap.
func TestHACallBusy(t *testing.T) {
	r, _ := haRig(t, reader)
	c := r.dial()
	r.s.mu.Lock()
	r.s.addons["meals"].ha.waiting = addonapi.MaxHACallsWaiting
	r.s.mu.Unlock()
	if err := c.HACall(ctx(t), "script.example", nil, nil); code(err) != addonapi.CodeBusy {
		t.Errorf("past the cap: %v", err)
	}
}

// A call waiting for Home Assistant is let go when its connection closes, and nothing waits past the
// add-on stopping; changes waiting their turn are dropped with it.
func TestHACleanup(t *testing.T) {
	r, ha := haRig(t, reader)
	ha.hold = make(chan struct{})
	c := r.dial()
	go func() { _ = c.HACall(context.Background(), "script.example", nil, nil) }()
	eventually(t, "the call to wait", func() bool { return ha.waiting() == 1 })
	c.Close()
	eventually(t, "the call to be let go", func() bool { return ha.waiting() == 0 })

	c = r.dial()
	go func() { _ = c.HACall(context.Background(), "script.example", nil, nil) }()
	eventually(t, "the call to wait", func() bool { return ha.waiting() == 1 })
	r.freeze()
	r.s.HAChanged("light.example", "", "on")
	r.s.HAChanged("light.example", "", "off") // held for its turn
	r.s.mu.Lock()
	a := r.s.addons["meals"]
	r.s.mu.Unlock()
	r.s.Close("meals")
	eventually(t, "the call to be let go", func() bool { return ha.waiting() == 0 })
	r.s.mu.Lock()
	timer, held := a.ha.timer, len(a.ha.held)
	r.s.mu.Unlock()
	if timer != nil || held != 0 {
		t.Errorf("after Close: timer %v, %d held", timer != nil, held)
	}
	// And nothing more is gathered for it.
	r.s.HAChanged("light.example", "", "on")
}
