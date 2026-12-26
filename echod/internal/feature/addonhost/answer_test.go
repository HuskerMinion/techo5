package addonhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// house is a Home Assistant with some entities.
type house struct {
	mu      sync.Mutex
	states  map[string]hass.LiveEntity
	changed func(hass.LiveEntity)
	removed func(string)
	ctx     context.Context
	asked   [][]string
	err     error
	ran     []string
	rooms   map[string]string
}

func (h *house) follow(ctx context.Context, ids []string, changed func(hass.LiveEntity), removed func(string)) (answerLink, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.asked = append(h.asked, ids)
	if h.err != nil {
		return nil, h.err
	}
	h.ctx, h.changed, h.removed = ctx, changed, removed
	for _, id := range ids {
		if e, ok := h.states[id]; ok {
			changed(e)
		}
	}
	return h, nil
}

func (h *house) CallService(_ context.Context, domain, service string, data map[string]any) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.ran = append(h.ran, fmt.Sprint(domain, ".", service, " ", data))
	return h.err
}

func (h *house) Done() <-chan struct{} { return nil }

func (h *house) Rooms(context.Context) (map[string]string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.rooms, nil
}

func (h *house) times() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.asked)
}

func entity(id, state, class string) hass.LiveEntity {
	a := map[string]any{"friendly_name": id, "secret": "x"}
	if class != "" {
		a["device_class"] = class
	}
	return hass.LiveEntity{ID: id, State: state, Attrs: a}
}

// answerRig is an add-on with the capabilities given, connected to a host whose Home Assistant is h.
func answerRig(t *testing.T, caps ...string) (*hostRig, *house, *addonapi.Client) {
	t.Helper()
	r := newHostRig(t)
	r.g.Man.Capabilities = append(r.g.Man.Capabilities, caps...)
	r.g.Agreed.Capabilities = append(r.g.Agreed.Capabilities, caps...)
	h := &house{states: map[string]hass.LiveEntity{
		"light.example":      entity("light.example", "on", ""),
		"sensor.warm":        entity("sensor.warm", "21.5", "temperature"),
		"sensor.where":       entity("sensor.where", "at the office", ""),
		"binary_sensor.hall": entity("binary_sensor.hall", "on", "motion"),
	}}
	r.h.answers.follow = h.follow
	// So these run on a Dot's build too, which sends no answers (answer_dot_test.go).
	r.h.answers.wanted = r.h.srv.AnswerWanted
	r.h.answers.about = func(context.Context, string) ([]string, error) { return nil, nil }
	r.h.answers.times = answerTimes{after: 50 * time.Millisecond, first: 100 * time.Millisecond, follow: 5 * time.Second, flush: 10 * time.Millisecond}
	path, err := r.h.Open(r.g)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := addonapi.Dial(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return r, h, c
}

// nextAnswer is the next answer event of the add-on's.
func nextAnswer(t *testing.T, c *addonapi.Client) (*addonapi.AnswerEntities, *addonapi.AnswerState) {
	t.Helper()
	for {
		select {
		case ev, ok := <-c.Events():
			if !ok {
				t.Fatal("the connection ended")
			}
			switch ev.Event {
			case addonapi.EventAnswerEntities:
				var a addonapi.AnswerEntities
				if err := json.Unmarshal(ev.Data, &a); err != nil {
					t.Fatal(err)
				}
				return &a, nil
			case addonapi.EventAnswerState:
				var s addonapi.AnswerState
				if err := json.Unmarshal(ev.Data, &s); err != nil {
					t.Fatal(err)
				}
				return nil, &s
			}
		case <-time.After(5 * time.Second):
			t.Fatal("no answer event came")
		}
	}
}

func noAnswer(t *testing.T, c *addonapi.Client) {
	t.Helper()
	end := time.After(250 * time.Millisecond)
	for {
		select {
		case ev := <-c.Events():
			if ev.Event == addonapi.EventAnswerEntities || ev.Event == addonapi.EventAnswerState {
				t.Fatalf("an answer event came that should not have: %s %s", ev.Event, ev.Data)
			}
		case <-end:
			return
		}
	}
}

// An answer in a turn: the entities that may be told, in their order, then the state of each, then what
// changes, without the attributes nobody listed.
func TestAnAnswerIsToldWithItsStates(t *testing.T) {
	r, h, c := answerRig(t, addonapi.CapVoiceEvents, addonapi.CapAnswerEntities)
	r.h.voiceChanged(voice.State{Phase: addonapi.VoiceThinking})
	if err := r.h.answers.show("sensor.warm, light.example,camera.door,sensor.where,binary_sensor.hall,sensor.warm,light.nowhere", "ctx", 0); err != nil {
		t.Fatal(err)
	}
	a, _ := nextAnswer(t, c)
	if a == nil || !a.Voice || a.Seconds != answerSeconds || len(a.Entities) != 2 || a.Entities[0] != "sensor.warm" || a.Entities[1] != "light.example" {
		t.Fatalf("the answer is %+v", a)
	}
	for _, want := range []string{"sensor.warm 21.5", "light.example on"} {
		_, s := nextAnswer(t, c)
		if s == nil || s.Entity+" "+s.State != want || s.Ask != a.Ask || s.Attrs["friendly_name"] != s.Entity || s.Attrs["secret"] != nil {
			t.Fatalf("state %+v, want %s", s, want)
		}
	}
	h.changed(entity("light.example", "off", ""))
	if _, s := nextAnswer(t, c); s == nil || s.State != "off" {
		t.Fatalf("after a change: %+v", s)
	}
	h.removed("light.example")
	if _, s := nextAnswer(t, c); s == nil || s.State != "unavailable" {
		t.Fatalf("after it went away: %+v", s)
	}
	// What was left out stays out, and so does a sensor that turned into something else.
	h.changed(entity("sensor.where", "at home", "temperature"))
	h.changed(entity("sensor.warm", "somebody", ""))
	noAnswer(t, c)
	if got := h.asked[0]; len(got) != 5 {
		t.Errorf("Home Assistant was asked for %v", got)
	}
}

// Every device is asked to show a turn's entities, and only the one in the turn does; without a turn
// each one does.
func TestOnlyTheDeviceInTheTurnShowsIt(t *testing.T) {
	r, h, c := answerRig(t, addonapi.CapVoiceEvents, addonapi.CapAnswerEntities)
	show := func(turn string) {
		t.Helper()
		if err := r.h.answers.show("light.example", turn, 500); err != nil {
			t.Fatal(err)
		}
	}
	show("ctx")
	if h.times() != 0 {
		t.Fatal("a turn elsewhere was followed")
	}
	r.h.voiceChanged(voice.State{Phase: addonapi.VoiceThinking})
	r.h.voiceChanged(voice.State{Phase: addonapi.VoiceReplying})
	r.h.voiceChanged(voice.State{Phase: addonapi.VoiceIdle})
	show("ctx") // just after the turn
	if a, _ := nextAnswer(t, c); a == nil || !a.Voice || a.Seconds != answerSecondsMax {
		t.Fatalf("just after the turn: %+v", a)
	}
	nextAnswer(t, c)
	time.Sleep(60 * time.Millisecond)
	show("ctx")
	if h.times() != 1 {
		t.Fatal("an answer long after the turn was followed")
	}
	show("")
	if a, _ := nextAnswer(t, c); a == nil || a.Voice {
		t.Fatalf("an automation's: %+v", a)
	}
}

// A newer answer ends the one before it: its connection is let go and nothing more of it is told.
func TestANewerAnswerReplacesTheOneBefore(t *testing.T) {
	r, h, c := answerRig(t, addonapi.CapVoiceEvents, addonapi.CapAnswerEntities)
	_ = r.h.answers.show("light.example", "", 5)
	first, _ := nextAnswer(t, c)
	nextAnswer(t, c)
	h.mu.Lock()
	old, ctx := h.changed, h.ctx
	h.mu.Unlock()
	_ = r.h.answers.show("sensor.warm", "", 5)
	second, _ := nextAnswer(t, c)
	if second == nil || second.Ask <= first.Ask {
		t.Fatalf("the second answer is %+v after %+v", second, first)
	}
	nextAnswer(t, c)
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Error("the first answer is still followed")
	}
	old(entity("light.example", "off", ""))
	noAnswer(t, c)
}

