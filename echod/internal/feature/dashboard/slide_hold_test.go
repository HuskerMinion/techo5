//go:build !dot

package dashboard

import (
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
)

func dimmed(brightness float64) hass.LiveEntity {
	return hass.LiveEntity{ID: "light.desk", State: "on", Attrs: map[string]any{
		"supported_color_modes": []any{"brightness"}, "brightness": brightness}}
}

// A slide's level stays asked for while Home Assistant reports the light where it was, or partway
// there as it fades, and is let go once the light says it has come to it, or the hold runs out.
func TestASlidesLevelWaitsForTheLightToComeToIt(t *testing.T) {
	asked := pending{at: time.Now(), kind: "brightness", level: 54, value: "54%", on: true}
	for _, c := range []struct {
		name    string
		e       hass.LiveEntity
		p       pending
		reached bool
	}{
		{"where it was", dimmed(51), asked, false},     // 20%
		{"partway, fading", dimmed(110), asked, false}, // 43%
		{"come to it", dimmed(137), asked, true},       // 53.7%
		{"a step over", dimmed(140), asked, true},      // 54.9%
		{"turned off by a slide to 0", hass.LiveEntity{ID: "light.desk", State: "off",
			Attrs: map[string]any{"supported_color_modes": []any{"brightness"}}},
			pending{at: time.Now(), kind: "brightness", level: 0}, true},
		{"never confirmed, the hold out", dimmed(51), pending{at: time.Now().Add(-levelHold - time.Second),
			kind: "brightness", level: 54}, true},
		{"a toggle, not a slide", dimmed(51), pending{at: time.Now(), flip: true}, true},
	} {
		if got := levelReached(c.p, c.e); got != c.reached {
			t.Errorf("%s: reached = %v, want %v", c.name, got, c.reached)
		}
	}
}

// While a slide's level waits, the tile's bar is at that level, not only its words; past the hold the
// bar is Home Assistant's again.
func TestATileShowsTheLevelItWasSlidTo(t *testing.T) {
	tile := func() Tile {
		return Tile{Entity: "light.desk", On: true, Value: "On · 20%",
			Adjust: &Adjust{Entity: "light.desk", Kind: "brightness", Value: 20, Min: 0, Max: 100, Step: 1}}
	}
	s := &session{pending: map[string]pending{
		"light.desk": {at: time.Now(), kind: "brightness", level: 54, value: "54%", on: true},
	}}
	got := tile()
	s.pendingOn(&got)
	if got.Adjust.Value != 54 || got.Value != "On · 54%" {
		t.Errorf("while waiting: bar %v, words %q; want 54 and On · 54%%", got.Adjust.Value, got.Value)
	}

	s.pending["light.desk"] = pending{at: time.Now().Add(-levelHold - time.Second), kind: "brightness", level: 54,
		value: "54%", on: true}
	got = tile()
	s.pendingOn(&got)
	if got.Adjust.Value != 20 || got.Value != "On · 20%" {
		t.Errorf("past the hold: bar %v, words %q; want Home Assistant's 20 and On · 20%%", got.Adjust.Value, got.Value)
	}
}
