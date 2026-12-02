//go:build !dot

package display

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/notify"
	"github.com/HuskerMinion/techo5/echod/internal/feature/portal"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/screen"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/touch"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

type panelTestHost struct {
	fakeHost
	owner     string
	taking    string
	releasing bool
	d         *Display
}

func (h *panelTestHost) PanelOwner() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.owner
}

func (h *panelTestHost) PanelTaking() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.taking
}

func (h *panelTestHost) PanelReleasing() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.releasing
}

func (h *panelTestHost) ReleasePanel(id, reason string) string {
	h.mu.Lock()
	if h.owner == "" && h.taking != "" && (id == "" || h.taking == id) {
		was := h.taking
		h.taking = ""
		h.mu.Unlock()
		h.note("release-panel " + was + " " + reason)
		return was
	}
	if h.owner == "" || (id != "" && h.owner != id) {
		h.mu.Unlock()
		return ""
	}
	was := h.owner
	h.owner = ""
	d := h.d
	h.mu.Unlock()
	h.note("release-panel " + was + " " + reason)
	if d != nil {
		d.releasePanel(was)
	}
	return was
}

func TestPanelTouchesTopSwipeExitAndPreemption(t *testing.T) {
	h := &panelTestHost{owner: "browser"}
	oldHost, oldNotify, oldDoorbell, oldPortal, oldChime, oldYield, oldRevoke, oldReclaim := addonHost, panelNotifyCard, panelDoorbellUp, portalState, panelExitChime, panelYield, panelRevoke, panelReclaim
	t.Cleanup(func() {
		addonHost, panelNotifyCard, panelDoorbellUp, portalState, panelExitChime, panelYield, panelRevoke, panelReclaim = oldHost, oldNotify, oldDoorbell, oldPortal, oldChime, oldYield, oldRevoke, oldReclaim
	})
	addonHost = func() screenHost { return h }
	var curCard notify.Notification
	var cardUp bool
	panelNotifyCard = func() (notify.Notification, bool) { return curCard, cardUp }
	doorbellUp := false
	panelDoorbellUp = func(time.Time) bool { return doorbellUp }
	portalState = func() portal.State { return portal.State{} }
	chimed := 0
	panelExitChime = func() { chimed++ }
	revoked, reclaimed := 0, 0
	panelYield = func(*screen.Device, uint32) (screen.PanelInfo, error) {
		return screen.PanelInfo{Kind: addonapi.PanelDRM, Device: "/dev/dri/card0", Width: 800, Height: 1280, Rotation: 270}, nil
	}
	panelRevoke = func(*screen.Device) { revoked++ }
	panelReclaim = func(*screen.Device) { reclaimed++ }

	config.Use(filepath.Join(t.TempDir(), "state.json"))
	d := &Display{on: true, idleDimmed: true, poke: make(chan struct{}, 1), light: &esphome.Light{}}
	h.d = d
	lease, err := d.takePanel("browser", 30002)
	if err != nil || lease.Kind != addonapi.PanelDRM {
		t.Fatalf("takePanel = %+v, %v", lease, err)
	}
	d.mu.Lock()
	stillDimmed := d.idleDimmed
	d.mu.Unlock()
	// Show clears idleDimmed in addonClearIdleDim; Spot's idleDimmed is unused (no-op).
	_ = stillDimmed

	// Normal touch below the top bezel forwards down, move, up immediately.
	d.panelContact(touch.Contact{Phase: touch.ContactDown, X: 200, Y: 150})
	d.panelContact(touch.Contact{Phase: touch.ContactMove, X: 220, Y: 160})
	d.panelContact(touch.Contact{Phase: touch.ContactUp, X: 220, Y: 160})
	d.fingerDown(false)

	// Quick tap inside the top bezel still flushes down + up to the add-on.
	d.panelContact(touch.Contact{Phase: touch.ContactDown, X: 100, Y: 10})
	d.panelContact(touch.Contact{Phase: touch.ContactUp, X: 102, Y: 12})
	d.fingerDown(false)

	// Swipe down from the top bezel (>= 72 px) exits the panel with reason "gesture" and keeps
	// panelActive() true until fingerDown(false) so Display.gesture does not pull down Settings.
	d.panelContact(touch.Contact{Phase: touch.ContactDown, X: 400, Y: 8})
	d.panelContact(touch.Contact{Phase: touch.ContactMove, X: 402, Y: 90})
	if !d.panelActive() {
		t.Fatal("panelActive() went false before finger lift after top-edge exit swipe")
	}
	d.panelContact(touch.Contact{Phase: touch.ContactUp, X: 402, Y: 95})
	if !d.panelActive() {
		t.Fatal("panelActive() went false before fingerDown(false)")
	}
	d.fingerDown(false)
	if d.panelActive() {
		t.Fatal("panelActive() stayed true after fingerDown(false)")
	}

	if h.PanelOwner() != "" || chimed != 1 || reclaimed != 1 {
		t.Fatalf("after top-edge swipe: owner=%q chimed=%d reclaimed=%d", h.PanelOwner(), chimed, reclaimed)
	}
	want := []string{
		"panel-touch browser down 200,150",
		"panel-touch browser move 220,160",
		"panel-touch browser up 220,160",
		"panel-touch browser down 100,10",
		"panel-touch browser move 102,12",
		"panel-touch browser up 102,12",
		"release-panel browser gesture",
	}
	if !slices.Equal(h.calls, want) {
		t.Fatalf("calls =\n%v\nwant:\n%v", h.calls, want)
	}

	// Dark screen (!d.on) while panel is owned swallows blind touches instead of forwarding them,
	// and wakes the screen on lift.
	h.calls = nil
	h.owner = "browser"
	d.addon.panel.owner = "browser"
	d.on = false
	d.panelContact(touch.Contact{Phase: touch.ContactDown, X: 250, Y: 250})
	d.panelContact(touch.Contact{Phase: touch.ContactMove, X: 255, Y: 255})
	d.panelContact(touch.Contact{Phase: touch.ContactUp, X: 255, Y: 255})
	d.fingerDown(false)
	if len(h.calls) != 0 {
		t.Fatalf("dark screen forwarded touches: %v", h.calls)
	}
	if !d.on {
		t.Fatal("touch lift on dark panel did not wake Display")
	}

	// Mid-handoff PanelTaking and PanelReleasing both prevent panelFrame from prematurely calling panelReclaim.
	reclaimed = 0
	h.owner = ""
	h.taking = "browser"
	d.addon.panel.owner = "browser"
	if !d.panelFrame(time.Now(), "idle", false) || reclaimed != 0 {
		t.Fatalf("panelFrame during PanelTaking reclaimed=%d", reclaimed)
	}
	h.taking = ""
	h.releasing = true
	if !d.panelFrame(time.Now(), "idle", false) || reclaimed != 0 {
		t.Fatalf("panelFrame during PanelReleasing reclaimed=%d", reclaimed)
	}
	h.releasing = false

	// Idle panelFrame does not continuously advance d.touchedAt (preserving CPU hotplug idle).
	h.owner = "browser"
	t0 := time.Now().Add(-time.Minute)
	d.touchedAt = t0
	if !d.panelFrame(time.Now(), "idle", false) {
		t.Fatal("idle panelFrame should leave panel active")
	}
	if !d.touchedAt.Equal(t0) {
		t.Fatalf("idle panelFrame mutated touchedAt from %v to %v", t0, d.touchedAt)
	}
	d.revokePanel("browser")
	if revoked != 1 {
		t.Fatalf("revokePanel count = %d, want 1", revoked)
	}

	// Voice turn, doorbell, and setup let-in notice all preempt an active panel frame.
	h.calls = nil
	h.owner = "browser"
	d.addon.panel.owner = "browser"
	if d.panelFrame(time.Now(), "listening", false) {
		t.Fatal("voice turn must preempt panelFrame")
	}
	if h.PanelOwner() != "" || !slices.Equal(h.calls, []string{"release-panel browser voice"}) {
		t.Fatalf("voice preemption: owner=%q calls=%v", h.PanelOwner(), h.calls)
	}

	h.calls = nil
	h.owner = "browser"
	d.addon.panel.owner = "browser"
	doorbellUp = true
	if d.panelFrame(time.Now(), "idle", false) {
		t.Fatal("doorbell press must preempt panelFrame")
	}
	doorbellUp = false
	if !slices.Equal(h.calls, []string{"release-panel browser preempted"}) {
		t.Fatalf("doorbell preemption calls=%v", h.calls)
	}

	h.calls = nil
	h.owner = "browser"
	d.addon.panel.owner = "browser"
	curCard, cardUp = notify.Notification{Own: true, Tag: notify.LetInTag}, true
	if d.panelFrame(time.Now(), "idle", false) {
		t.Fatal("setup let-in notice must preempt panelFrame")
	}
	if !slices.Equal(h.calls, []string{"release-panel browser preempted"}) {
		t.Fatalf("let-in preemption calls=%v", h.calls)
	}
}

