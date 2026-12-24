package addonhost

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// What is done with an answer's entities reaches Home Assistant for those told, while the answer is the one
// followed, and only what may be done.
func TestAnAnswersEntitiesAreControlled(t *testing.T) {
	r, h, c := answerRig(t, addonapi.CapVoiceEvents, addonapi.CapAnswerEntities)
	h.states["lock.door"] = entity("lock.door", "locked", "")
	if err := r.h.answers.show("light.example, sensor.where, lock.door", "", 0); err != nil {
		t.Fatal(err)
	}
	a, _ := nextAnswer(t, c)
	try := func(ask uint64, id, action string, data map[string]any) string {
		t.Helper()
		err := r.h.srv.AnswerControl(context.Background(), addonapi.AnswerCall{Ask: ask, Entity: id, Action: action, Data: data})
		var e *addonapi.Error
		if err != nil && !errors.As(err, &e) {
			t.Fatal(err)
		}
		if e == nil {
			return ""
		}
		return e.Code
	}
	if got := try(a.Ask, "light.example", "turn_on", map[string]any{"brightness_pct": 40.0}); got != "" {
		t.Fatal(got)
	}
	for _, no := range []string{
		try(a.Ask, "light.other", "turn_on", nil),
		try(a.Ask, "sensor.where", "turn_on", nil),
		try(a.Ask, "lock.door", "unlock", nil),
		try(a.Ask, "light.example", "toggle", nil),
	} {
		if no != addonapi.CodeDenied {
			t.Errorf("refused as %q", no)
		}
	}
	if got := try(a.Ask+1, "light.example", "turn_on", nil); got != addonapi.CodeUnavailable {
		t.Errorf("another answer's: %q", got)
	}
	if len(h.ran) != 1 || h.ran[0] != "light.turn_on map[brightness_pct:40 entity_id:light.example]" {
		t.Errorf("Home Assistant ran %q", h.ran)
	}
	fail := func(err error) {
		h.mu.Lock()
		h.err = err
		h.mu.Unlock()
	}
	fail(errors.New("hass: not_found no such service"))
	if got := try(a.Ask, "light.example", "turn_off", nil); got != addonapi.CodeBadRequest {
		t.Errorf("one Home Assistant refused: %q", got)
	}
	fail(errors.New("read tcp: broken"))
	if got := try(a.Ask, "light.example", "turn_off", nil); got != addonapi.CodeUnavailable {
		t.Errorf("with the connection gone: %q", got)
	}
}

// An answer is followed for as long as somebody uses it, and for its time after that.
func TestAnAnswerLastsWhileUsed(t *testing.T) {
	r, _, c := answerRig(t, addonapi.CapVoiceEvents, addonapi.CapAnswerEntities)
	r.h.answers.times.follow = time.Second
	if err := r.h.answers.show("light.example", "", 0); err != nil {
		t.Fatal(err)
	}
	a, _ := nextAnswer(t, c)
	on := func() error {
		return r.h.srv.AnswerControl(context.Background(), addonapi.AnswerCall{Ask: a.Ask, Entity: "light.example", Action: "turn_on"})
	}
	for range 7 {
		time.Sleep(200 * time.Millisecond)
		if err := on(); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(1500 * time.Millisecond)
	if on() == nil {
		t.Error("an answer long over was controlled")
	}
}

// The room an entity is in is told with its state, where it is in one.
func TestAnAnswersRooms(t *testing.T) {
	r, h, c := answerRig(t, addonapi.CapVoiceEvents, addonapi.CapAnswerEntities)
	h.rooms = map[string]string{"light.example": "Living room"}
	if err := r.h.answers.show("light.example, sensor.warm", "", 0); err != nil {
		t.Fatal(err)
	}
	areas := map[string]string{}
	for areas["light.example"] == "" || len(areas) < 2 {
		if _, s := nextAnswer(t, c); s != nil {
			areas[s.Entity] = s.Area
		}
	}
	if areas["light.example"] != "Living room" || areas["sensor.warm"] != "" {
		t.Errorf("the rooms are %v", areas)
	}

	got := roomsOf([]hass.Area{{ID: "a", Name: "Hall"}, {ID: "b", Name: "Attic"}}, []hass.Device{{ID: "d", Area: "a"}, {ID: "e"}},
		[]hass.Registered{{ID: "light.own", Area: "b", Device: "d"}, {ID: "light.device", Device: "d"}, {ID: "light.none", Device: "e"}, {ID: "light.gone", Area: "x"}})
	if len(got) != 2 || got["light.own"] != "Attic" || got["light.device"] != "Hall" {
		t.Errorf("the rooms are %v", got)
	}
}
