package serve

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// Home Assistant reads and calls (stage 3): ha.get and ha.state for the entities an add-on reads, ha.call
// for the actions it lists. The server holds each to the add-on's grant, its limits and its deadlines;
// what Home Assistant has and does is the HA's, which the daemon gives it (feature/addonhost) and the
// fake daemon fakes. The add-on is never given anything of the link itself: values in, words of a
// refusal out.

// HA is Home Assistant as add-ons reach it through the device.
type HA interface {
	// State is the last value Home Assistant sent of an entity's state (attribute "") or one attribute
	// of it, and whether one has arrived.
	State(entity, attribute string) (string, bool)
	// Call asks Home Assistant to run the action, with the entity ids as its targets and the data as
	// its data, as the device's own action, and returns once Home Assistant says it ran, or ctx ends. A
	// refusal it can put in words is an *addonapi.Error.
	Call(ctx context.Context, id, action string, entities []string, data map[string]string) error
}

// haKey is one entity's state, or one attribute of it.
type haKey struct{ entity, attribute string }

// haWatch is one add-on's ha.state events waiting their turn, and its calls; under the server's mu.
type haWatch struct {
	calls   bucket // ha.call
	waiting int    // calls waiting for Home Assistant's answer now

	sent   map[haKey]time.Time // when each was last sent
	held   map[haKey]string    // changes waiting for HAStateEvery to pass, the latest of each
	timer  *time.Timer         // sends what is held
	closed bool
}

// haState is a value as ha.get and ha.state say it.
func haState(k haKey, value string, known bool) addonapi.HAState {
	v, cut := addonapi.CutHAValue(value)
	return addonapi.HAState{Entity: k.entity, Attribute: k.attribute, State: v, Known: known, Cut: cut}
}

// HAChanged is a value Home Assistant sent: each add-on that reads it is told, at most once every
// addonapi.HAStateEvery for each entity or attribute, a faster one's changes gathered and the latest
// sent. Only connections that have said hello hear it; one that connects later asks ha.get.
func (s *Server) HAChanged(entity, attribute, value string) {
	k := haKey{entity, attribute}
	ref := addonapi.HARef(entity, attribute)
	now := s.Now()
	type send struct {
		id string
		st addonapi.HAState
	}
	var sends []send
	s.mu.Lock()
	for id, a := range s.addons {
		if !a.grant.Has(addonapi.CapHARead) || !slices.Contains(a.grant.HARead, ref) {
			continue
		}
		w := &a.ha
		if w.closed {
			continue
		}
		if w.sent == nil {
			w.sent, w.held = map[haKey]time.Time{}, map[haKey]string{}
		}
		if _, waiting := w.held[k]; !waiting && now.Sub(w.sent[k]) >= addonapi.HAStateEvery {
			w.sent[k] = now
			sends = append(sends, send{id, haState(k, value, true)})
			continue
		}
		w.held[k] = value
		if w.timer == nil {
			w.timer = time.AfterFunc(addonapi.HAStateEvery, func() { s.haFlush(a) })
		}
	}
	s.mu.Unlock()
	for _, o := range sends {
		s.Emit(o.id, addonapi.EventHAState, o.st)
	}
}

// haFlush sends an add-on's held changes, each the latest.
func (s *Server) haFlush(a *addon) {
	now := s.Now()
	s.mu.Lock()
	w := &a.ha
	w.timer = nil
	held := w.held
	w.held = map[haKey]string{}
	live := !w.closed && s.addons[a.grant.ID] == a
	for k := range held {
		w.sent[k] = now
	}
	s.mu.Unlock()
	if !live {
		return
	}
	keys := make([]haKey, 0, len(held))
	for k := range held {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(x, y haKey) int {
		if c := cmp.Compare(x.entity, y.entity); c != 0 {
			return c
		}
		return cmp.Compare(x.attribute, y.attribute)
	})
	for _, k := range keys {
		s.Emit(a.grant.ID, addonapi.EventHAState, haState(k, held[k], true))
	}
}

