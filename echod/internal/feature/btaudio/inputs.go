//go:build linux

package btaudio

import (
	"log/slog"
	"slices"
	"strings"

	"github.com/godbus/dbus/v5"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/bluez"
	"github.com/HuskerMinion/techo5/echod/internal/lib/input"
)

// InputDevice is an explicitly paired Bluetooth game controller or keyboard.
type InputDevice struct {
	Address   string
	Name      string
	Kind      string
	Connected bool
}

// InputsHere reports whether this build supports Bluetooth game controllers and keyboards.
func (f *Feature) InputsHere() bool {
	return inputsHere && !f.noAdapter()
}

func (f *Feature) noAdapter() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return !f.state.Available && f.adapter == nil && f.mode == nil
}

// IsAllowedInputAddress reports whether addr belongs to a Bluetooth controller or keyboard explicitly
// paired on this device. Empty addresses are always refused (both BlueZ uhid and kernel hidp populate
// uniq with the remote MAC).
func IsAllowedInputAddress(addr string) bool {
	addr = strings.TrimSpace(addr)
	if !inputsHere || addr == "" {
		return false
	}
	for _, in := range config.Get().Bluetooth.Inputs {
		if strings.EqualFold(in.Address, addr) {
			return true
		}
	}
	return false
}

// isPureHID reports whether d advertises HID/HOGP without offering phone or speaker/headset audio.
// Stock Android 9+ phones advertise 0x1124 alongside A2DP AudioSource and some headsets list 0x1124
// alongside AudioSink; those may still pair for audio while their HID profile stays blocked.
func isPureHID(d bluez.Device) bool {
	if !d.HID || d.AudioSink || d.Icon == "phone" || strings.HasPrefix(d.Icon, "audio-") {
		return false
	}
	return !slices.ContainsFunc(d.UUIDs, func(u string) bool { return strings.EqualFold(u, bluez.AudioSource) })
}

// incomingAllowed rejects incoming pairings from input-only HID/HOGP devices unless the owner
// explicitly tapped Choose(addr) for that input device, so neither PhonePairing nor passive pairing
// mode can bond a nearby Bluetooth keyboard or controller unasked.
func (f *Feature) incomingAllowed(path string) bool {
	f.mu.Lock()
	a := f.adapter
	phone := f.phone
	f.mu.Unlock()
	if a == nil {
		return true
	}
	for _, d := range a.Devices() {
		if string(d.Path) != path {
			continue
		}
		if isPureHID(d) {
			if phone || !inputsHere {
				return false
			}
			return f.isInputChosen(d.Address) || IsAllowedInputAddress(d.Address)
		}
		return true
	}
	return true
}

func (f *Feature) unapprovedLiveHIDAddrs() []string {
	nodes := input.BluetoothHID("/sys", "/dev", nil)
	var out []string
	for _, n := range nodes {
		if n.Address == "" || IsAllowedInputAddress(n.Address) || f.isInputChosen(n.Address) {
			continue
		}
		if !slices.Contains(out, n.Address) {
			out = append(out, n.Address)
		}
	}
	return out
}

func untrustNonHID(a *bluez.Adapter) {
	if a == nil {
		return
	}
	cfg := config.Get()
	clockAddr := cfg.WallClock.Address
	for _, d := range a.Devices() {
		if !d.Trusted {
			continue
		}
		if clockAddr != "" && strings.EqualFold(d.Address, clockAddr) {
			continue
		}
		if IsAllowedInputAddress(d.Address) {
			continue
		}
		if err := a.Trust(d.Address, false); err != nil {
			slog.Debug("bluetooth: clearing trust on non-input peer", "address", d.Address, "err", err)
		}
	}
}

func (f *Feature) setInputChosen(address string, on bool) {
	key := strings.ToLower(strings.TrimSpace(address))
	if key == "" {
		return
	}
	f.mu.Lock()
	if f.chosenInputs == nil {
		f.chosenInputs = map[string]bool{}
	}
	if on {
		f.chosenInputs[key] = true
	} else {
		delete(f.chosenInputs, key)
	}
	f.mu.Unlock()
}

func (f *Feature) isInputChosenLocked(address string) bool {
	key := strings.ToLower(strings.TrimSpace(address))
	if key == "" {
		return false
	}
	return f.chosenInputs[key]
}

func (f *Feature) isInputChosen(address string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.isInputChosenLocked(address)
}

// hidAllowed gates BlueZ AuthorizeService and passkey display for HID UUIDs: never on Dots/Panels,
// never during PhonePairing, and only for an address the owner explicitly chose to pair or already
// saved in config.Bluetooth.Inputs.
func (f *Feature) hidAllowed(path string) bool {
	if !inputsHere || f.PhonePairing() {
		return false
	}
	addr := f.addressOfPath(path)
	if addr == "" {
		return false
	}
	return f.isInputChosen(addr) || IsAllowedInputAddress(addr)
}

func (f *Feature) addressOfPath(path string) string {
	f.mu.Lock()
	a := f.adapter
	f.mu.Unlock()
	if a != nil {
		for _, d := range a.Devices() {
			if string(d.Path) == path {
				return d.Address
			}
		}
	}
	// BlueZ object paths end in .../dev_AA_BB_CC_DD_EE_FF.
	if i := strings.LastIndex(path, "/dev_"); i >= 0 && len(path)-(i+5) == 17 {
		return strings.ReplaceAll(path[i+5:], "_", ":")
	}
	return ""
}

func (f *Feature) typingCode(_, code string) {
	f.note("Type " + code + " and press Enter")
	f.wake()
}

func currentInputs(devices []bluez.Device) []InputDevice {
	if !inputsHere {
		return nil
	}
	saved := config.Get().Bluetooth.Inputs
	if len(saved) == 0 {
		return nil
	}
	out := make([]InputDevice, 0, len(saved))
	for _, s := range saved {
		item := InputDevice{Address: s.Address, Name: s.Name, Kind: s.Kind}
		for _, d := range devices {
			if strings.EqualFold(d.Address, s.Address) {
				item.Connected = d.Connected
				if item.Name == "" && d.Name != "" {
					item.Name = d.Name
				}
				if item.Kind == "" {
					item.Kind = d.InputKind()
				}
				break
			}
		}
		if item.Name == "" {
			item.Name = item.Address
		}
		out = append(out, item)
	}
	return out
}

// ForgetInput removes an explicitly paired Bluetooth controller or keyboard and its BlueZ bond.
func (f *Feature) ForgetInput(address string) {
	address = strings.TrimSpace(address)
	if address == "" {
		return
	}
	f.mu.Lock()
	a := f.adapter
	f.mu.Unlock()
	if a != nil {
		if err := a.Remove(address); err != nil {
			slog.Warn("bluetooth forget input", "address", address, "err", err)
		}
	}
	if err := config.Set().Bluetooth().RemoveInput(address); err != nil {
		slog.Warn("bluetooth remove saved input", "address", address, "err", err)
	}
	f.wake()
}

func allowDevicePairing(a *bluez.Adapter, address string) func() {
	if a == nil {
		return func() {}
	}
	if d, ok := a.Device(address); ok && d.Path != "" {
		return bluez.AllowPairing(dbus.ObjectPath(d.Path))
	}
	return func() {}
}
