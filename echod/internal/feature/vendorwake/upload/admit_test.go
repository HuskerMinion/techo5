package upload

import (
	"errors"
	"testing"
)

// A copy of what the owner's computer read holds the one-job slot and lock as an upload does, and starts
// only with room for what it stages.
func TestAdmit(t *testing.T) {
	withTempStagingRoot(t)
	oldMem, oldFS := readMemInfo, statfsFreeFunc
	t.Cleanup(func() { readMemInfo, statfsFreeFunc = oldMem, oldFS })
	avail := uint64(300 << 20)
	readMemInfo = func() (uint64, uint64, bool) { return 1 << 30, avail, true }
	statfsFreeFunc = func(p string) (string, uint64, error) { return p, 1 << 30, nil }

	release, err := Admit(80 << 20)
	if err != nil {
		t.Fatalf("Admit: %v", err)
	}
	if !Busy() {
		t.Fatal("not busy while admitted")
	}
	if _, err := Admit(1); !errors.Is(err, ErrBusy) {
		t.Fatalf("a second copy: %v", err)
	}
	if unlock, err := acquireJobLock(); !errors.Is(err, ErrBusy) {
		if unlock != nil {
			unlock()
		}
		t.Fatalf("the job lock was free: %v", err)
	}
	release()
	if Busy() {
		t.Fatal("busy after release")
	}

	avail = 100 << 20
	if _, err := Admit(80 << 20); !errors.Is(err, ErrLowResources) {
		t.Fatalf("100 MiB free for 80 MiB plus headroom: %v", err)
	}
	if Busy() {
		t.Fatal("a refused copy left the slot held")
	}
	release, err = Admit(1 << 20)
	if err != nil {
		t.Fatalf("a small copy after a refusal: %v", err)
	}
	release()
}
