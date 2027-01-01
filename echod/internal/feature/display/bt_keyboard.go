//go:build !dot

package display

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/addons"
	"github.com/HuskerMinion/techo5/echod/internal/feature/btaudio"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/screen"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/input"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

var (
	btInputSysRoot = "/sys"
	btInputDevRoot = "/dev"
	btInputPoll    = 1500 * time.Millisecond

	panelSyncInputs = func(dev *screen.Device, uid uint32) []addonapi.PanelInput {
		if dev == nil {
			return nil
		}
		return dev.SyncInputs(uid)
	}
	openBTInput  = input.Open
	grabBTInput  = func(dev *input.Device, on bool) error { return dev.Grab(on) }
	killAddonUID = addons.KillUID
)

type btKey struct {
	Text string // printable character, or "" for special keys
	Spec string // "backspace", "enter", "escape", "tab", "shift-tab", "up", "down", "left", "right"
}

type btKeyMods struct {
	lshift, rshift bool
	lctrl, rctrl   bool
	lalt, ralt     bool
	lmeta, rmeta   bool
	caps           bool
}

func (m *btKeyMods) shift() bool { return m.lshift || m.rshift }
func (m *btKeyMods) chord() bool { return m.lctrl || m.rctrl || m.lalt || m.ralt || m.lmeta || m.rmeta }

func (d *Display) pokeBTInputs() {
	d.addon.panel.mu.Lock()
	ch := d.addon.panel.btWake
	d.addon.panel.mu.Unlock()
	if ch == nil {
		return
	}
	select {
	case ch <- struct{}{}:
	default:
	}
}

func (d *Display) closeAllBTInputs() {
	d.addon.panel.mu.Lock()
	d.addon.panel.closeGrabbedLocked()
	d.addon.panel.mu.Unlock()
}

func (d *Display) watchBTInputs(ctx context.Context) {
	if layout.OnAndroid() {
		return
	}
	d.panelInitBT()
	defer d.closeAllBTInputs()
	d.addon.panel.mu.Lock()
	ch := d.addon.panel.btWake
	d.addon.panel.mu.Unlock()
	t := time.NewTicker(btInputPoll)
	defer t.Stop()
	d.syncBTInputsOnce()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ch:
		case <-t.C:
		}
		d.syncBTInputsOnce()
	}
}

func (d *Display) syncBTInputsOnce() {
	d.syncBTInputs(0)
}

func (d *Display) regrabBTInputsAfterRelease(prevUID uint32) {
	if layout.OnAndroid() {
		return
	}
	d.syncBTInputs(prevUID)
}