// haClose lets go of what an add-on that stops had waiting.
func (s *Server) haClose(a *addon) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a.ha.closed = true
	a.ha.held = nil
	if a.ha.timer != nil {
		a.ha.timer.Stop()
		a.ha.timer = nil
	}
}

// haOp answers ha.get and ha.call.
func (s *Server) haOp(c *conn, req addonapi.Request) (any, error) {
	g := c.a.grant
	switch req.Op {
	case addonapi.OpHAGet:
		var q addonapi.HAGet
		if err := args(req, &q); err != nil {
			return nil, err
		}
		ref := addonapi.HARef(q.Entity, q.Attribute)
		if !slices.Contains(g.HARead, ref) {
			return nil, addonapi.Errorf(addonapi.CodeDenied, "%s is not among what the add-on reads from Home Assistant", ref)
		}
		if s.HA == nil {
			return nil, addonapi.Errorf(addonapi.CodeUnavailable, "this device reads nothing from Home Assistant for add-ons")
		}
		v, known := s.HA.State(q.Entity, q.Attribute)
		return haState(haKey{q.Entity, q.Attribute}, v, known), nil

	case addonapi.OpHACall:
		var call addonapi.HACall
		if err := args(req, &call); err != nil {
			return nil, err
		}
		if !slices.Contains(g.HACall, call.Action) || addonapi.ValidHAAction(call.Action) != nil {
			return nil, addonapi.Errorf(addonapi.CodeDenied, "%q is not among the actions the add-on may call", call.Action)
		}
		readable := addonapi.HAEntities(g.HARead)
		var targets []string
		for _, e := range call.EntityID {
			if !slices.Contains(readable, e) {
				return nil, addonapi.Errorf(addonapi.CodeDenied, "%q is not among the entities the add-on reads, which are all a call may act on", e)
			}
			if !slices.Contains(targets, e) {
				targets = append(targets, e)
			}
		}
		data, err := addonapi.HAData(call.Data, readable)
		if err != nil {
			return nil, bad("%v", err)
		}
		if s.HA == nil {
			return nil, addonapi.Errorf(addonapi.CodeUnavailable, "this device calls no Home Assistant action for add-ons")
		}
		return nil, s.haRun(c, req.Op, func(ctx context.Context) error { return s.HA.Call(ctx, g.ID, call.Action, targets, data) })
	}
	return nil, addonapi.Errorf(addonapi.CodeUnknownOp, "there is no op %q", req.Op)
}

// haRun has Home Assistant run something for the add-on, within the limits its calls have together, and
// returns once it answered.
func (s *Server) haRun(c *conn, op string, run func(ctx context.Context) error) error {
	a := c.a
	s.mu.Lock()
	ok := a.ha.calls.take(s.Now())
	busy := ok && a.ha.waiting >= addonapi.MaxHACallsWaiting
	if ok && !busy {
		a.ha.waiting++
	}
	s.mu.Unlock()
	switch {
	case !ok:
		s.strike(a)
		return addonapi.Errorf(addonapi.CodeRateLimited, "%s %d at once, then one every %v", op, addonapi.HACallBurst, addonapi.HACallEvery)
	case busy:
		return addonapi.Errorf(addonapi.CodeBusy, "%d of the add-on's calls wait for Home Assistant already", addonapi.MaxHACallsWaiting)
	}
	defer func() {
		s.mu.Lock()
		a.ha.waiting--
		s.mu.Unlock()
	}()
	// Until Home Assistant answers, at most HACallWait, and no longer than the connection or the
	// add-on lasts.
	ctx, cancel := context.WithTimeout(a.ctx, addonapi.HACallWait)
	defer cancel()
	go func() {
		select {
		case <-c.gone:
			cancel()
		case <-ctx.Done():
		}
	}()
	return run(ctx)
}
