//go:build !dot

package dashboard

import (
	"context"
	"errors"
	"slices"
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