func (d *Display) syncBTInputs(prevUID uint32) {
	d.mu.Lock()
	screenDev := d.dev
	d.mu.Unlock()

	p := &d.addon.panel
	p.mu.Lock()
	owner, uid := p.owner, p.uid
	if owner != "" && uid != 0 {
		p.closeGrabbedLocked()
		cur := panelSyncInputs(screenDev, uid)
		changed := !slices.Equal(cur, p.inputs)
		if changed {
			p.inputs = slices.Clone(cur)
		}
		p.mu.Unlock()
		if changed {
			if h := addonHost(); h != nil {
				h.PanelInput(owner, cur)
			}
		}
		return
	}
	p.mu.Unlock()

	if prevUID == 0 {
		if h := addonHost(); h != nil && (h.PanelTaking() != "" || h.PanelReleasing() || h.PanelOwner() != "") {
			return
		}
	}

	// Grab all external Bluetooth HID event nodes (even unapproved ones) while TECHO5 owns the screen
	// so kernel fbcon/VT handlers never see Bluetooth keystrokes; readBTInput drops events unless the
	// peer MAC is in Bluetooth.Inputs.
	nodes := input.BluetoothHID(btInputSysRoot, btInputDevRoot, nil)
	want := map[string]input.HIDNode{}
	for _, n := range nodes {
		want[n.Path] = n
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if p.owner != "" {
		return
	}
	if p.grabbed == nil {
		p.grabbed = map[string]*input.Device{}
	}
	for path, dev := range p.grabbed {
		if _, ok := want[path]; !ok {
			_ = grabBTInput(dev, false)
			_ = dev.Close()
			delete(p.grabbed, path)
		}
	}
	killedPrev := false
	for path, node := range want {
		if _, ok := p.grabbed[path]; ok {
			continue
		}
		dev, err := openBTInput(path)
		if err != nil {
			continue
		}
		err = grabBTInput(dev, true)
		if err != nil && errors.Is(err, syscall.EBUSY) && addons.IsAddonUID(prevUID) && !killedPrev {
			killedPrev = true
			slog.Warn("display: killing add-on user holding EVIOCGRAB after panel release", "uid", prevUID, "path", path)
			_ = killAddonUID(prevUID)
			err = grabBTInput(dev, true)
		}
		if err != nil {
			slog.Debug("display: could not grab bluetooth input node", "path", path, "err", err)
			_ = dev.Close()
			continue
		}
		p.grabbed[path] = dev
		go d.readBTInput(path, node.Address, node.HasKeys, dev)
	}
}

func (p *addonPanelUI) closeGrabbedLocked() {
	for path, dev := range p.grabbed {
		_ = grabBTInput(dev, false)
		_ = dev.Close()
		delete(p.grabbed, path)
	}
}

func (d *Display) readBTInput(path, addr string, hasKeys bool, dev *input.Device) {
	var mods btKeyMods
	defer func() {
		p := &d.addon.panel
		p.mu.Lock()
		if p.grabbed[path] == dev {
			delete(p.grabbed, path)
		}
		p.mu.Unlock()
		_ = dev.Close()
	}()
	for {
		ev, err := dev.Read()
		if err != nil {
			return
		}
		if !hasKeys || ev.Type != input.EvKey || !btaudio.IsAllowedInputAddress(addr) {
			continue
		}
		if k, ok := translateBTKeyEvent(ev.Code, ev.Value, &mods); ok {
			d.handleBTKey(k)
		}
	}
}

// translateBTKeyEvent converts a Linux input-event-codes.h EV_KEY event (value 0 release, 1 press,
// 2 autorepeat) using US QWERTY layout into a btKey.
func translateBTKeyEvent(code uint16, value int32, m *btKeyMods) (btKey, bool) {
	down := value == 1 || value == 2
	switch code {
	case 42: // KEY_LEFTSHIFT
		m.lshift = value != 0
		return btKey{}, false
	case 54: // KEY_RIGHTSHIFT
		m.rshift = value != 0
		return btKey{}, false
	case 29: // KEY_LEFTCTRL
		m.lctrl = value != 0
		return btKey{}, false
	case 97: // KEY_RIGHTCTRL
		m.rctrl = value != 0
		return btKey{}, false
	case 56: // KEY_LEFTALT
		m.lalt = value != 0
		return btKey{}, false
	case 100: // KEY_RIGHTALT
		m.ralt = value != 0
		return btKey{}, false
	case 125: // KEY_LEFTMETA
		m.lmeta = value != 0
		return btKey{}, false
	case 126: // KEY_RIGHTMETA
		m.rmeta = value != 0
		return btKey{}, false
	case 58: // KEY_CAPSLOCK
		if value == 1 {
			m.caps = !m.caps
		}
		return btKey{}, false
	}
	if !down || m.chord() {
		return btKey{}, false
	}
	switch code {
	case 14: // KEY_BACKSPACE
		return btKey{Spec: "backspace"}, true
	case 28, 96: // KEY_ENTER, KEY_KPENTER
		return btKey{Spec: "enter"}, true
	case 1: // KEY_ESC
		return btKey{Spec: "escape"}, true
	case 15: // KEY_TAB
		if m.shift() {
			return btKey{Spec: "shift-tab"}, true
		}
		return btKey{Spec: "tab"}, true
	case 103: // KEY_UP
		return btKey{Spec: "up"}, true
	case 108: // KEY_DOWN
		return btKey{Spec: "down"}, true
	case 105: // KEY_LEFT
		return btKey{Spec: "left"}, true
	case 106: // KEY_RIGHT
		return btKey{Spec: "right"}, true
	case 57: // KEY_SPACE
		return btKey{Text: " "}, true
	}
	if base, shifted, isLetter, ok := usKeyChars(code); ok {
		ch := base
		if isLetter {
			if m.shift() != m.caps {
				ch = strings.ToUpper(base)
			}
		} else if m.shift() {
			ch = shifted
		}
		return btKey{Text: ch}, true
	}
	return btKey{}, false
}

func usKeyChars(code uint16) (base, shifted string, letter, ok bool) {
	switch code {
	case 2:
		return "1", "!", false, true
	case 3:
		return "2", "@", false, true
	case 4:
		return "3", "#", false, true
	case 5:
		return "4", "$", false, true
	case 6:
		return "5", "%", false, true
	case 7:
		return "6", "^", false, true
	case 8:
		return "7", "&", false, true
	case 9:
		return "8", "*", false, true
	case 10:
		return "9", "(", false, true
	case 11:
		return "0", ")", false, true
	case 12:
		return "-", "_", false, true
	case 13:
		return "=", "+", false, true
	case 16:
		return "q", "Q", true, true
	case 17:
		return "w", "W", true, true
	case 18:
		return "e", "E", true, true
	case 19:
		return "r", "R", true, true
	case 20:
		return "t", "T", true, true
	case 21:
		return "y", "Y", true, true
	case 22:
		return "u", "U", true, true
	case 23:
		return "i", "I", true, true
	case 24:
		return "o", "O", true, true
	case 25:
		return "p", "P", true, true
	case 26:
		return "[", "{", false, true
	case 27:
		return "]", "}", false, true
	case 30:
		return "a", "A", true, true
	case 31:
		return "s", "S", true, true
	case 32:
		return "d", "D", true, true
	case 33:
		return "f", "F", true, true
	case 34:
		return "g", "G", true, true
	case 35:
		return "h", "H", true, true
	case 36:
		return "j", "J", true, true
	case 37:
		return "k", "K", true, true
	case 38:
		return "l", "L", true, true
	case 39:
		return ";", ":", false, true
	case 40:
		return "'", "\"", false, true
	case 41:
		return "`", "~", false, true
	case 43:
		return "\\", "|", false, true
	case 44:
		return "z", "Z", true, true
	case 45:
		return "x", "X", true, true
	case 46:
		return "c", "C", true, true
	case 47:
		return "v", "V", true, true
	case 48:
		return "b", "B", true, true
	case 49:
		return "n", "N", true, true
	case 50:
		return "m", "M", true, true
	case 51:
		return ",", "<", false, true
	case 52:
		return ".", ">", false, true
	case 53:
		return "/", "?", false, true
	// Keypad digits and operators (usable regardless of NumLock).
	case 71:
		return "7", "7", false, true
	case 72:
		return "8", "8", false, true
	case 73:
		return "9", "9", false, true
	case 74:
		return "-", "-", false, true
	case 75:
		return "4", "4", false, true
	case 76:
		return "5", "5", false, true
	case 77:
		return "6", "6", false, true
	case 78:
		return "+", "+", false, true
	case 79:
		return "1", "1", false, true
	case 80:
		return "2", "2", false, true
	case 81:
		return "3", "3", false, true
	case 82:
		return "0", "0", false, true
	case 83:
		return ".", ".", false, true
	case 98:
		return "/", "/", false, true
	case 55:
		return "*", "*", false, true
	}
	return "", "", false, false
}
