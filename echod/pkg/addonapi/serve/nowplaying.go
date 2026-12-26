package serve

import (
	"context"
	"math"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// transportWithin is how long an add-on has to answer a transport command.
var transportWithin = 4 * time.Second

func checkNowPlaying(n addonapi.NowPlaying) error {
	for _, v := range []string{n.Source, n.Title, n.Artist, n.Album} {
		if utf8.RuneCountInString(v) > addonapi.MaxNowPlayingText {
			return addonapi.Errorf(addonapi.CodeTooLarge, "a name is at most %d characters", addonapi.MaxNowPlayingText)
		}
	}
	for _, v := range []float64{n.Position, n.Duration} {
		if math.IsNaN(v) || v < 0 || v > addonapi.MaxNowPlayingTime {
			return bad("position and duration are seconds, from 0")
		}
	}
	switch {
	case n.Art != "" && len(n.ArtData) > 0:
		return bad("give art or art_data, not both")
	case n.Art != "" && (len(n.Art) > addonapi.MaxNowPlayingArt || !plainHTTPS(n.Art)):
		return bad("art is an https URL of at most %d bytes, without a login in it", addonapi.MaxNowPlayingArt)
	case len(n.ArtData) > addonapi.MaxImage:
		return addonapi.Errorf(addonapi.CodeTooLarge, "art_data is at most %d bytes", addonapi.MaxImage)
	}
	return nil
}

// plainHTTPS is whether u is an https address, written so, with a host and no user name or password.
func plainHTTPS(u string) bool {
	a, err := url.Parse(u)
	return err == nil && strings.HasPrefix(u, "https://") && a.Host != "" && a.User == nil
}

// Transport asks an add-on to do a transport command pressed on the device, and says whether its source
// did it: false for unsupported, no answer in time, or no add-on to ask.
func (s *Server) Transport(id, command string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), transportWithin)
	defer cancel()
	r, err := s.ask(ctx, id, addonapi.EventTransport, addonapi.OpTransportReply, false, func(call uint64) any {
		return addonapi.TransportEvent{Call: call, Command: command}
	})
	return err == nil && r.OK
}

// nowPlayingSet hands a checked set to the device, unless its connection has closed meanwhile: the track
// has been dropped by then, or is about to be.
func (s *Server) nowPlayingSet(c *conn, n addonapi.NowPlaying) error {
	s.trackMu.Lock()
	defer s.trackMu.Unlock()
	s.mu.Lock()
	open := c.a.conns[c]
	if open {
		c.a.trackConn = c
	}
	s.mu.Unlock()
	if !open {
		return nil
	}
	return s.Device.NowPlaying(c.a.grant.ID, n)
}

// nowPlayingDrop clears what an add-on that is gone said it plays: nothing is left to answer its buttons.
// One that is back on a new connection by now, and has set a track there, keeps it.
func (s *Server) nowPlayingDrop(a *addon) {
	if s.Device == nil || !a.grant.Has(addonapi.CapNowPlaying) {
		return
	}
	s.trackMu.Lock()
	defer s.trackMu.Unlock()
	s.mu.Lock()
	cur := s.addons[a.grant.ID]
	back := cur != nil && cur.conns[cur.trackConn]
	s.mu.Unlock()
	if !back {
		_ = s.Device.NowPlaying(a.grant.ID, addonapi.NowPlaying{})
	}
}
