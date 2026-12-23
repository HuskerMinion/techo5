package serve

import (
	"slices"
	"sort"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// Button claims ("claim1"). The server keeps who claimed which press and answers ClaimedBy; whether
// the device then leaves a press to the add-on is the device's to decide (it keeps a press something on
// it is waiting for). Claims are in RAM only and go with the add-on's last connection (conn.close), so
// also when it stops and when it is removed.

// claimOp answers buttons.claim: the add-on's claims become exactly the list, and the answer is that
// list. A press another add-on has claimed is refused as busy, and nothing changes.
func (s *Server) claimOp(c *conn, req addonapi.Request) (any, error) {
	var bc addonapi.ButtonsClaim
	if err := args(req, &bc); err != nil {
		return nil, err
	}
	if err := addonapi.ValidButtonsClaim(bc); err != nil {
		return nil, err
	}
	s.mu.Lock()
	ok := c.a.claimSets.take(s.Now())
	s.mu.Unlock()
	if !ok {
		s.strike(c.a)
		return nil, addonapi.Errorf(addonapi.CodeRateLimited, "buttons.claim at most %d times a second", addonapi.ClaimsPerSecond)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// The connection may have closed since the request came in, and its claims with it (conn.close): one
	// written now would have nothing left to clear it.
	if s.addons[c.a.grant.ID] != c.a || !c.a.conns[c] {
		return nil, addonapi.Errorf(addonapi.CodeUnavailable, "the connection has closed")
	}
	for _, g := range bc.Claims {
		for id, other := range s.addons {
			if other != c.a && slices.Contains(other.claims, g) {
				return nil, addonapi.Errorf(addonapi.CodeBusy, "%s %s is claimed by %s", g.Button, g.Press, id)
			}
		}
	}
	c.a.claims = slices.Clone(bc.Claims)
	if c.a.claims == nil {
		c.a.claims = []addonapi.ButtonGesture{}
	}
	return addonapi.ButtonsClaim{Claims: c.a.claims}, nil
}

// ClaimedBy is the add-on that claimed the press, or "" when none has. Only an add-on still granted
// buttons.claim and connected counts.
func (s *Server) ClaimedBy(button, press string) string {
	g := addonapi.ButtonGesture{Button: button, Press: press}
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := make([]string, 0, len(s.addons))
	for id := range s.addons {
		ids = append(ids, id)
	}
	sort.Strings(ids) // one answer, whatever order the map gives
	for _, id := range ids {
		a := s.addons[id]
		if len(a.conns) > 0 && a.grant.Has(addonapi.CapButtonsClaim) && slices.Contains(a.claims, g) {
			return id
		}
	}
	return ""
}

// AnyClaims is whether any add-on holds a claim, so the device can skip looking at a press nobody
// claimed.
func (s *Server) AnyClaims() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range s.addons {
		if len(a.claims) > 0 {
			return true
		}
	}
	return false
}
