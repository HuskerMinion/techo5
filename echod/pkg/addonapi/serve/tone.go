package serve

import (
	"slices"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// Add-on tone shaping ("sound1", #927): an add-on granted sound.tone sends tone.set with up to
// addonapi.MaxToneFilters peaking filters and tone.clear to clear them. Filters live in RAM only,
// are never persisted by the daemon, and are cleared when the add-on's last connection closes, when
// it stops, when it is removed, or when its grant is reopened without sound.tone.
//
// Only one add-on may hold sound.tone on a device at a time: while one holds it, a second add-on's
// tone.set is refused with CodeBusy until the first clears, disconnects, stops, or loses the
// capability.

// Tone is the speaker's side of add-on tone shaping (Server.SetTone). SetTone is called outside the
// server's lock, serialized by toneMu so concurrent requests and drops always reach the speaker in
// the order they took effect. Passing nil or an empty slice clears the filters.
type Tone interface {
	SetTone(filters []addonapi.ToneFilter)
}

// SetTone gives the server the speaker's side of add-on tone shaping; nil refuses tone ops as
// unavailable.
func (s *Server) SetTone(t Tone) {
	s.mu.Lock()
	s.tone = t
	s.mu.Unlock()
}

func (s *Server) toneSink() Tone {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tone
}

// ToneOwner is the id of the add-on currently holding sound.tone, or "" when none does.
func (s *Server) ToneOwner() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.toneOwner
}

// ToneFilters is a copy of the active add-on peaking filters, or nil when none are set.
func (s *Server) ToneFilters() []addonapi.ToneFilter {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.toneFilters)
}

// syncTone pushes the current tone filters to the speaker sink, serialized by toneMu so an earlier
// tone.set goroutine can never overwrite a later tone.clear or disconnect drop.
func (s *Server) syncTone() {
	s.toneMu.Lock()
	defer s.toneMu.Unlock()
	s.mu.Lock()
	sink := s.tone
	filters := slices.Clone(s.toneFilters)
	s.mu.Unlock()
	if sink != nil {
		sink.SetTone(filters)
	}
}

// toneOp answers tone.set and tone.clear.
func (s *Server) toneOp(c *conn, req addonapi.Request) (any, error) {
	if s.toneSink() == nil {
		return nil, addonapi.Errorf(addonapi.CodeUnavailable, "this device has no tone control for an add-on")
	}
	a := c.a
	switch req.Op {
	case addonapi.OpToneSet:
		var set addonapi.ToneSet
		if err := args(req, &set); err != nil {
			return nil, err
		}
		s.mu.Lock()
		ok := a.toneSets.take(s.Now())
		s.mu.Unlock()
		if !ok {
			s.strike(a)
			return nil, addonapi.Errorf(addonapi.CodeRateLimited, "tone.set at most %d times a second", addonapi.ToneSetsPerSecond)
		}
		if err := addonapi.ValidToneFilters(set.Filters); err != nil {
			return nil, err
		}
		s.mu.Lock()
		select {
		case <-c.gone:
			s.mu.Unlock()
			return nil, addonapi.Errorf(addonapi.CodeUnavailable, "the connection has closed")
		default:
		}
		if s.addons[a.grant.ID] != a || a.ctx.Err() != nil {
			s.mu.Unlock()
			return nil, addonapi.Errorf(addonapi.CodeUnavailable, "the add-on stopped")
		}
		if len(a.conns) == 0 {
			s.mu.Unlock()
			return nil, addonapi.Errorf(addonapi.CodeUnavailable, "the connection has closed")
		}
		if s.toneOwner != "" && s.toneOwner != a.grant.ID {
			s.mu.Unlock()
			return nil, addonapi.Errorf(addonapi.CodeBusy, "another add-on already holds %s", addonapi.CapSoundTone)
		}
		s.toneOwner = a.grant.ID
		if len(set.Filters) == 0 {
			s.toneFilters = nil
		} else {
			s.toneFilters = slices.Clone(set.Filters)
		}
		s.mu.Unlock()
		s.syncTone()
		return nil, nil

	case addonapi.OpToneClear:
		if err := args(req, &addonapi.None{}); err != nil {
			return nil, err
		}
		s.mu.Lock()
		changed := false
		if s.toneOwner == a.grant.ID {
			s.toneOwner = ""
			s.toneFilters = nil
			changed = true
		}
		s.mu.Unlock()
		if changed {
			s.syncTone()
		}
		return nil, nil
	}
	return nil, addonapi.Errorf(addonapi.CodeUnknownOp, "there is no op %q", req.Op)
}

// toneDrop clears an add-on's tone filters and releases sound.tone when its last connection closes
// (and none has reconnected since) or the add-on stops, is removed, or is reopened without
// sound.tone.
func (s *Server) toneDrop(a *addon) {
	s.mu.Lock()
	changed := false
	if s.toneOwner == a.grant.ID && (s.addons[a.grant.ID] != a || len(a.conns) == 0) {
		s.toneOwner = ""
		s.toneFilters = nil
		changed = true
	}
	s.mu.Unlock()
	if changed {
		s.syncTone()
	}
}
