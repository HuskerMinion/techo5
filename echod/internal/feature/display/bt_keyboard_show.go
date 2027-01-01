//go:build !dot && !spot

package display

import (
	"time"
	"unicode/utf8"

	"github.com/HuskerMinion/techo5/echod/internal/feature/btaudio"
	"github.com/HuskerMinion/techo5/echod/internal/feature/phone"
	"github.com/HuskerMinion/techo5/echod/internal/feature/video"
)

// handleBTKey routes a paired Bluetooth keyboard's keystroke strictly to whichever TECHO5 text input
// field is currently topmost on the Show screen. PIN prompts, let-in prompts, settings buttons and
// idle screens ignore keyboard input completely.
func (d *Display) handleBTKey(k btKey) {
	// PANEL PORTRAIT SEAM: as touchHeld (display.go), for a key, which comes on the keyboard's own
	// goroutine. Both do nothing on every other device.
	rendererHold()
	defer rendererLet()
	now := time.Now()
	d.mu.Lock()
	r := d.r
	blocked := !d.on || d.updateShown(now) || (d.nightGlow && !d.wifiOpen && !(d.dash && d.dashNight && d.dashShowing))
	d.mu.Unlock()
	if blocked {
		return
	}
	if st := phone.Get().State(); st.Phase != phone.Idle && (st.Phase == phone.Ringing || r == nil || !r.callBarDrawn()) {
		return
	}
	if d.panelActive() || d.ringing(now).any() || pinIsOpen() || asksAtDevice() || d.portalViewAt(now) != nil || d.addonPageHeld() {
		return
	}
	if _, _, _, asking := video.Get().Asking(); asking || d.videoUp() {
		return
	}

	// 1. First-run device name / room keyboard.
	if d.firstRunActive() {
		d.mu.Lock()
		typing := d.firstRun.typing != ""
		if typing {
			d.firstRun.shifted = false
		}
		d.mu.Unlock()
		if typing {
			if tok, ok := k.touchToken(); ok {
				d.mu.Lock()
				d.touchedAt = now
				d.mu.Unlock()
				d.firstRunKey(tok)
			}
		}
		return
	}

	if btaudio.Get().Pairing() {
		return
	}

	// 2. Wi-Fi passphrase / WPA-Enterprise keyboard or static IPv4 form (renders above qrscan, camtest,
	// camera, sheet and dashboard in render.go).
	d.mu.Lock()
	wifiOpen := d.wifiOpen
	hasWifiPick := d.wifi.pick != nil && d.wifi.addr == nil && d.wifi.busy == ""
	hasAddrForm := d.wifi.addr != nil
	d.mu.Unlock()
	if wifiOpen {
		if hasAddrForm {
			d.addressBTKey(k, now)
			return
		}
		if hasWifiPick {
			if tok, ok := k.touchToken(); ok {
				d.mu.Lock()
				d.wifi.shift = false
				d.touchedAt = now
				d.mu.Unlock()
				d.wifiKey(tok)
				d.wake()
			}
		}
		return
	}

	if d.qrScanUp() || d.cameraTestUp() || d.customShowing() || d.deckShowing() || d.addonPageShowing() {
		return
	}

	d.mu.Lock()
	appsUp := d.appsPop && !d.sheet && d.r != nil && d.r.appsDrawn.Load()
	castUp := d.castShowing
	dashUp, overDash := d.dashShowing, d.dashShowing && d.drawer
	d.mu.Unlock()

	if appsUp || d.volumeSliderUp() || castUp || overDash {
		return
	}

	// 3. Streamed Dashboard focused input overlay or Music Assistant library search keyboard.
	if dashUp {
		if d.dashKeyboardUp() {
			tok, ok := k.touchToken()
			if k.Spec == "enter" {
				tok, ok = "enter", true
			}
			if ok {
				d.mu.Lock()
				d.dashKbd.shifted = false
				d.touchedAt = now
				d.dashTouched = now
				d.mu.Unlock()
				d.dashKey(tok)
			}
			return
		}
		d.mu.Lock()
		libTyping := d.dashLibrary != nil && d.dashLibrary.typing
		d.mu.Unlock()
		if libTyping {
			if tok, ok := k.touchToken(); ok {
				d.mu.Lock()
				d.touchedAt = now
				d.dashTouched = now
				d.mu.Unlock()
				d.editLibrary(func(n *librarySheet) { n.shifted = false })
				d.libraryKey(tok)
			}
		}
	}
}

func (k btKey) touchToken() (string, bool) {
	switch k.Spec {
	case "backspace":
		return "backspace", true
	case "enter":
		return "join", true
	case "escape":
		return "cancel", true
	case "":
		if k.Text == " " {
			return "space", true
		}
		if k.Text != "" {
			return k.Text, true
		}
	}
	return "", false
}

func (d *Display) addressBTKey(k btKey, now time.Time) {
	d.mu.Lock()
	f := d.wifi.addr
	if f == nil {
		d.mu.Unlock()
		return
	}
	if k.Spec == "escape" {
		d.touchedAt = now
		d.mu.Unlock()
		d.addressBack()
		d.wake()
		return
	}
	if f.busy != "" {
		d.mu.Unlock()
		return
	}
	d.touchedAt = now
	f.err = ""
	switch k.Spec {
	case "enter":
		d.mu.Unlock()
		d.saveAddress()
		d.wake()
		return
	case "tab", "down":
		if f.fixed {
			f.field = (f.field + 1) % len(f.vals)
		}
		d.mu.Unlock()
		d.wake()
		return
	case "shift-tab", "up":
		if f.fixed {
			f.field = (f.field + len(f.vals) - 1) % len(f.vals)
		}
		d.mu.Unlock()
		d.wake()
		return
	case "backspace":
		if f.fixed {
			if _, size := utf8.DecodeLastRuneInString(f.vals[f.field]); size > 0 {
				f.vals[f.field] = f.vals[f.field][:len(f.vals[f.field])-size]
			}
		}
		d.mu.Unlock()
		d.wake()
		return
	case "":
		if f.fixed && len(k.Text) == 1 {
			c := k.Text[0]
			if (c >= '0' && c <= '9') || c == '.' || c == '/' || c == ',' {
				if len(f.vals[f.field]) < 47 {
					f.vals[f.field] += k.Text
				}
				d.mu.Unlock()
				d.wake()
				return
			}
		}
	}
	d.mu.Unlock()
}
