package timer

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
)

// Stopping a timer Home Assistant holds, from the screen.
//
// A timer set by voice is Home Assistant's, and the device only shows what it is told of it. Since
// Home Assistant 2026.12 a satellite's voice timers live in a timer list entity of its own (timer_list,
// one per device, "Timers"), and the timer id the device is told is that list's id for the timer, so
// timer_list.cancel_timer with the two ends exactly that one, however many share a name or have none.
// Saying "cancel the timer" could not: two unnamed timers on one device are too many to choose from.
//
// It needs the Home Assistant token the owner gave the device (the drawn dashboards' own); without one,
// or with a Home Assistant older than 2026.12, which has no timer list for the device, the screen shows
// such a timer without Stop, as before.

// haList is this device's timer list entity in Home Assistant, as last looked up, and when.
var haList struct {
	mu      sync.Mutex
	entity  string
	looked  time.Time
	looking bool
}

// listLookAgain is how long a lookup stands: one that found nothing is tried again sooner, so a token
// given or a Home Assistant updated shows the button within minutes, and one that found the entity
// is checked now and then in case the device was added to Home Assistant again under another entry.
const (
	listLookAgainNone  = 5 * time.Minute
	listLookAgainFound = 6 * time.Hour
	listLookWait       = 5 * time.Second
)

// Hooks, as variables so a test stands in for Home Assistant and the hardware.
var (
	haReady    = func() bool { return hass.Get().Ready() }
	haRegistry = func(ctx context.Context) ([]hass.Device, []hass.RegistryEntity, error) {
		return hass.Get().Registries(ctx)
	}
	haCall      = func(domain, service string, data map[string]any) error { return hass.Get().Call(domain, service, data) }
	ownMAC      = func() (string, error) { return layout.FactoryMAC() }
	lookInFront = false // a test looks up in line rather than in the background
)

// HAStoppable is whether a timer Home Assistant holds can be stopped from this device now: it has a
// token and its timer list has been found. It never waits: a lookup due is started in the background,
// and until it answers the answer is the last one.
func HAStoppable() bool {
	if !haReady() {
		return false
	}
	haList.mu.Lock()
	entity, looked, looking := haList.entity, haList.looked, haList.looking
	again := listLookAgainNone
	if entity != "" {
		again = listLookAgainFound
	}
	due := !looking && (looked.IsZero() || time.Since(looked) > again)
	if due {
		haList.looking = true
	}
	haList.mu.Unlock()
	if due {
		if lookInFront {
			lookUpList()
		} else {
			safe.Go("timer: find this device's timer list", lookUpList)
		}
		haList.mu.Lock()
		entity = haList.entity
		haList.mu.Unlock()
	}
	return entity != ""
}

// lookUpList finds this device's timer list in Home Assistant's registries: the esphome timer_list entity
// of the device carrying this hardware's address. Every device entry with the address is a candidate,
// since a node added twice leaves a stale one behind (feature/home's speaker lookup found that).
func lookUpList() {
	entity := ""
	defer func() {
		haList.mu.Lock()
		haList.entity, haList.looked, haList.looking = entity, time.Now(), false
		haList.mu.Unlock()
	}()
	mac, err := ownMAC()
	if err != nil || mac == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), listLookWait)
	defer cancel()
	devices, entities, err := haRegistry(ctx)
	if err != nil {
		// Home Assistant restarting or slow: keep what was found before rather than hide Stop.
		slog.Debug("timer: asking Home Assistant for its registries", "err", err)
		haList.mu.Lock()
		entity = haList.entity
		haList.mu.Unlock()
		return
	}
	entity = listOf(devices, entities, mac)
	if entity != "" {
		slog.Info("timer: this device's timer list in Home Assistant", "entity", entity)
	}
}

// listOf is the timer list entity the device with this address provides, empty when there is none.
func listOf(devices []hass.Device, entities []hass.RegistryEntity, mac string) string {
	ours := map[string]bool{}
	for _, d := range devices {
		for _, c := range d.Connections {
			if len(c) == 2 && c[0] == "mac" && strings.EqualFold(c[1], mac) {
				ours[d.ID] = true
			}
		}
	}
	for _, e := range entities {
		if ours[e.DeviceID] && e.Platform == "esphome" && strings.HasPrefix(e.ID, "timer_list.") {
			return e.ID
		}
	}
	return ""
}

// StopHA asks Home Assistant to cancel one of the timers it holds for this device, by its id. The
// screen changes when Home Assistant says the timer was canceled, as it does for one canceled by
// voice. A refusal leaves the timer as it is; the lookup is made again soon, in case the list moved.
func StopHA(id string) bool {
	if id == "" || strings.HasPrefix(id, localPrefix) || !HAStoppable() {
		return false
	}
	haList.mu.Lock()
	entity := haList.entity
	haList.mu.Unlock()
	if err := haCall("timer_list", "cancel_timer", map[string]any{"entity_id": entity, "timer_id": id}); err != nil {
		// A timer that ended meanwhile is refused as unknown; Home Assistant's own word of its end is on
		// its way. Anything else may be a list that is no longer this device's.
		slog.Warn("timer: Home Assistant did not cancel the timer", "id", id, "entity", entity, "err", err)
		haList.mu.Lock()
		haList.looked = time.Time{}
		haList.mu.Unlock()
		return false
	}
	slog.Info("timer: canceled in Home Assistant from the screen", "id", id, "entity", entity)
	return true
}
