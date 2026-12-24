//go:build linux

package btaudio

import (
	"context"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/bluez"
)

type fakeModeAdapter struct {
	mu    sync.Mutex
	steps *[]string
}

func (a *fakeModeAdapter) Pairing(on bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if on {
		*a.steps = append(*a.steps, "pairing:true")
	} else {
		*a.steps = append(*a.steps, "pairing:false")
	}
	return nil
}

func (a *fakeModeAdapter) Discover(on bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if on {
		*a.steps = append(*a.steps, "discover:true")
	} else {
		*a.steps = append(*a.steps, "discover:false")
	}
	return nil
}

func pairingHarness(t *testing.T) (*Feature, *[]string, *[]func(), *int) {
	t.Helper()
	var (
		mu       sync.Mutex
		steps    []string
		timers   []func()
		held     int
		prevHold = holdProxy
		prevWin  = windowAfter
	)
	holdProxy = func() func() {
		mu.Lock()
		held++
		steps = append(steps, "hold")
		mu.Unlock()
		var once sync.Once
		return func() {
			once.Do(func() {
				mu.Lock()
				held--
				steps = append(steps, "release")
				mu.Unlock()
			})
		}
	}
	windowAfter = func(d time.Duration, fn func()) *time.Timer {
		mu.Lock()
		timers = append(timers, fn)
		mu.Unlock()
		return time.NewTimer(time.Hour)
	}
	t.Cleanup(func() {
		holdProxy = prevHold
		windowAfter = prevWin
	})
	f := &Feature{
		mode: &fakeModeAdapter{steps: &steps},
	}
	return f, &steps, &timers, &held
}

func TestPhonePairingHoldsTheProxyUntilClosed(t *testing.T) {
	f, steps, timers, held := pairingHarness(t)
	f.SetPhonePairing(true)
	if *held != 1 || !slices.Equal(*steps, []string{"hold", "pairing:true"}) {
		t.Fatalf("after open: held=%d steps=%v", *held, *steps)
	}
	f.SetPhonePairing(false)
	if *held != 0 || !slices.Equal(*steps, []string{"hold", "pairing:true", "pairing:false", "release"}) {
		t.Fatalf("after close: held=%d steps=%v", *held, *steps)
	}

	// Timeout and stale-timeout check.
	*steps = nil
	f.SetPhonePairing(true)
	firstTimer := (*timers)[len(*timers)-1]
	f.SetPhonePairing(true)
	secondTimer := (*timers)[len(*timers)-1]
	firstTimer()
	if *held != 1 {
		t.Fatalf("stale phoneOff released active window: held=%d steps=%v", *held, *steps)
	}
	secondTimer()
	if *held != 0 {
		t.Fatalf("active phoneOff did not release hold: held=%d steps=%v", *held, *steps)
	}

	// refresh()'s phoneJoined path clears f.phone before calling setPhonePairing(false, gen).
	f.SetPhonePairing(true)
	f.mu.Lock()
	gen := f.phoneGen
	f.phone = false
	f.mu.Unlock()
	f.modes.Lock()
	f.setPhonePairing(false, gen)
	f.modes.Unlock()
	if *held != 0 {
		t.Fatalf("phoneJoined path left proxy held: held=%d", *held)
	}
}

