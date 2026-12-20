//go:build !dot

package dashboard

import (
	"context"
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
