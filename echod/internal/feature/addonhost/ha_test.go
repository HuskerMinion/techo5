package addonhost

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/ygelfand/go-esphome-device/api"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addons"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addons/catalog"
	"github.com/HuskerMinion/techo5/echod/internal/feature/hastate"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// haRig is a Host whose Home Assistant is the test's: what is sent is kept, and answered by the test
// through Handle, as Home Assistant's answer arrives on the link.
type haRig struct {
	h *Host

	mu    sync.Mutex
	sent  []component.Call
	conn  bool
	reply func(component.Call) *pb.HomeassistantActionResponse // nil: no answer, as Home Assistant refusing
}

func newHARig(t *testing.T) *haRig {
	r := newHostRig(t)
	hr := &haRig{h: r.h, conn: true}
	r.h.ha.connected = func() bool { hr.mu.Lock(); defer hr.mu.Unlock(); return hr.conn }
	r.h.ha.send = func(c component.Call) {
		hr.mu.Lock()
		hr.sent = append(hr.sent, c)
		reply := hr.reply
		hr.mu.Unlock()
		if reply != nil {
			if a := reply(c); a != nil {
				go func() { _ = r.h.Handle(context.Background(), nil, a) }()
			}
		}
	}
	return hr
}

func (r *haRig) calls() []component.Call {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]component.Call(nil), r.sent...)
}

func (r *haRig) answer(f func(component.Call) *pb.HomeassistantActionResponse) {
	r.mu.Lock()
	r.reply = f
	r.mu.Unlock()
}

func (r *haRig) connect(on bool) { r.mu.Lock(); r.conn = on; r.mu.Unlock() }

func runs(c component.Call) *pb.HomeassistantActionResponse {
	return &pb.HomeassistantActionResponse{CallId: c.CallID, Success: true}
}

func shortWait(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	t.Cleanup(cancel)
	return ctx
}

// A call goes out as the device's own action, asking for Home Assistant's answer, never in the log, its
// targets as entity_id; what Home Assistant answers is the add-on's answer.
func TestHACallGoesThroughTheDevice(t *testing.T) {
	r := newHARig(t)
	r.answer(runs)
	err := r.h.ha.Call(context.Background(), "meals", "light.turn_on", []string{"light.example", "light.example_2"}, map[string]string{"brightness_pct": "40"})
	if err != nil {
		t.Fatal(err)
	}
	c := r.calls()[0]
	if c.Service != "light.turn_on" || c.CallID == 0 || !c.Quiet || c.Data["entity_id"] != "light.example, light.example_2" ||
		c.Data["brightness_pct"] != "40" || len(c.Templates) != 0 {
		t.Errorf("sent %+v", c)
	}
	// Home Assistant's own words for a failure, held to a line.
	r.answer(func(c component.Call) *pb.HomeassistantActionResponse {
		return &pb.HomeassistantActionResponse{CallId: c.CallID, ErrorMessage: "Action light.turn_on\nnot found." + strings.Repeat("x", 300)}
	})
	err = r.h.ha.Call(context.Background(), "meals", "light.turn_on", nil, nil)
	if addonapi.CodeOf(err) != addonapi.CodeBadRequest || strings.Contains(err.Error(), "\n") || len(err.Error()) > 300 {
		t.Errorf("a failure: %v", err)
	}
	// An answer to a call nobody waits for is let go.
	_ = r.h.Handle(context.Background(), nil, &pb.HomeassistantActionResponse{CallId: 9999, Success: true})
}

// Home Assistant not answering, on a connection where it never has, is it not letting the device perform
// actions: the add-on is told so, and its next calls are refused at once, until Home Assistant connects
// again or haRetry passes.
func TestHACallNotAllowed(t *testing.T) {
	r := newHARig(t)
	err := r.h.ha.Call(shortWait(t), "meals", "script.example", nil, nil)
	if addonapi.CodeOf(err) != addonapi.CodeUnavailable || !strings.Contains(err.Error(), "Allow the device to perform Home Assistant actions") {
		t.Fatalf("unanswered: %v", err)
	}
	if err := r.h.ha.Call(context.Background(), "meals", "script.example", nil, nil); err != errHANotAllowed {
		t.Errorf("the next: %v", err)
	}
	if n := len(r.calls()); n != 1 {
		t.Errorf("%d calls went to Home Assistant", n)
	}
	// A new connection tries again.
	component.Subscribed.Emit(struct{}{})
	r.answer(runs)
	if err := r.h.ha.Call(context.Background(), "meals", "script.example", nil, nil); err != nil {
		t.Errorf("after reconnecting: %v", err)
	}
	// Once Home Assistant has answered on this connection, a slow call is only slow.
	r.answer(nil)
	err = r.h.ha.Call(shortWait(t), "meals", "script.example", nil, nil)
	if err == errHANotAllowed || !strings.Contains(err.Error(), "may still run") {
		t.Errorf("slow: %v", err)
	}
	if err := r.h.ha.Call(shortWait(t), "meals", "script.example", nil, nil); err == errHANotAllowed {
		t.Error("refused at once after Home Assistant had answered")
	}
	// And after haRetry, refused ones are tried again.
	component.Subscribed.Emit(struct{}{})
	_ = r.h.ha.Call(shortWait(t), "meals", "script.example", nil, nil)
	r.h.ha.now = func() time.Time { return time.Now().Add(haRetry) }
	r.answer(runs)
	if err := r.h.ha.Call(context.Background(), "meals", "script.example", nil, nil); err != nil {
		t.Errorf("after haRetry: %v", err)
	}
}

