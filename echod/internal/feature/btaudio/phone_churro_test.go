//go:build linux && dot && cannoli && churro

package btaudio

import (
	"errors"
	"testing"
)

type refusedPhoneWindow struct{ *fakeModeAdapter }

func (a refusedPhoneWindow) Pairing(on bool) error {
	if on {
		return errors.New("radio busy")
	}
	return a.fakeModeAdapter.Pairing(false)
}

func TestRefusedPhoneWindowReleasesRadio(t *testing.T) {
	f, _, timers, held := pairingHarness(t)
	f.mode = refusedPhoneWindow{f.mode.(*fakeModeAdapter)}
	f.SetPhonePairing(true)
	if f.PhonePairing() || f.State().Phone || *held != 0 || f.phoneOff != nil {
		t.Fatal("failed request left a live pairing window")
	}
	(*timers)[0]()
	if *held != 0 {
		t.Fatal("stale timeout changed the proxy hold")
	}
}
