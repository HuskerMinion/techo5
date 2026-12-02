//go:build !dot && !spot

package display

import (
	"path/filepath"
	"testing"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wifi"
)

func TestBTKeyboardTranslationAndShowTextFields(t *testing.T) {
	var mods btKeyMods
	// Shift + 'm' -> "M", 'y' -> "y", Shift + '2' -> "@", Ctrl + 'c' -> ignored!
	_, _ = translateBTKeyEvent(42, 1, &mods) // Left Shift down
	k1, ok1 := translateBTKeyEvent(50, 1, &mods)
	_, _ = translateBTKeyEvent(42, 0, &mods) // Left Shift up
	k2, ok2 := translateBTKeyEvent(21, 1, &mods)
	_, _ = translateBTKeyEvent(54, 1, &mods) // Right Shift down
	k3, ok3 := translateBTKeyEvent(3, 1, &mods)
	_, _ = translateBTKeyEvent(54, 0, &mods)
	_, _ = translateBTKeyEvent(29, 1, &mods) // Left Ctrl down
	_, okCtrl := translateBTKeyEvent(46, 1, &mods)
	_, _ = translateBTKeyEvent(29, 0, &mods)

	if !ok1 || k1.Text != "M" || !ok2 || k2.Text != "y" || !ok3 || k3.Text != "@" || okCtrl {
		t.Fatalf("translated keys = %+v (%v), %+v (%v), %+v (%v), ctrl=%v", k1, ok1, k2, ok2, k3, ok3, okCtrl)
	}

	config.Use(filepath.Join(t.TempDir(), "state.json"))
	d := &Display{on: true, poke: make(chan struct{}, 1), light: &esphome.Light{}}

	// Idle clock screen ignores keyboard keys completely.
	d.handleBTKey(btKey{Text: "a"})
	if d.wifi.text != "" {
		t.Fatalf("idle screen accepted keyboard text: %q", d.wifi.text)
	}

	// Wi-Fi passphrase field accepts mixed-case & symbols without getting stuck on on-screen shift,
	// and handles UTF-8 backspace and Escape cancel.
	d.wifiOpen = true
	d.wifi.pick = &wifi.Network{SSID: "Office"}
	d.wifi.shift = true // pre-existing touch Shift must not force lowercase 'y' to uppercase
	for _, k := range []btKey{{Text: "M"}, {Text: "y"}, {Text: "@"}, {Text: "é"}, {Spec: "backspace"}, {Text: "!"}} {
		d.handleBTKey(k)
	}
	if d.wifi.text != "My@!" {
		t.Fatalf("wifi.text = %q, want %q", d.wifi.text, "My@!")
	}

	// If PIN pad opens over Wi-Fi, keyboard input is strictly ignored (touch-only PIN security).
	openPIN("Settings", nil)
	t.Cleanup(closePIN)
	d.handleBTKey(btKey{Text: "1"})
	d.handleBTKey(btKey{Spec: "enter"})
	pinPad.mu.Lock()
	pinEntry := pinPad.entry
	pinPad.mu.Unlock()
	if pinEntry != "" || d.wifi.text != "My@!" {
		t.Fatalf("PIN pad must ignore keyboard: pinEntry=%q wifi.text=%q", pinEntry, d.wifi.text)
	}
	closePIN()

	// Escape dismisses Wi-Fi passphrase entry.
	d.handleBTKey(btKey{Spec: "escape"})
	if d.wifi.pick != nil || d.wifi.text != "" {
		t.Fatalf("Escape did not cancel Wi-Fi passphrase entry: pick=%v text=%q", d.wifi.pick, d.wifi.text)
	}

	// Dark screen (!d.on) ignores Bluetooth keyboard typing completely.
	d.on = false
	d.wifi.pick = &wifi.Network{SSID: "Office"}
	d.handleBTKey(btKey{Text: "z"})
	if d.wifi.text != "" {
		t.Fatalf("dark screen accepted Bluetooth keyboard input: %q", d.wifi.text)
	}
	d.on = true
	d.wifiOpen = false
	d.wifi.pick = nil

	// Dashboard textarea inserts a newline on physical Enter while keeping the keyboard overlay open.
	d.dashShowing = true
	d.dashKbd = dashKeyboard{up: true, kind: "textarea", text: "hi"}
	d.handleBTKey(btKey{Spec: "enter"})
	if !d.dashKbd.up || d.dashKbd.text != "hi\n" {
		t.Fatalf("textarea after Enter: up=%v text=%q, want up=true text=%q", d.dashKbd.up, d.dashKbd.text, "hi\n")
	}
}
