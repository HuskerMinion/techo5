package serve

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// standinGrant is everything with screen.standin and "stands_in": ["weather"].
func standinGrant(dir string) Grant {
	g := everything(dir)
	g.Caps = append(g.Caps, addonapi.CapScreenStandIn)
	g.StandsIn = []string{addonapi.StandInWeather}
	return g
}

// nextEventOf reads events from c until one named want, before the test deadline.
func nextEventOf(t *testing.T, c *addonapi.Client, want string) addonapi.Event {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case ev, ok := <-c.Events():
			if !ok {
				t.Fatalf("events closed waiting for %s", want)
			}
			if ev.Event == want {
				return ev
			}
		case <-deadline:
			t.Fatalf("waited too long for %s", want)
			return addonapi.Event{}
		}
	}
}

// page.show reaches only an add-on granted screen.standin that stands in for the page, connected; it
// carries the page, why, the radar and the weather entity, with day and place null for now.
func TestShowStandInTellsTheAddon(t *testing.T) {
	r := newRig(t, standinGrant)
	r.s.SetScreen(&sink{})
	if r.s.ShowStandIn("meals", addonapi.PageShow{Page: addonapi.StandInWeather, Why: addonapi.PageWhyQuestion}) {
		t.Fatal("page.show was said to be sent with no connection")
	}
	c := r.dial()
	if r.s.ShowStandIn("meals", addonapi.PageShow{Page: "calendar", Why: addonapi.PageWhyTap}) {
		t.Error("page.show was sent for a page the add-on does not stand in for")
	}
	if r.s.ShowStandIn("nobody", addonapi.PageShow{Page: addonapi.StandInWeather, Why: addonapi.PageWhyTap}) {
		t.Error("page.show was sent to an add-on that is not there")
	}
	want := addonapi.PageShow{Page: addonapi.StandInWeather, Why: addonapi.PageWhyQuestion, Radar: true, Entity: "weather.home"}
	if !r.s.ShowStandIn("meals", want) {
		t.Fatal("page.show not sent")
	}
	ev := nextEventOf(t, c, addonapi.EventPageShow)
	var raw map[string]any
	if err := json.Unmarshal(ev.Data, &raw); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"page", "why", "radar", "entity", "day", "place"} {
		if _, ok := raw[k]; !ok {
			t.Errorf("page.show has no %q: %s", k, ev.Data)
		}
	}
	if raw["day"] != nil || raw["place"] != nil {
		t.Errorf("day and place are null for now: %s", ev.Data)
	}
	var got addonapi.PageShow
	if err := json.Unmarshal(ev.Data, &got); err != nil {
		t.Fatal(err)
	}
	if got.Page != want.Page || got.Why != want.Why || !got.Radar || got.Entity != want.Entity {
		t.Errorf("page.show = %+v, want %+v", got, want)
	}

	r.s.HideStandIn("meals", addonapi.StandInWeather)
	ev = nextEventOf(t, c, addonapi.EventPageHide)
	var hide addonapi.PageHide
	if err := json.Unmarshal(ev.Data, &hide); err != nil || hide.Page != addonapi.StandInWeather {
		t.Errorf("page.hide = %s (%v)", ev.Data, err)
	}
}

// Without screen.standin, nothing is sent.
func TestShowStandInNeedsTheCapability(t *testing.T) {
	r := newRig(t, func(dir string) Grant {
		g := everything(dir)
		g.Caps = slices.DeleteFunc(slices.Clone(g.Caps), func(c string) bool { return c == addonapi.CapScreenStandIn })
		g.StandsIn = []string{addonapi.StandInWeather}
		return g
	})
	r.s.SetScreen(&sink{})
	r.dial()
	if r.s.ShowStandIn("meals", addonapi.PageShow{Page: addonapi.StandInWeather, Why: addonapi.PageWhyTap}) {
		t.Error("page.show was sent without screen.standin")
	}
}

// After page.show the add-on may screen.open its page within StandInOpenWindow, without a person's
// ask and without counting against its rate, once; past the window, or after page.hide, it is refused
// as any open nobody asked for.
func TestStandInOpensItsPage(t *testing.T) {
	r := newRig(t, standinGrant)
	r.freeze()
	k := &sink{}
	r.s.SetScreen(k)
	c := r.dial()
	if err := c.SetScene(ctx(t), addonapi.OnPage, page); err != nil {
		t.Fatal(err)
	}
	if err := c.OpenScreen(ctx(t)); code(err) != addonapi.CodeBusy {
		t.Fatalf("an open nobody asked for: %v", err)
	}
	show := addonapi.PageShow{Page: addonapi.StandInWeather, Why: addonapi.PageWhyQuestion}

	// Many page.shows in a row are each answered, past the open burst: the device asked each time.
	for i := range addonapi.ScreenOpenBurst + 2 {
		if !r.s.ShowStandIn("meals", show) {
			t.Fatal("page.show not sent")
		}
		r.advance(addonapi.StandInOpenWindow - time.Second)
		if err := c.OpenScreen(ctx(t)); err != nil {
			t.Fatalf("open %d for page.show: %v", i, err)
		}
		// Once per page.show.
		if err := c.OpenScreen(ctx(t)); code(err) != addonapi.CodeBusy {
			t.Fatalf("a second open on one page.show: %v", err)
		}
	}
	if n := k.count("open meals"); n != addonapi.ScreenOpenBurst+2 {
		t.Errorf("the display was asked to open %d times, want %d", n, addonapi.ScreenOpenBurst+2)
	}

	// Past the window.
	r.s.ShowStandIn("meals", show)
	r.advance(addonapi.StandInOpenWindow + time.Second)
	if err := c.OpenScreen(ctx(t)); code(err) != addonapi.CodeBusy {
		t.Errorf("an open past page.show's window: %v", err)
	}

	// After page.hide.
	r.s.ShowStandIn("meals", show)
	r.s.HideStandIn("meals", addonapi.StandInWeather)
	if err := c.OpenScreen(ctx(t)); code(err) != addonapi.CodeBusy {
		t.Errorf("an open after page.hide: %v", err)
	}
}