// Two calls in one turn are one answer about both; the next turn starts afresh.
func TestCallsInOneTurnAddUp(t *testing.T) {
	r, h, _ := answerRig(t, addonapi.CapVoiceEvents, addonapi.CapAnswerEntities)
	show := func(id, turn, want string) {
		t.Helper()
		n := h.times()
		if err := r.h.answers.show(id, turn, 0); err != nil {
			t.Fatal(err)
		}
		for end := time.Now().Add(5 * time.Second); h.times() == n; time.Sleep(time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("not followed")
			}
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		if got := strings.Join(h.asked[n], " "); got != want {
			t.Errorf("%s: followed %q, want %q", id, got, want)
		}
	}
	turn := func() {
		r.h.voiceChanged(voice.State{Phase: addonapi.VoiceIdle})
		r.h.voiceChanged(voice.State{Phase: addonapi.VoiceThinking})
	}
	turn()
	show("light.example", "a", "light.example")
	show("sensor.warm,light.example", "a", "light.example sensor.warm")
	turn()
	show("sensor.warm", "b", "sensor.warm")
	show("light.example", "", "light.example") // an automation's stands alone
}

// Nothing is read from Home Assistant for nobody: without an add-on told of answers, or with nothing
// that may be told.
func TestNothingIsReadForNobody(t *testing.T) {
	r, h, c := answerRig(t, addonapi.CapVoiceEvents)
	if err := r.h.answers.show("light.example", "", 0); err != nil || h.times() != 0 {
		t.Errorf("without the capability: %v, asked %d times", err, h.times())
	}
	noAnswer(t, c)

	r, h, c = answerRig(t, addonapi.CapVoiceEvents, addonapi.CapAnswerEntities)
	if err := r.h.answers.show("camera.door, nonsense", "", 0); err == nil || h.times() != 0 {
		t.Errorf("with nothing to show: %v, asked %d times", err, h.times())
	}
	// One that may be asked for and turns out to be something private.
	if err := r.h.answers.show("sensor.where", "", 0); err != nil {
		t.Error(err)
	}
	noAnswer(t, c)
	h.mu.Lock()
	h.err = errors.New("no Home Assistant")
	h.mu.Unlock()
	if err := r.h.answers.show("light.example", "", 0); err != nil {
		t.Error(err)
	}
	noAnswer(t, c)
}
