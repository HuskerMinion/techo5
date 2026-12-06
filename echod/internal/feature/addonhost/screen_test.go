package addonhost

import (
	"context"
	"io/fs"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/addons"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/buttons"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// display is a display that records what it was told.
type display struct {
	mu    sync.Mutex
	calls []string
}

func (d *display) note(s string)         { d.mu.Lock(); d.calls = append(d.calls, s); d.mu.Unlock() }
func (d *display) PageChanged(id string) { d.note("page " + id) }
func (d *display) CardChanged(id string) { d.note("card " + id) }
func (d *display) Open(id string)        { d.note("open " + id) }
func (d *display) Hold(id string)        { d.note("hold " + id) }
func (d *display) Release(id string)     { d.note("release " + id) }
func (d *display) Close(id string)       { d.note("close " + id) }
func (d *display) Dropped(id string)     { d.note("dropped " + id) }
func (d *display) has(s string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, c := range d.calls {
		if c == s {
			return true
		}
	}
	return false
}

func screenHost(t *testing.T) (*hostRig, *display, *addonapi.Client) {
	t.Helper()
	skipWithoutAddons(t)
	r := newHostRig(t)
	r.g.Man.Capabilities = append(r.g.Man.Capabilities, addonapi.CapScreen, addonapi.CapScreenHold)
	r.g.Agreed.Capabilities = append(r.g.Agreed.Capabilities, addonapi.CapScreen, addonapi.CapScreenHold)
	d := &display{}
	r.h.SetScreen(d)
	path, err := r.h.Open(r.g)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := addonapi.Dial(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return r, d, c
}

func sctx(t *testing.T) context.Context {
	c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return c
}

var stepPage = addonapi.Column(addonapi.Title("Stir the onions"), addonapi.Button("next", "Next", "mdi:arrow-right"))

// On a device with a screen, an add-on granted it has a tile and a page the display reads; on a Dot,
// the screen's ops are refused, whatever the display tried to give.
func TestAddonScreen(t *testing.T) {
	r, d, c := screenHost(t)
	err := c.SetScene(sctx(t), addonapi.OnPage, stepPage)
	if !hasScreen() {
		if addonapi.CodeOf(err) != addonapi.CodeUnavailable {
			t.Fatalf("a scene on a %s: %v", addons.Family(), err)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	if tiles := r.h.ScreenTiles(); len(tiles) != 1 || tiles[0] != (ScreenTile{ID: "meals", Name: "Meals"}) {
		t.Errorf("tiles %+v", tiles)
	}
	// The icon is the catalog entry's (the supervisor's icons), and none is its initials.
	r.h.icons = func() map[string]string { return map[string]string{"meals": "mdi:chef-hat"} }
	if tiles := r.h.ScreenTiles(); len(tiles) != 1 || tiles[0].Icon != "mdi:chef-hat" {
		t.Errorf("tiles with an icon %+v", tiles)
	}
	// "drawer": false is the supervisor's word from addon.json; screen.full is in the grant (not given
	// here, so the page has its name bar).
	r.h.noDrawer = func() map[string]bool { return map[string]bool{"meals": true} }
	if tiles := r.h.ScreenTiles(); len(tiles) != 1 || !tiles[0].NoDrawer || tiles[0].Full {
		t.Errorf("tiles out of the drawer %+v", tiles)
	}
	r.h.noDrawer = func() map[string]bool { return nil }
	// The catalog's name is drawn with nothing in it that hides or reorders words.
	names := r.h.names
	r.h.names = func() map[string]string { return map[string]string{"meals": "Me\u202eals\u200b"} }
	if tiles := r.h.ScreenTiles(); len(tiles) != 1 || tiles[0].Name != "Meals" {
		t.Errorf("a name with hidden characters is drawn as %q", tiles[0].Name)
	}
	r.h.names = names
	eventuallyTrue(t, "the display to be told", func() bool { return d.has("page meals") })
	if sc, ok := r.h.Scene("meals", addonapi.OnPage); !ok || sc.Root.Children[0].Text != "Stir the onions" {
		t.Errorf("the page %+v", sc)
	}
	ev := c.WatchScreen()
	r.h.Shown("meals", addonapi.OnPage, true)
	<-ev
	sc, _ := r.h.Scene("meals", addonapi.OnPage)
	if !r.h.Touch("meals", addonapi.OnPage, "next", sc.Rev) {
		t.Fatal("a tap on Next")
	}
	if e := <-ev; e.Touch.ID != "next" {
		t.Errorf("touch %+v", e)
	}
}

// A removed add-on's page and card go with it, and nothing of them was written in its folder.
func TestAddonScreenGoesOnRemoval(t *testing.T) {
	r, d, c := screenHost(t)
	if !hasScreen() {
		t.Skip("no screen on a " + addons.Family())
	}
	if err := c.SetScene(sctx(t), addonapi.OnCard, addonapi.Text("Stir")); err != nil {
		t.Fatal(err)
	}
	r.h.Removed("meals")
	if _, ok := r.h.Scene("meals", addonapi.OnCard); ok || len(r.h.ScreenTiles()) != 0 {
		t.Error("the card outlived the add-on")
	}
	eventuallyTrue(t, "the display to be told", func() bool { return d.has("card meals") })
	_ = filepath.WalkDir(r.root, func(p string, e fs.DirEntry, err error) error {
		if err == nil && !e.IsDir() {
			t.Errorf("%s was written", p)
		}
		return nil
	})
}

// Holding Volume Up and Volume Down together for 5 seconds ends an add-on's hold on the screen and puts
// its page away, whereas holding a single volume key or releasing before 5 seconds leaves the hold up.
func TestBothVolumeButtonsEndAScreenHold(t *testing.T) {
	r, d, c := screenHost(t)
	if !hasScreen() {
		t.Skip("no screen on a " + addons.Family())
	}
	if err := c.SetScene(sctx(t), addonapi.OnPage, addonapi.Text("Locked")); err != nil {
		t.Fatal(err)
	}
	go func() {
		ev := <-c.Events()
		var cmd addonapi.CommandEvent
		_ = ev.Decode(&cmd)
		_ = c.ReplyCommand(context.Background(), cmd.Call, true, "")
	}()
	if _, err := r.h.Command("meals", "next", ""); err != nil {
		t.Fatal(err)
	}
	if err := c.HoldScreen(sctx(t)); err != nil {
		t.Fatal(err)
	}
	if r.h.Holding() != "meals" || !d.has("hold meals") {
		t.Fatalf("holding=%q calls=%v", r.h.Holding(), d.calls)
	}

	origPressed, origNow, origChime := volumePressed, buttonNow, buttonChime
	t.Cleanup(func() { volumePressed, buttonNow, buttonChime = origPressed, origNow, origChime })
	down := map[buttons.Name]time.Time{}
	now := time.Now()
	chimed := 0
	volumePressed = func(n buttons.Name) (bool, time.Time) { at, ok := down[n]; return ok, at }
	buttonNow = func() time.Time { return now }
	buttonChime = func() { chimed++ }

	// Single volume key held for 10 seconds: does not end the hold.
	down[buttons.VolumeUp] = now.Add(-10 * time.Second)
	r.h.buttonEvent(buttons.Event{Name: buttons.VolumeUp, Kind: buttons.Repeat})
	if r.h.Holding() != "meals" {
		t.Fatal("single volume button ended the hold")
	}

	// Second volume key down for 4.9 seconds: not yet.
	down[buttons.VolumeDown] = now.Add(-4900 * time.Millisecond)
	r.h.buttonEvent(buttons.Event{Name: buttons.VolumeDown, Kind: buttons.Repeat})
	if r.h.Holding() != "meals" {
		t.Fatal("ended before 5 seconds")
	}

	// At 5 seconds: ends the hold, closes the page, chimes once.
	down[buttons.VolumeDown] = now.Add(-5 * time.Second)
	r.h.buttonEvent(buttons.Event{Name: buttons.VolumeDown, Kind: buttons.Repeat})
	if r.h.Holding() != "" || !d.has("close meals") || chimed != 1 {
		t.Fatalf("after 5s: holding=%q calls=%v chimed=%d", r.h.Holding(), d.calls, chimed)
	}
}

// The Skylight Calendar 15 has no volume buttons in TECHO5's device tree, so screen.hold is stripped from
// the grant and refused even if an add-on's manifest and record list it.
// A Skylight whose kernel reports no volume keys is refused screen.hold; one that reports them is granted it.
func TestSkylightRefusesScreenHold(t *testing.T) {
	skipWithoutAddons(t)
	if !hasScreen() {
		t.Skip("no screen on a " + addons.Family())
	}
	was, wasKeys := isSkylight, volumeKeys
	isSkylight, volumeKeys = func() bool { return true }, func() bool { return false }
	t.Cleanup(func() { isSkylight, volumeKeys = was, wasKeys })
	volumeKeys = func() bool { return true }
	if !canHoldScreen() {
		t.Error("a Skylight with volume keys cannot hold the screen")
	}
	volumeKeys = func() bool { return false }

	r, _, c := screenHost(t)
	for _, cap := range c.Welcome().Capabilities {
		if cap == addonapi.CapScreenHold {
			t.Fatalf("Skylight welcome granted %s: %v", addonapi.CapScreenHold, c.Welcome().Capabilities)
		}
	}
	if err := c.SetScene(sctx(t), addonapi.OnPage, addonapi.Text("Page")); err != nil {
		t.Fatal(err)
	}
	go func() {
		ev := <-c.Events()
		var cmd addonapi.CommandEvent
		_ = ev.Decode(&cmd)
		_ = c.ReplyCommand(context.Background(), cmd.Call, true, "")
	}()
	if _, err := r.h.Command("meals", "next", ""); err != nil {
		t.Fatal(err)
	}
	if err := c.HoldScreen(sctx(t)); addonapi.CodeOf(err) != addonapi.CodeDenied {
		t.Fatalf("HoldScreen on Skylight: %v, want denied", err)
	}
	if r.h.Holding() != "" {
		t.Fatalf("Holding() = %q on Skylight", r.h.Holding())
	}
}
