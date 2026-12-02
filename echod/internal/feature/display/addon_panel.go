//go:build !dot

package display

import (
	"log/slog"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/addonhost"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addons"
	"github.com/HuskerMinion/techo5/echod/internal/feature/doorbell"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/notify"
	"github.com/HuskerMinion/techo5/echod/internal/feature/portal"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/screen"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/touch"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// Direct panel handoff ("panel1"): an add-on takes the whole display (DRM master or framebuffer)
// while the daemon stops painting, keeps the backlight lit, forwards calibrated touches and maps a
// swipe down from the top bezel back to TECHO5, and reclaims the panel at once whenever a voice
// turn, a ring, a doorbell, a call, a PIN prompt, a setup let-in, a network sign-in or a critical
// notice needs the screen.

const (
	panelTopEdge   = 20
	panelSwipeExit = 72
	panelTapDrift  = 24
	panelEdgeHold  = 220 * time.Millisecond
)

var (
	panelNotifyCard = func() (notify.Notification, bool) { return notify.Get().Card() }
	panelDoorbellUp = func(now time.Time) bool {
		st := doorbell.Get().Status()
		if st.Camera == "" || st.LastPress.IsZero() || now.Sub(st.LastPress) >= time.Minute {
			return false
		}
		if now.Sub(st.LastPress) < 2*time.Second {
			return true
		}
		v, ok := home.Get().Camera()
		return ok && v.Entity == st.Camera
	}
	panelExitChime = func() { speaker.Sound().Chime(speaker.ButtonSound()) }
	panelYield     = func(dev *screen.Device, uid uint32) (screen.PanelInfo, error) {
		if dev == nil {
			return screen.PanelInfo{Kind: addonapi.PanelFBDev, Device: "/dev/fb0", Width: 960, Height: 480}, nil
		}
		return dev.Yield(uid)
	}
	panelRevoke = func(dev *screen.Device) {
		if dev != nil {
			dev.Revoke()
		}
	}
	panelReclaim = func(dev *screen.Device) {
		if dev != nil {
			dev.Reclaim()
		}
	}
)

type addonPanelUI struct {
	mu         sync.Mutex
	owner      string
	edgeActive bool
	swallowing bool
	wakingDark bool
	x0, y0     int
	lastX      int
	lastY      int
	edgeTimer  *time.Timer
}

func (d *Display) panelStart() {
	if !addons.Here {
		return
	}
	addonhost.Get().SetPanel(addonPanelSink{d})
}

type addonPanelSink struct{ d *Display }

func (k addonPanelSink) TakePanel(id string, uid uint32) (addonapi.PanelLease, error) {
	return k.d.takePanel(id, uid)
}

func (k addonPanelSink) RevokePanel(id string) {
	k.d.revokePanel(id)
}

func (k addonPanelSink) ReleasePanel(id string) {
	k.d.releasePanel(id)
}

func (d *Display) takePanel(id string, uid uint32) (addonapi.PanelLease, error) {
	now := time.Now()
	phase, boardBusy := d.panelBusyNow(now)
	if reason := panelPreemptReason(now, phase, boardBusy); reason != "" {
		return addonapi.PanelLease{}, addonapi.Errorf(addonapi.CodeBusy, "the screen is busy (%s)", reason)
	}
	closePIN()
	d.seekLifted()
	d.stepperStop()
	d.pressClear()
	d.mu.Lock()
	// Leaving the add-on's launcher page down means exiting the full-screen panel lands cleanly on
	// the clock rather than reopening the tile that launched it.
	if d.addon.page == id {
		d.addon.page = ""
	}
	glow := d.nightGlow
	dark := d.nightDark && !d.on
	off := !d.on && !dark
	d.touchedAt = now
	d.mu.Unlock()

	switch {
	case dark:
		d.addonLightNight()
	case glow:
		d.addonLiftNight()
	case off:
		d.apply(true, d.ceilingOrDefault(), false)
	}
	d.addonClearIdleDim(now)

	d.addon.panel.mu.Lock()
	info, err := panelYield(d.dev, uid)
	if err != nil {
		d.addon.panel.mu.Unlock()
		return addonapi.PanelLease{}, addonapi.Errorf(addonapi.CodeUnavailable, "%v", err)
	}
	d.addon.panel.owner = id
	d.addon.panel.swallowing = false
	d.addon.panel.wakingDark = false
	d.addon.panel.resetEdgeLocked()
	d.addon.panel.mu.Unlock()

	slog.Info("display: yielded panel to add-on", "addon", id, "kind", info.Kind, "device", info.Device)
	return addonapi.PanelLease{
		Kind:       info.Kind,
		Device:     info.Device,
		RenderNode: info.RenderNode,
		Connector:  info.Connector,
		Width:      info.Width,
		Height:     info.Height,
		Rotation:   info.Rotation,
	}, nil
}

func (d *Display) revokePanel(_ string) {
	d.addon.panel.mu.Lock()
	panelRevoke(d.dev)
	d.addon.panel.mu.Unlock()
}

func (d *Display) releasePanel(id string) {
	d.addon.panel.mu.Lock()
	if d.addon.panel.owner != "" && (id == "" || d.addon.panel.owner == id) {
		d.addon.panel.owner = ""
	}
	d.addon.panel.wakingDark = false
	d.addon.panel.resetEdgeLocked()
	panelReclaim(d.dev)
	d.addon.panel.mu.Unlock()

	d.mu.Lock()
	d.touchedAt = time.Now()
	d.mu.Unlock()
	d.wake()
}

func (p *addonPanelUI) resetEdgeLocked() {
	p.edgeActive = false
	if p.edgeTimer != nil {
		p.edgeTimer.Stop()
		p.edgeTimer = nil
	}
}

// panelFingerUp clears any post-exit touch swallow once the touchscreen's Down(false) arrives
// after ContactUp and all gesture hooks for that finger have fired.
func (d *Display) panelFingerUp() {
	d.addon.panel.mu.Lock()
	d.addon.panel.swallowing = false
	d.addon.panel.wakingDark = false
	d.addon.panel.mu.Unlock()
}

func (d *Display) panelActive() bool {
	d.addon.panel.mu.Lock()
	own, swallow := d.addon.panel.owner, d.addon.panel.swallowing
	d.addon.panel.mu.Unlock()
	if own != "" || swallow {
		return true
	}
	h := addonHost()
	return h != nil && (h.PanelOwner() != "" || h.PanelTaking() != "" || h.PanelReleasing())
}

func panelPreemptReason(now time.Time, voicePhase string, boardBusy bool) string {
	if voicePhase != "" && voicePhase != "idle" {
		return addonapi.PanelReasonVoice
	}
	st := portalState()
	if boardBusy || panelDoorbellUp(now) || asksAtDevice() || pinIsOpen() || st.Detected || st.Hotspot.Phase != portal.Off {
		return addonapi.PanelReasonPreempted
	}
	if n, up := panelNotifyCard(); up && keptOverHeld(n) {
		return addonapi.PanelReasonPreempted
	}
	return ""
}

// panelFrame checks an active panel lease at the start of a display frame: when something of the
// device's must take the screen, the panel is reclaimed so this very frame draws over it; otherwise
// true tells the display loop to leave the panel untouched.
func (d *Display) panelFrame(now time.Time, voicePhase string, boardBusy bool) bool {
	h := addonHost()
	owner, taking := "", ""
	if h != nil {
		owner = h.PanelOwner()
		if owner == "" {
			taking = h.PanelTaking()
		}
	}
	if owner == "" {
		if taking != "" {
			if reason := panelPreemptReason(now, voicePhase, boardBusy); reason != "" {
				slog.Info("display: canceling in-flight panel handoff", "addon", taking, "reason", reason)
				h.ReleasePanel(taking, reason)
			}
			return true
		}
		if h != nil && h.PanelReleasing() {
			return true
		}
		d.addon.panel.mu.Lock()
		was := d.addon.panel.owner
		if was != "" {
			d.addon.panel.owner = ""
			d.addon.panel.wakingDark = false
			d.addon.panel.resetEdgeLocked()
			panelReclaim(d.dev)
		}
		d.addon.panel.mu.Unlock()
		return false
	}
	if reason := panelPreemptReason(now, voicePhase, boardBusy); reason != "" {
		slog.Info("display: reclaiming panel from add-on", "addon", owner, "reason", reason)
		h.ReleasePanel(owner, reason)
		return false
	}
	return true
}

// panelContact routes calibrated touchscreen contacts while an add-on owns the panel, intercepting a
// downward swipe from the top bezel (y0 <= 20, dy >= 72) as an unbreakable exit back to TECHO5.
func (d *Display) panelContact(c touch.Contact) {
	p := &d.addon.panel
	p.mu.Lock()
	if p.swallowing {
		if c.Phase == touch.ContactUp && p.wakingDark {
			p.wakingDark = false
			p.mu.Unlock()
			d.apply(true, d.ceilingOrDefault(), true)
			return
		}
		if c.Phase == touch.ContactCancel {
			p.swallowing = false
			p.wakingDark = false
		}
		p.mu.Unlock()
		return
	}
	p.mu.Unlock()

	h := addonHost()
	if h == nil {
		return
	}
	owner := h.PanelOwner()
	if owner == "" {
		return
	}
	d.mu.Lock()
	on := d.on
	d.touchedAt = time.Now()
	d.mu.Unlock()

	p.mu.Lock()
	if !on {
		p.resetEdgeLocked()
		if c.Phase == touch.ContactDown {
			p.wakingDark = true
			p.swallowing = true
		} else if c.Phase == touch.ContactCancel {
			p.wakingDark = false
			p.swallowing = false
		}
		p.mu.Unlock()
		return
	}

	if c.Phase == touch.ContactDown && c.Y <= panelTopEdge {
		p.resetEdgeLocked()
		p.edgeActive = true
		p.x0, p.y0 = c.X, c.Y
		p.lastX, p.lastY = c.X, c.Y
		p.edgeTimer = time.AfterFunc(panelEdgeHold, func() {
			p.mu.Lock()
			if !p.edgeActive {
				p.mu.Unlock()
				return
			}
			x0, y0, lx, ly := p.x0, p.y0, p.lastX, p.lastY
			p.resetEdgeLocked()
			p.mu.Unlock()
			cur := h.PanelOwner()
			if cur == "" {
				return
			}
			h.PanelTouch(cur, addonapi.PanelTouchDown, x0, y0)
			if lx != x0 || ly != y0 {
				h.PanelTouch(cur, addonapi.PanelTouchMove, lx, ly)
			}
		})
		p.mu.Unlock()
		return
	}

	if p.edgeActive {
		p.lastX, p.lastY = c.X, c.Y
		dx, dy := c.X-p.x0, c.Y-p.y0
		switch c.Phase {
		case touch.ContactMove:
			if dy >= panelSwipeExit && dy > iabs(dx) {
				p.resetEdgeLocked()
				p.swallowing = true
				p.mu.Unlock()
				slog.Info("display: panel lease ended by top-edge swipe", "addon", owner)
				if h.ReleasePanel(owner, addonapi.PanelReasonGesture) != "" {
					panelExitChime()
				}
				return
			}
			if iabs(dx) > panelTapDrift || dy < -panelTapDrift {
				x0, y0 := p.x0, p.y0
				p.resetEdgeLocked()
				p.mu.Unlock()
				h.PanelTouch(owner, addonapi.PanelTouchDown, x0, y0)
				h.PanelTouch(owner, addonapi.PanelTouchMove, c.X, c.Y)
				return
			}
			p.mu.Unlock()
			return
		case touch.ContactUp:
			x0, y0 := p.x0, p.y0
			p.resetEdgeLocked()
			if dy >= panelSwipeExit && dy > iabs(dx) {
				p.swallowing = true
				p.mu.Unlock()
				slog.Info("display: panel lease ended by top-edge swipe", "addon", owner)
				if h.ReleasePanel(owner, addonapi.PanelReasonGesture) != "" {
					panelExitChime()
				}
				return
			}
			p.mu.Unlock()
			h.PanelTouch(owner, addonapi.PanelTouchDown, x0, y0)
			if c.X != x0 || c.Y != y0 {
				h.PanelTouch(owner, addonapi.PanelTouchMove, c.X, c.Y)
			}
			h.PanelTouch(owner, addonapi.PanelTouchUp, c.X, c.Y)
			return
		case touch.ContactCancel:
			p.resetEdgeLocked()
			p.mu.Unlock()
			return
		}
	}
	p.mu.Unlock()

	h.PanelTouch(owner, string(c.Phase), c.X, c.Y)
}

func iabs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