// Without Home Assistant connected, nothing is sent; a call let go by its connection says so and marks
// nothing.
func TestHACallWithoutHomeAssistant(t *testing.T) {
	r := newHARig(t)
	r.connect(false)
	if err := r.h.ha.Call(context.Background(), "meals", "script.example", nil, nil); addonapi.CodeOf(err) != addonapi.CodeUnavailable || len(r.calls()) != 0 {
		t.Errorf("not connected: %v, %d sent", err, len(r.calls()))
	}
	r.connect(true)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := r.h.ha.Call(ctx, "meals", "script.example", nil, nil); err == errHANotAllowed {
		t.Error("a call let go was taken for Home Assistant refusing")
	}
	r.answer(runs)
	if err := r.h.ha.Call(context.Background(), "meals", "script.example", nil, nil); err != nil {
		t.Errorf("after one let go: %v", err)
	}
}

// What an add-on reads and calls is what its manifest lists and the owner agreed to, with the capability.
func TestHAGrant(t *testing.T) {
	g := addons.APIGrant{ID: "meals", Man: catalog.Manifest{Capabilities: []string{"ha.read", "ha.call"},
		HARead: []string{"light.example", "lock.example"}, HACall: []string{"light.turn_on", "lock.unlock"}},
		Agreed: catalog.Asks{Capabilities: []string{"ha.read", "ha.call"}, HARead: []string{"light.example"}, HACall: []string{"light.turn_on"}}}
	if got := haReads(g); len(got) != 1 || got[0] != "light.example" {
		t.Errorf("reads %v", got)
	}
	if got := haCalls(g); len(got) != 1 || got[0] != "light.turn_on" {
		t.Errorf("calls %v", got)
	}
	g.Agreed.Capabilities = []string{"ha.read"}
	if got := haCalls(g); len(got) != 0 {
		t.Errorf("calls without the capability agreed to: %v", got)
	}
}

// From Home Assistant's link to the add-on: a state that arrives for what it reads is a ha.state event
// and ha.get's answer, and a call is answered as Home Assistant answers it.
func TestHAThroughTheHost(t *testing.T) {
	// hastate is the device's one follower, kept between runs (-count): an entity of this run's own, so a
	// state the last run left behind is not taken for no change.
	ent := fmt.Sprintf("light.example_addonhost_%d", haRun.Add(1))
	r := newHostRig(t)
	man := mealsManifest()
	man.Capabilities = append(man.Capabilities, "ha.read", "ha.call")
	man.HARead, man.HACall = []string{ent}, []string{"light.turn_on"}
	r.g.Man = man
	r.g.Agreed = catalog.Asks{Capabilities: man.Capabilities, HARead: man.HARead, HACall: man.HACall}
	r.h.ha.connected = func() bool { return true }
	r.h.ha.send = func(c component.Call) {
		go func() { _ = r.h.Handle(context.Background(), nil, runs(c)) }()
	}
	r.h.Entities() // follows what it reads, as the entity list is read before a connection
	path, err := r.h.Open(r.g)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := addonapi.Dial(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = hastate.Get().Handle(ctx, nil, &pb.HomeAssistantStateResponse{EntityId: ent, State: "on"})
	_ = hastate.Get().Handle(ctx, nil, &pb.HomeAssistantStateResponse{EntityId: "light.other_addonhost", State: "on"})
	for {
		select {
		case ev := <-c.Events():
			st, ok := addonapi.HAStateOf(ev)
			if !ok {
				continue
			}
			if st.Entity != ent || st.State != "on" {
				t.Errorf("event %+v", st)
			}
		case <-ctx.Done():
			t.Fatal("no ha.state")
		}
		break
	}
	if st, err := c.HAGet(ctx, ent, ""); err != nil || st.State != "on" || !st.Known {
		t.Errorf("ha.get %+v %v", st, err)
	}
	if _, err := c.HAGet(ctx, "light.other_addonhost", ""); addonapi.CodeOf(err) != addonapi.CodeDenied {
		t.Errorf("ha.get of one not read: %v", err)
	}
	if err := c.HACall(ctx, "light.turn_on", []string{ent}, nil); err != nil {
		t.Errorf("ha.call: %v", err)
	}
}

// haRun numbers the runs of TestHAThroughTheHost in one process.
var haRun atomic.Int64