func TestPairingModeAndModeSwitchingKeepOneHold(t *testing.T) {
	f, steps, timers, held := pairingHarness(t)
	f.SetPairing(true)
	if *held != 1 || !slices.Equal(*steps, []string{"hold", "pairing:true", "discover:true"}) {
		t.Fatalf("after pairing open: held=%d steps=%v", *held, *steps)
	}
	firstPairTimer := (*timers)[len(*timers)-1]

	// Switching pairing -> phone pairing -> pairing keeps one continuous hold without releasing in between.
	f.SetPhonePairing(true)
	f.SetPairing(true)
	if *held != 1 || slices.Contains(*steps, "release") {
		t.Fatalf("switching modes flickered the hold: held=%d steps=%v", *held, *steps)
	}
	firstPairTimer()
	if *held != 1 {
		t.Fatalf("stale pairOff closed the newer window: held=%d", *held)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if *held != 0 || (*steps)[len(*steps)-1] != "release" {
		t.Fatalf("Close() did not release hold: held=%d steps=%v", *held, *steps)
	}
}

func TestNoAdapterDoesNotHoldTheProxy(t *testing.T) {
	f, steps, _, held := pairingHarness(t)
	f.mode = nil
	f.SetPhonePairing(true)
	f.SetPairing(true)
	if *held != 0 || len(*steps) != 0 {
		t.Fatalf("without adapter: held=%d steps=%v", *held, *steps)
	}
}

func TestHIDInputGatesAndAndroidDualUUIDPhoneClassification(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	if IsAllowedInputAddress("") {
		t.Fatal("empty address must never satisfy IsAllowedInputAddress")
	}
	_ = config.Set().Bluetooth().AddInput("E4:17:D8:AA:BB:CC", "8BitDo Pro 2", "gamepad")
	if IsAllowedInputAddress("") {
		t.Fatal("empty address must still fail IsAllowedInputAddress when inputs are saved")
	}
	if inputsHere && !IsAllowedInputAddress("e4:17:d8:aa:bb:cc") {
		t.Fatal("saved input MAC rejected on screen build")
	}

	// Stock Android 9+ phone advertising both AudioSource (0x110a) and HID (0x1124) is NOT pure HID,
	// whereas a keyboard or gamepad with HID=true and no audio UUIDs IS pure HID.
	androidPhone := bluez.Device{
		Address: "AA:BB:CC:00:11:22",
		Icon:    "phone",
		HID:     true,
		UUIDs:   []string{bluez.AudioSource, bluez.HIDClassic},
	}
	if isPureHID(androidPhone) {
		t.Fatal("Android phone with HidDeviceService (0x1124 + AudioSource) misclassified as pure HID")
	}
	pureKeyboard := bluez.Device{
		Address: "AA:BB:CC:33:44:55",
		Icon:    "input-keyboard",
		HID:     true,
		UUIDs:   []string{bluez.HIDClassic},
	}
	if !isPureHID(pureKeyboard) {
		t.Fatal("Bluetooth keyboard not classified as pure HID")
	}

	// Verify setInputChosen + isInputChosenLocked under f.mu without deadlock.
	f := &Feature{}
	f.setInputChosen("AA:BB:CC:33:44:55", true)
	f.mu.Lock()
	chosen := f.isInputChosenLocked("aa:bb:cc:33:44:55")
	f.mu.Unlock()
	if !chosen {
		t.Fatal("isInputChosenLocked did not match chosen input")
	}
}

// A phone that pairs while a speaker nearby is being tried still ends pairing mode, and the speaker is
// given up (techo5-dot#163). The speaker's own pairing is not taken for a phone.
func TestAPhonePairsWhileASpeakerIsTried(t *testing.T) {
	const (
		speaker = "/org/bluez/hci0/dev_AA_BB_CC_00_00_01"
		phone   = "/org/bluez/hci0/dev_AA_BB_CC_00_00_02"
	)
	stopped := 0
	f := &Feature{
		poke:     make(chan struct{}, 8),
		busy:     map[string]bool{"aa:bb:cc:00:00:01": true},
		picking:  true,
		pickStop: func() { stopped++ },
	}
	f.state.Pairing = true

	f.pairedIncoming(speaker)
	if f.incoming != "" || stopped != 0 {
		t.Fatalf("the speaker being tried counts as a phone: incoming %q, stopped %d", f.incoming, stopped)
	}
	f.pairedIncoming(phone)
	if f.incoming != phone || stopped != 1 {
		t.Fatalf("a phone while a speaker is tried: incoming %q, stopped %d", f.incoming, stopped)
	}

	f.state.Pairing, f.incoming = false, ""
	f.pairedIncoming(phone)
	if f.incoming != "" {
		t.Fatal("a pairing outside pairing mode is kept")
	}
}

// Pairing mode ending gives up the speaker being tried, and a try that was called off leaves a phone's
// pairing code on the screen.
func TestEndingPairingModeGivesUpTheSpeaker(t *testing.T) {
	f, _, _, _ := pairingHarness(t)
	f.SetPairing(true)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.mu.Lock()
	f.picking, f.pickStop, f.joined = true, cancel, true
	f.mu.Unlock()
	if f.gaveUp(ctx, "Speaker") {
		t.Fatal("a try still running counts as called off")
	}
	f.SetPairing(false)
	if ctx.Err() == nil {
		t.Fatal("the speaker is still being tried after pairing mode ended")
	}
	if f.joined {
		t.Fatal("joined is kept past pairing mode")
	}

	for status, want := range map[string]string{
		"Pairing code 123456: the same as on your phone?": "Pairing code 123456: the same as on your phone?",
		"Pairing Speaker…":                                "",
		"Connecting Speaker…":                             "",
	} {
		f.mu.Lock()
		f.state.Status = status
		f.mu.Unlock()
		if !f.gaveUp(ctx, "Speaker") {
			t.Fatal("a try called off counts as failed")
		}
		if f.state.Status != want {
			t.Errorf("status %q became %q, want %q", status, f.state.Status, want)
		}
	}
}
