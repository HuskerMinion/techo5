//go:build !dot

package dashboard

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
)

// Levels sent while a dial turns go one at a time, the newest waiting behind the call on its way and
// the ones it replaced never sent: an older level cannot land after a newer one.
func TestLevelsGoInTurnAndOnlyTheNewestWaits(t *testing.T) {
	var mu sync.Mutex
	var sent []int
	release := make(chan struct{})
	prev := callService
	callService = func(_ *hass.Live, _ context.Context, _, _ string, data map[string]any) error {
		mu.Lock()
		sent = append(sent, data["brightness_pct"].(int))
		first := len(sent) == 1
		mu.Unlock()
		if first {
			<-release // the first call is slow, as a busy Zigbee group's is
		}
		return nil
	}
	t.Cleanup(func() { callService = prev })

	f := &Feature{}
	s := &session{f: f, src: noSource{}, live: &hass.Live{}, states: map[string]hass.LiveEntity{}, pending: map[string]pending{}}
	f.drawn = s
	a := Adjust{Entity: "light.office", Kind: "brightness", Min: 0, Max: 100, Step: 1}
	f.SetLevel(a, 20)
	time.Sleep(50 * time.Millisecond) // the first on its way
	f.SetLevel(a, 40)
	f.SetLevel(a, 60)
	f.SetLevel(a, 80)
	close(release)

	deadline := time.Now().Add(2 * time.Second)
	for {
		s.mu.Lock()
		_, busy := s.levels[a.Entity]
		s.mu.Unlock()
		if !busy || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(sent, []int{20, 80}) {
		t.Errorf("levels sent %v, want [20 80]", sent)
	}
}

// levelRig is a session whose level calls are seen, each with the connection it went on: the first one
// waits for release, as a call on a connection that is dropping does, and then fails.
func levelRig(t *testing.T) (s *session, a Adjust, release chan struct{}, sent func() ([]*hass.Live, []int), ended map[*hass.Live]bool, mu *sync.Mutex) {
	mu = &sync.Mutex{}
	var lives []*hass.Live
	var levels []int
	release = make(chan struct{})
	ended = map[*hass.Live]bool{}
	prevCall, prevEnded := callService, liveEnded
	callService = func(live *hass.Live, _ context.Context, _, _ string, data map[string]any) error {
		mu.Lock()
		lives, levels = append(lives, live), append(levels, data["brightness_pct"].(int))
		first := len(levels) == 1
		mu.Unlock()
		if first {
			<-release
			return errors.New("connection closed")
		}
		return nil
	}
	liveEnded = func(l *hass.Live) bool {
		mu.Lock()
		defer mu.Unlock()
		return ended[l]
	}
	t.Cleanup(func() { callService, liveEnded = prevCall, prevEnded })
	f := &Feature{}
	s = &session{f: f, src: noSource{}, live: &hass.Live{}, states: map[string]hass.LiveEntity{}, pending: map[string]pending{}}
	f.drawn = s
	a = Adjust{Entity: "light.office", Kind: "brightness", Min: 0, Max: 100, Step: 1}
	sent = func() ([]*hass.Live, []int) {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(lives), slices.Clone(levels)
	}
	return s, a, release, sent, ended, mu
}

// waitLevels waits for the entity's level calls to be over, or two seconds.
func waitLevels(s *session, entity string) {
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		_, busy := s.levels[entity]
		s.mu.Unlock()
		if !busy {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A level waiting behind one whose connection ended goes on the connection opened after it, not the
// ended one, where it would be lost.
func TestAWaitingLevelGoesOnTheNewConnection(t *testing.T) {
	s, a, release, sent, ended, mu := levelRig(t)
	old := s.live
	s.f.SetLevel(a, 20)
	time.Sleep(50 * time.Millisecond) // the first on its way
	s.f.SetLevel(a, 80)
	mu.Lock()
	ended[old] = true // the connection drops under it
	mu.Unlock()
	close(release)
	time.Sleep(50 * time.Millisecond) // the waiting level finds no connection to go on yet
	if _, levels := sent(); len(levels) != 1 {
		t.Fatalf("sent %v on an ended connection", levels)
	}
	renewed := &hass.Live{}
	s.mu.Lock()
	s.live = renewed // as once does on reconnecting
	s.renew()
	s.mu.Unlock()
	waitLevels(s, a.Entity)
	lives, levels := sent()
	if !slices.Equal(levels, []int{20, 80}) || lives[1] != renewed {
		t.Errorf("sent %v, the second on the new connection: %v; want [20 80] on it", levels, len(lives) > 1 && lives[1] == renewed)
	}
}

// A level waiting when the session is closed is let go, not sent, and nothing is left waiting.
func TestAWaitingLevelStopsWithTheSession(t *testing.T) {
	s, a, release, sent, ended, mu := levelRig(t)
	s.f.SetLevel(a, 20)
	time.Sleep(50 * time.Millisecond)
	s.f.SetLevel(a, 80)
	mu.Lock()
	ended[s.live] = true
	mu.Unlock()
	s.mu.Lock()
	s.stopped = true // as close does, without a real connection to close
	s.renew()
	s.mu.Unlock()
	close(release)
	waitLevels(s, a.Entity)
	if _, levels := sent(); !slices.Equal(levels, []int{20}) {
		t.Errorf("sent %v after the session closed, want [20]", levels)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, busy := s.levels[a.Entity]; busy {
		t.Error("a level is still waiting")
	}
}

// callsRig is a session whose service calls are seen in order, as service and brightness ("turn_on 20"),
// the first waiting for release.
func callsRig(t *testing.T) (s *session, a Adjust, release chan struct{}, calls func() []string) {
	var mu sync.Mutex
	var got []string
	release = make(chan struct{})
	prev := callService
	callService = func(_ *hass.Live, _ context.Context, _, service string, data map[string]any) error {
		if b, ok := data["brightness_pct"]; ok {
			service = fmt.Sprint(service, " ", b)
		}
		mu.Lock()
		got = append(got, service)
		first := len(got) == 1
		mu.Unlock()
		if first {
			<-release
		}
		return nil
	}
	t.Cleanup(func() { callService = prev })
	f := &Feature{}
	s = &session{f: f, src: noSource{}, live: &hass.Live{}, states: map[string]hass.LiveEntity{}, pending: map[string]pending{}}
	f.drawn = s
	a = Adjust{Entity: "light.office", Kind: "brightness", Min: 0, Max: 100, Step: 1}
	calls = func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(got)
	}
	return s, a, release, calls
}

// A tap that turns a light off drops the level waiting to go to it: sent after the tap, it would turn
// the light back on. What the tap asked is what the tile goes on showing.
func TestATapDropsTheWaitingLevel(t *testing.T) {
	for _, tap := range []Action{
		{Entity: "light.office", Service: "light.toggle"},
		{Entity: "light.office", Service: "light.turn_off"},
		{Entity: "script.leave", Service: "light.turn_off", Data: map[string]any{"entity_id": []any{"light.hall", "light.office"}}},
	} {
		s, a, release, calls := callsRig(t)
		s.f.SetLevel(a, 20)
		time.Sleep(50 * time.Millisecond) // the first on its way
		s.f.SetLevel(a, 80)               // waits behind it
		s.f.Tap(tap)
		time.Sleep(50 * time.Millisecond)
		close(release)
		waitLevels(s, a.Entity)
		_, service, _ := strings.Cut(tap.Service, ".")
		if got, want := calls(), []string{"turn_on 20", service}; !slices.Equal(got, want) {
			t.Errorf("%s: called %v, want %v", tap.Service, got, want)
		}
		s.mu.Lock()
		if p, ok := s.pending[a.Entity]; service == "toggle" && (!ok || !p.flip) {
			t.Errorf("the tap is no longer shown: %+v", p)
		}
		s.mu.Unlock()

		// The light takes levels again after it.
		s.f.SetLevel(a, 50)
		time.Sleep(50 * time.Millisecond)
		waitLevels(s, a.Entity)
		if got := calls(); got[len(got)-1] != "turn_on 50" {
			t.Errorf("%s: a level after the tap was not sent: %v", tap.Service, got)
		}
	}
}

// A level waiting for a new connection is dropped by a tap as one waiting behind a call is.
func TestATapDropsALevelWaitingForAConnection(t *testing.T) {
	s, a, release, sent, ended, mu := levelRig(t)
	close(release)
	mu.Lock()
	ended[s.live] = true
	mu.Unlock()
	s.f.SetLevel(a, 80)
	time.Sleep(50 * time.Millisecond) // looking for a connection
	s.mu.Lock()
	s.dropLevel("toggle", map[string]any{"entity_id": a.Entity})
	s.live = &hass.Live{}
	s.renew()
	s.mu.Unlock()
	waitLevels(s, a.Entity)
	if _, levels := sent(); len(levels) != 0 {
		t.Errorf("sent %v after the tap, want nothing", levels)
	}
}

// Only a tap about the same thing drops the level: a color picked, a player paused or another light
// tapped leaves it to be sent.
func TestATapOnSomethingElseKeepsTheWaitingLevel(t *testing.T) {
	light := levelAsk{"light", "turn_on", map[string]any{"brightness_pct": 80}}
	for _, c := range []struct {
		name    string
		waiting levelAsk
		service string
		data    map[string]any
		dropped bool
	}{
		{"toggled", light, "toggle", map[string]any{"entity_id": "x"}, true},
		{"another toggled", light, "toggle", map[string]any{"entity_id": "y"}, false},
		{"a color", light, "turn_on", map[string]any{"entity_id": "x", "hs_color": []float64{1, 2}}, false},
		{"another brightness", light, "turn_on", map[string]any{"entity_id": "x", "brightness_pct": 5}, true},
		{"slid off, tapped on", levelAsk{"light", "turn_off", nil}, "turn_on", map[string]any{"entity_id": "x"}, true},
		{"paused", levelAsk{"media_player", "volume_set", nil}, "media_play_pause", map[string]any{"entity_id": "x"}, false},
		{"a volume from its sheet", levelAsk{"media_player", "volume_set", nil}, "volume_set", map[string]any{"entity_id": "x"}, true},
		{"a cover closed", levelAsk{"cover", "set_cover_position", nil}, "close_cover", map[string]any{"entity_id": "x"}, true},
	} {
		s := &session{levels: map[string]*levelAsk{"x": &c.waiting}}
		s.dropLevel(c.service, c.data)
		if got := s.levels["x"] == nil; got != c.dropped {
			t.Errorf("%s: dropped %v, want %v", c.name, got, c.dropped)
		}
	}
}