func TestPanelMultiTouchHoldJumpAndTopEdgeExit(t *testing.T) {
	h := &panelTestHost{owner: "games"}
	oldHost, oldChime, oldYield, oldRevoke, oldReclaim := addonHost, panelExitChime, panelYield, panelRevoke, panelReclaim
	t.Cleanup(func() {
		addonHost, panelExitChime, panelYield, panelRevoke, panelReclaim = oldHost, oldChime, oldYield, oldRevoke, oldReclaim
	})
	addonHost = func() screenHost { return h }
	panelExitChime = func() {}
	panelYield = func(*screen.Device, uint32) (screen.PanelInfo, error) {
		return screen.PanelInfo{
			Kind:   addonapi.PanelDRM,
			Device: "/dev/dri/card0",
			Width:  800, Height: 1280, Rotation: 270,
			Inputs: []addonapi.PanelInput{{Path: "/dev/input/event7", Name: "8BitDo Pro 2", Kind: "gamepad"}},
		}, nil
	}
	panelRevoke = func(*screen.Device) {}
	panelReclaim = func(*screen.Device) {}

	config.Use(filepath.Join(t.TempDir(), "state.json"))
	d := &Display{on: true, poke: make(chan struct{}, 1), light: &esphome.Light{}}
	h.d = d
	lease, err := d.takePanel("games", 30003)
	if err != nil || len(lease.Inputs) != 1 || lease.Inputs[0].Path != "/dev/input/event7" {
		t.Fatalf("takePanel lease = %+v, %v", lease, err)
	}

	// Finger 0 holds D-pad Right while Finger 1 taps Jump, then Finger 1 swipes down from the top bezel to exit.
	d.panelContact(touch.Contact{ID: 0, Phase: touch.ContactDown, X: 140, Y: 360})
	d.panelContact(touch.Contact{ID: 1, Phase: touch.ContactDown, X: 780, Y: 360})
	d.panelContact(touch.Contact{ID: 1, Phase: touch.ContactUp, X: 780, Y: 360})
	d.panelContact(touch.Contact{ID: 1, Phase: touch.ContactDown, X: 480, Y: 8})
	d.panelContact(touch.Contact{ID: 1, Phase: touch.ContactMove, X: 482, Y: 92})
	if h.PanelOwner() != "" {
		t.Fatal("top-edge swipe on second finger did not end panel lease while first finger held D-pad")
	}
	// Remaining lifts from both fingers are swallowed until fingerDown(false).
	d.panelContact(touch.Contact{ID: 1, Phase: touch.ContactUp, X: 482, Y: 95})
	d.panelContact(touch.Contact{ID: 0, Phase: touch.ContactUp, X: 140, Y: 360})
	if !d.panelActive() {
		t.Fatal("panelActive() went false before fingerDown(false)")
	}
	d.fingerDown(false)
	if d.panelActive() {
		t.Fatal("panelActive() stayed true after fingerDown(false)")
	}

	want := []string{
		"panel-touch games down 140,360",
		"panel-touch games#1 down 780,360",
		"panel-touch games#1 up 780,360",
		"release-panel games gesture",
	}
	if !slices.Equal(h.calls, want) {
		t.Fatalf("multi-touch calls =\n%v\nwant:\n%v", h.calls, want)
	}
}
