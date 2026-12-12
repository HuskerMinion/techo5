package serve

import (
	"slices"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// Stand-in pages (standin1): the device sends page.show to the add-on the owner chose in place of one
// of its own pages, and page.hide when that page comes down. For addonapi.StandInOpenWindow after
// page.show the add-on may screen.open its page once without counting against the usual rate limit
// (screenState.standinAt, OpScreenOpen); the display falls back to its own page when it does not.

// ShowStandIn tells add-on id to put its page up in place of the device's own (page.show), and opens
// the window in which screen.open is allowed for it. It says whether the add-on was told: false when
// it is not connected, lacks screen.standin, or does not stand in for that page, and the display then
// puts its own page up at once.
func (s *Server) ShowStandIn(id string, ev addonapi.PageShow) bool {
	s.mu.Lock()
	a := s.addons[id]
	told := a != nil && a.grant.Has(addonapi.CapScreenStandIn) && slices.Contains(a.grant.StandsIn, ev.Page)
	if told {
		connected := false
		for c := range a.conns {
			if c.greeted() {
				connected = true
			}
		}
		told = connected
	}
	if told {
		a.screen.standinAt = s.Now()
	}
	s.mu.Unlock()
	if !told {
		return false
	}
	s.Emit(id, addonapi.EventPageShow, ev)
	return true
}

// HideStandIn tells add-on id that the page it put up for page.show came down or was outranked
// (page.hide), and closes any open-window that page.show left unused.
func (s *Server) HideStandIn(id, page string) {
	s.mu.Lock()
	if a := s.addons[id]; a != nil {
		a.screen.standinAt = time.Time{}
	}
	s.mu.Unlock()
	s.Emit(id, addonapi.EventPageHide, addonapi.PageHide{Page: page})
}
