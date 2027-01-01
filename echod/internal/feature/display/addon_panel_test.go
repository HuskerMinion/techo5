//go:build !dot

package display

import (
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/notify"
	"github.com/HuskerMinion/techo5/echod/internal/feature/portal"
	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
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

	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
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

	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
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

func TestPanelVideoSuspendedTouchAndPreemption(t *testing.T) {
	h := &panelTestHost{owner: "browser"}
	oldHost, oldChime, oldYield, oldRevoke, oldReclaim := addonHost, panelExitChime, panelYield, panelRevoke, panelReclaim
	oldSuspend, oldResume, oldVideoTap, oldStreamActive := panelSuspendForVideo, panelResumeFromVideo, panelVideoTap, panelStreamActive
	oldControls := panelStreamControls
	t.Cleanup(func() {
		addonHost, panelExitChime, panelYield, panelRevoke, panelReclaim = oldHost, oldChime, oldYield, oldRevoke, oldReclaim
		panelSuspendForVideo, panelResumeFromVideo, panelVideoTap, panelStreamActive = oldSuspend, oldResume, oldVideoTap, oldStreamActive
		panelStreamControls = oldControls
	})
	panelStreamControls = func() bool { return false }
	addonHost = func() screenHost { return h }
	chimed := 0
	panelExitChime = func() { chimed++ }
	panelYield = func(*screen.Device, uint32) (screen.PanelInfo, error) {
		return screen.PanelInfo{Kind: addonapi.PanelDRM, Device: "/dev/dri/card0", Width: 480, Height: 960, Rotation: 270}, nil
	}
	panelRevoke = func(*screen.Device) {}
	panelReclaim = func(*screen.Device) {}
	suspended, resumed := 0, 0
	panelSuspendForVideo = func(*screen.Device) error { suspended++; return nil }
	panelResumeFromVideo = func(*screen.Device) { resumed++ }
	panelVideoTap = func(sh screenHost, id string) { sh.VideoStreamTap(id) }
	streamUp := false
	panelStreamActive = func() bool { return streamUp }

	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	d := &Display{on: true, poke: make(chan struct{}, 1), light: &esphome.Light{}}
	h.d = d
	if _, err := d.takePanel("browser", 30002); err != nil {
		t.Fatalf("takePanel: %v", err)
	}

	// Suspend panel for hardware video: before PlayStream starts (streamUp == false), panelFrame
	// MUST stay true so Display.frame does not flash the clock or trigger night-dark.
	if err := d.suspendPanelForVideo("browser", nil); err != nil {
		t.Fatalf("suspendPanelForVideo: %v", err)
	}
	if suspended != 1 || !d.panelVideoSuspended() || !d.panelActive() {
		t.Fatalf("after suspend: suspended=%d videoSuspended=%v panelActive=%v", suspended, d.panelVideoSuspended(), d.panelActive())
	}
	if !d.panelFrame(time.Now(), "idle", false) {
		t.Fatal("panelFrame returned false before video.stream was active (would flash clock/night-dark)")
	}
	// Once PlayStream makes the stream active, panelFrame returns false so the video page draws.
	streamUp = true
	if d.panelFrame(time.Now(), "idle", false) {
		t.Fatal("panelFrame returned true while suspended for active video stream; video would be covered")
	}

	// Tap on the video calls VideoStreamTap and does NOT forward touches to the suspended compositor.
	d.panelContact(touch.Contact{Phase: touch.ContactDown, X: 300, Y: 240})
	d.panelContact(touch.Contact{Phase: touch.ContactUp, X: 304, Y: 242})
	if !slices.Equal(h.calls, []string{"video-stream-tap browser"}) {
		t.Fatalf("tap during video calls = %v, want [video-stream-tap browser]", h.calls)
	}

	// When the add-on takes the device's controls (video.State.Controls), a tap is the video page's
	// (it brings up the controls over the picture): the stream is not ended.
	h.calls = nil
	panelStreamControls = func() bool { return true }
	d.panelContact(touch.Contact{Phase: touch.ContactDown, X: 300, Y: 240})
	d.panelContact(touch.Contact{Phase: touch.ContactUp, X: 304, Y: 242})
	if len(h.calls) != 0 {
		t.Fatalf("tap with controls made calls %v, want none", h.calls)
	}
	panelStreamControls = func() bool { return false }

	// Resume from video restores normal panelFrame (true) and normal touch forwarding.
	h.calls = nil
	d.resumePanelFromVideo("browser", nil)
	if resumed != 1 || d.panelVideoSuspended() {
		t.Fatalf("after resume: resumed=%d videoSuspended=%v", resumed, d.panelVideoSuspended())
	}
	if !d.handBack.Load() {
		t.Fatal("the panel went back to the add-on without the kept video frame marked to go")
	}
	if !d.panelFrame(time.Now(), "idle", false) {
		t.Fatal("panelFrame should return true once resumed from video")
	}

	// Suspend again: top-edge swipe down still exits the entire panel lease.
	if err := d.suspendPanelForVideo("browser", nil); err != nil {
		t.Fatalf("second suspendPanelForVideo: %v", err)
	}
	d.panelContact(touch.Contact{Phase: touch.ContactDown, X: 400, Y: 10})
	d.panelContact(touch.Contact{Phase: touch.ContactMove, X: 402, Y: 95})
	d.panelContact(touch.Contact{Phase: touch.ContactUp, X: 402, Y: 95})
	d.fingerDown(false)
	if h.PanelOwner() != "" || chimed != 1 || d.panelVideoSuspended() {
		t.Fatalf("top-edge swipe during video: owner=%q chimed=%d videoSuspended=%v", h.PanelOwner(), chimed, d.panelVideoSuspended())
	}
	if !slices.Equal(h.calls, []string{"release-panel browser gesture"}) {
		t.Fatalf("swipe during video calls = %v", h.calls)
	}

	// Suspend again: voice preemption still reclaims the panel lease cleanly.
	h.calls = nil
	h.owner = "browser"
	if _, err := d.takePanel("browser", 30002); err != nil {
		t.Fatalf("second takePanel: %v", err)
	}
	if err := d.suspendPanelForVideo("browser", nil); err != nil {
		t.Fatalf("third suspendPanelForVideo: %v", err)
	}
	if d.panelFrame(time.Now(), "listening", false) {
		t.Fatal("voice turn must preempt suspended-for-video panelFrame")
	}
	if h.PanelOwner() != "" || d.panelVideoSuspended() || !slices.Equal(h.calls, []string{"release-panel browser voice"}) {
		t.Fatalf("voice preemption during video: owner=%q videoSuspended=%v calls=%v", h.PanelOwner(), d.panelVideoSuspended(), h.calls)
	}
}

func TestPanelResumeOrderNightGuardAndAllowCheck(t *testing.T) {
	h := &panelTestHost{owner: "browser"}
	oldHost, oldYield, oldRevoke, oldReclaim := addonHost, panelYield, panelRevoke, panelReclaim
	oldSuspend, oldResume := panelSuspendForVideo, panelResumeFromVideo
	t.Cleanup(func() {
		addonHost, panelYield, panelRevoke, panelReclaim = oldHost, oldYield, oldRevoke, oldReclaim
		panelSuspendForVideo, panelResumeFromVideo = oldSuspend, oldResume
	})
	addonHost = func() screenHost { return h }
	panelYield = func(*screen.Device, uint32) (screen.PanelInfo, error) {
		return screen.PanelInfo{Kind: addonapi.PanelDRM, Device: "/dev/dri/card0", Width: 480, Height: 960, Rotation: 270}, nil
	}
	panelRevoke = func(*screen.Device) {}
	panelReclaim = func(*screen.Device) {}
	suspended, resumed := 0, 0
	var videoSuspendedDuringResume, wokeBeforeResume bool
	panelSuspendForVideo = func(*screen.Device) error { suspended++; return nil }

	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	hr := time.Now().Hour()
	if err := config.Set().Screen().Night(fmt.Sprintf("%d-%d", (hr+23)%24, (hr+2)%24)); err != nil {
		t.Fatalf("set night hours: %v", err)
	}
	d := &Display{
		on:    true,
		poke:  make(chan struct{}, 1),
		light: &esphome.Light{},
	}
	h.d = d
	panelResumeFromVideo = func(*screen.Device) {
		resumed++
		// resumePanelFromVideo must keep videoSuspended true and hold panel.mu until
		// dev.ResumeFromVideo finishes releasing techo5-gpu.
		videoSuspendedDuringResume = d.addon.panel.videoSuspended
		select {
		case <-d.poke:
			wokeBeforeResume = true
		default:
		}
	}

	if _, err := d.takePanel("browser", 30002); err != nil {
		t.Fatalf("takePanel: %v", err)
	}

	// Refused allow() must not suspend the panel or touch hardware.
	if err := d.suspendPanelForVideo("browser", func() bool { return false }); err == nil {
		t.Fatal("suspendPanelForVideo succeeded despite allow() returning false")
	}
	if suspended != 0 || d.panelVideoSuspended() {
		t.Fatalf("refused suspend mutated state: suspended=%d videoSuspended=%v", suspended, d.panelVideoSuspended())
	}

	if err := d.suspendPanelForVideo("browser", func() bool { return true }); err != nil {
		t.Fatalf("suspendPanelForVideo: %v", err)
	}
	if !d.panelVideoSuspendedFor("browser") || d.panelVideoSuspendedFor("other") {
		t.Fatalf("panelVideoSuspendedFor mismatch: browser=%v other=%v", d.panelVideoSuspendedFor("browser"), d.panelVideoSuspendedFor("other"))
	}

	// Refused allow() on resume must leave the current lease suspended.
	d.resumePanelFromVideo("browser", func() bool { return false })
	if resumed != 0 || !d.panelVideoSuspended() {
		t.Fatalf("refused resume mutated state: resumed=%d videoSuspended=%v", resumed, d.panelVideoSuspended())
	}

	// Drain any earlier poke before testing resume order.
	select {
	case <-d.poke:
	default:
	}
	d.resumePanelFromVideo("browser", func() bool { return true })
	if resumed != 1 || !videoSuspendedDuringResume || !wokeBeforeResume || d.panelVideoSuspended() {
		t.Fatalf("resume order: resumed=%d suspendedDuring=%v wokeBefore=%v suspendedAfter=%v",
			resumed, videoSuspendedDuringResume, wokeBeforeResume, d.panelVideoSuspended())
	}

	// Even after videoSuspended is false (stream ended on EOF/error at night with no recent touch),
	// d.night must NOT turn the screen off or drop to night light while the add-on owns the panel.
	d.mu.Lock()
	d.touchedAt = time.Now().Add(-time.Hour)
	d.viewAt = time.Now().Add(-time.Hour)
	d.mu.Unlock()
	if d.night(time.Now(), true, voice.State{Phase: "idle"}) {
		t.Fatal("d.night altered screen state while add-on still owned the panel")
	}
	d.mu.Lock()
	on, dark, glow := d.on, d.nightDark, d.nightGlow
	d.mu.Unlock()
	if !on || dark || glow {
		t.Fatalf("after d.night during panel lease: on=%v dark=%v glow=%v, want true/false/false", on, dark, glow)
	}
}

func TestPanelSwipeExitAllowsDrawAndWakesOnLift(t *testing.T) {
	h := &panelTestHost{owner: "browser"}
	oldHost, oldChime, oldYield, oldRevoke, oldReclaim := addonHost, panelExitChime, panelYield, panelRevoke, panelReclaim
	oldSuspend, oldResume := panelSuspendForVideo, panelResumeFromVideo
	t.Cleanup(func() {
		addonHost, panelExitChime, panelYield, panelRevoke, panelReclaim = oldHost, oldChime, oldYield, oldRevoke, oldReclaim
		panelSuspendForVideo, panelResumeFromVideo = oldSuspend, oldResume
	})
	addonHost = func() screenHost { return h }
	panelExitChime = func() {}
	panelYield = func(*screen.Device, uint32) (screen.PanelInfo, error) {
		return screen.PanelInfo{Kind: addonapi.PanelDRM, Device: "/dev/dri/card0", Width: 480, Height: 960, Rotation: 270}, nil
	}
	panelRevoke = func(*screen.Device) {}
	panelReclaim = func(*screen.Device) {}
	panelSuspendForVideo = func(*screen.Device) error { return nil }
	panelResumeFromVideo = func(*screen.Device) {}

	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	d := &Display{on: true, poke: make(chan struct{}, 1), light: &esphome.Light{}}
	h.d = d

	drainPoke := func() bool {
		select {
		case <-d.poke:
			return true
		default:
			return false
		}
	}

	// Mid-handoff states count as panelOwned even before d.addon.panel.owner is populated.
	h.owner = ""
	h.taking = "browser"
	if !d.panelOwned() || !d.panelActive() {
		t.Fatalf("during PanelTaking: panelOwned=%v panelActive=%v, want true/true", d.panelOwned(), d.panelActive())
	}
	h.taking = ""
	h.releasing = true
	if !d.panelOwned() || !d.panelActive() {
		t.Fatalf("during PanelReleasing: panelOwned=%v panelActive=%v, want true/true", d.panelOwned(), d.panelActive())
	}
	h.releasing = false
	if d.panelOwned() || d.panelActive() {
		t.Fatalf("idle: panelOwned=%v panelActive=%v, want false/false", d.panelOwned(), d.panelActive())
	}

	// Normal panel lease: lifting a non-swallowed touch does not spuriously wake the display loop.
	h.owner = "browser"
	if _, err := d.takePanel("browser", 30002); err != nil {
		t.Fatalf("takePanel: %v", err)
	}
	if !d.panelOwned() || !d.panelActive() {
		t.Fatalf("after takePanel: panelOwned=%v panelActive=%v, want true/true", d.panelOwned(), d.panelActive())
	}
	drainPoke()
	d.panelContact(touch.Contact{Phase: touch.ContactDown, X: 200, Y: 200})
	d.panelContact(touch.Contact{Phase: touch.ContactUp, X: 200, Y: 200})
	d.fingerDown(false)
	if drainPoke() {
		t.Fatal("normal panel touch lift spuriously woke the display loop")
	}

	// Top-edge swipe exit: releasePanel clears ownership right away so panelOwned() is false
	// (allowing Display.frame to paint the reclaimed screen immediately), while panelActive()
	// stays true until fingerDown(false) so Display.gesture does not pull down Settings.
	d.panelContact(touch.Contact{Phase: touch.ContactDown, X: 240, Y: 8})
	d.panelContact(touch.Contact{Phase: touch.ContactMove, X: 242, Y: 92})
	if d.panelOwned() {
		t.Fatal("panelOwned() stayed true while swallowing after top-edge swipe exit")
	}
	if !d.panelActive() {
		t.Fatal("panelActive() went false before finger lift after top-edge swipe exit")
	}
	if d.panelFrame(time.Now(), "idle", false) {
		t.Fatal("panelFrame() returned true after top-edge swipe exit")
	}
	if !drainPoke() {
		t.Fatal("releasePanel did not wake the display loop on top-edge swipe exit")
	}

	// Lifting the exiting finger ends swallowing and wakes the loop so panelActive() guards re-check.
	d.panelContact(touch.Contact{Phase: touch.ContactUp, X: 242, Y: 95})
	d.fingerDown(false)
	if d.panelActive() || d.panelOwned() {
		t.Fatalf("after fingerDown(false): panelActive=%v panelOwned=%v, want false/false", d.panelActive(), d.panelOwned())
	}
	if !drainPoke() {
		t.Fatal("fingerDown(false) did not wake the display loop when swallowing ended")
	}

	// Same check for top-edge swipe exit during a suspended-for-video panel lease.
	h.owner = "browser"
	if _, err := d.takePanel("browser", 30002); err != nil {
		t.Fatalf("second takePanel: %v", err)
	}
	if err := d.suspendPanelForVideo("browser", nil); err != nil {
		t.Fatalf("suspendPanelForVideo: %v", err)
	}
	drainPoke()
	d.panelContact(touch.Contact{Phase: touch.ContactDown, X: 240, Y: 10})
	d.panelContact(touch.Contact{Phase: touch.ContactMove, X: 241, Y: 96})
	if d.panelOwned() {
		t.Fatal("panelOwned() stayed true after top-edge swipe exit during video stream")
	}
	if !d.panelActive() {
		t.Fatal("panelActive() went false before finger lift during video stream exit")
	}
	drainPoke()
	d.panelContact(touch.Contact{Phase: touch.ContactUp, X: 241, Y: 98})
	d.fingerDown(false)
	if d.panelActive() || !drainPoke() {
		t.Fatalf("video exit lift: panelActive=%v, expected false and loop wake", d.panelActive())
	}

	// ContactCancel ending swallowing also clears panelActive() and wakes the loop.
	h.owner = "browser"
	if _, err := d.takePanel("browser", 30002); err != nil {
		t.Fatalf("third takePanel: %v", err)
	}
	d.panelContact(touch.Contact{Phase: touch.ContactDown, X: 240, Y: 8})
	d.panelContact(touch.Contact{Phase: touch.ContactMove, X: 240, Y: 95})
	drainPoke()
	d.panelContact(touch.Contact{Phase: touch.ContactCancel, X: 240, Y: 95})
	if d.panelActive() {
		t.Fatal("panelActive() stayed true after ContactCancel cleared swallowing")
	}
	if !drainPoke() {
		t.Fatal("ContactCancel did not wake the display loop when swallowing ended")
	}
}
