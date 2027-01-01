package addonhost

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/answerfilter"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// What an add-on may do with the entities of an answer (answer.control), and the rooms they are in. Both go
// over the connection the answer's states come by, so there is nothing to be done with an answer that is no
// longer followed, and nothing with an entity the add-on was not told of.

// answerLink is the connection an answer is followed over.
type answerLink interface {
	CallService(ctx context.Context, domain, service string, data map[string]any) error
	// Rooms is the name of the room each entity is in, by entity id, for those that are in one.
	Rooms(ctx context.Context) (map[string]string, error)
	// Done is closed once the connection has ended.
	Done() <-chan struct{}
}

// answerOpen is the answer followed.
type answerOpen struct {
	ask   uint64
	link  answerLink
	attrs func(id string) (map[string]any, bool) // an entity's, where it is one of the answer's
}

// control is answer.call (serve.Server.AnswerControl). The server has seen to it that somebody just touched
// the add-on's page since the answer call.Ask came.
func (a *answers) control(ctx context.Context, call addonapi.AnswerCall) error {
	a.mu.Lock()
	open := a.now
	a.mu.Unlock()
	if open == nil || open.ask != call.Ask {
		return addonapi.Errorf(addonapi.CodeUnavailable, "the answer is over, or another took its place")
	}
	attrs, ok := open.attrs(call.Entity)
	if !ok {
		return addonapi.Errorf(addonapi.CodeDenied, "%q is not one of the answer's entities", call.Entity)
	}
	data, err := answerfilter.Control(call.Entity, call.Action, call.Data, attrs)
	if err != nil {
		return addonapi.Errorf(addonapi.CodeDenied, "%v", err)
	}
	data["entity_id"] = call.Entity
	a.current(call.Ask, func() { a.end.Reset(a.times.follow) })
	domain := answerfilter.Domain(call.Entity)
	err = open.link.CallService(ctx, domain, call.Action, data)
	if err == nil {
		return nil
	}
	words, refused := strings.CutPrefix(err.Error(), "hass: ")
	logged := []any{"action", domain + "." + call.Action}
	if !refused {
		logged = append(logged, "err", err) // Home Assistant's words for a refusal may name entities
	}
	slog.Warn("an action on an answer's entity was not run", logged...)
	if refused && ctx.Err() == nil {
		return addonapi.Errorf(addonapi.CodeBadRequest, "Home Assistant did not run %s.%s: %s", domain, call.Action, haWords(words))
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return addonapi.Errorf(addonapi.CodeUnavailable, "Home Assistant did not answer within %v; the action may still run", addonapi.HACallWait)
	}
	return addonapi.Errorf(addonapi.CodeUnavailable, "the connection to Home Assistant ended")
}

// roomsEvery is how long the rooms are kept before they are asked for again.
const roomsEvery = time.Hour

// answerRooms is the rooms as Home Assistant last had them.
type answerRooms struct {
	mu sync.Mutex
	by map[string]string
	at time.Time
}

// of is the room of each entity, asked over link where those known are old. Where they cannot be asked,
// those known stay.
func (r *answerRooms) of(ctx context.Context, link answerLink) map[string]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.by != nil && time.Since(r.at) < roomsEvery {
		return r.by
	}
	by, err := link.Rooms(ctx)
	if err != nil {
		if ctx.Err() == nil {
			slog.Debug("the rooms of an answer's entities could not be read", "err", err)
		}
		return r.by
	}
	r.by, r.at = by, time.Now()
	return by
}

// liveLink is an answer's connection to Home Assistant.
type liveLink struct{ *hass.Live }

func (l liveLink) Rooms(ctx context.Context) (map[string]string, error) {
	areas, _, devices, entities, err := l.Registries(ctx)
	if err != nil {
		return nil, err
	}
	return roomsOf(areas, devices, entities), nil
}

// roomsOf is the name of each entity's room: its own, or else its device's.
func roomsOf(areas []hass.Area, devices []hass.Device, entities []hass.Registered) map[string]string {
	name, in := map[string]string{}, map[string]string{}
	for _, a := range areas {
		name[a.ID] = a.Name
	}
	for _, d := range devices {
		in[d.ID] = d.Area
	}
	out := map[string]string{}
	for _, e := range entities {
		if n := name[cmp.Or(e.Area, in[e.Device])]; n != "" {
			out[e.ID] = n
		}
	}
	return out
}
