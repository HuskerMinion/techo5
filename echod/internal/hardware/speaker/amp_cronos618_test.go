//go:build !panel

package speaker

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/alsa"
)

// fakeMaxAmp is a MAX98396 mixer: names to values, a log of writes, and optional faults.
type fakeMaxAmp struct {
	vals    map[string]uint32
	writes  []string
	stuck   string // a control whose writes do not stick
	missing string
	findErr error  // every Find fails with this (the control list could not be read)
	setErr  string // a control whose writes fail
	empty   string // a control that reads back no values
}

func newFakeMaxAmp() *fakeMaxAmp {
	// The power-on defaults: Digital Volume control 127 (0 dB), Speaker Volume 0x0B (+15 dB), safe mode on.
	return &fakeMaxAmp{vals: map[string]uint32{"Safe Mode Switch": 1, "Ramp Up Switch": 0, "Ramp Down Switch": 0,
		"Speaker Volume": 11, "Digital Volume": 127}}
}

func (f *fakeMaxAmp) Find(name string) (alsa.Control, error) {
	if f.findErr != nil {
		return alsa.Control{}, f.findErr
	}
	if _, ok := f.vals[name]; !ok || name == f.missing {
		return alsa.Control{}, fmt.Errorf("%w named %q", alsa.ErrNoControl, name)
	}
	return alsa.Control{Name: name, Count: 1}, nil
}

func (f *fakeMaxAmp) Get(c alsa.Control) ([]uint32, error) {
	if c.Name == f.empty {
		return nil, nil
	}
	return []uint32{f.vals[c.Name]}, nil
}

func (f *fakeMaxAmp) Set(c alsa.Control, v uint32) error {
	f.writes = append(f.writes, fmt.Sprintf("%s=%d", c.Name, v))
	if c.Name == f.setErr {
		return fmt.Errorf("write to %q failed", c.Name)
	}
	if c.Name != f.stuck {
		f.vals[c.Name] = v
	}
	return nil
}

func TestCronosAmpLevels(t *testing.T) {
	// The ALSA control is inverted: 0 is -63.5 dB, 127 is 0 dB. The operating levels are 4.9's: 0 dB digital,
	// Speaker Volume 11 (+15 dB), safe mode off.
	if db := -63.5 + 0.5*float64(cronosAmpDigital); db != 0 || cronosAmpSpeaker != 11 {
		t.Fatalf("operating level %d is %.1f dB, speaker %d; want 0 dB and 11", cronosAmpDigital, db, cronosAmpSpeaker)
	}
	if cronosAmpQuiet != 0 {
		t.Fatalf("quiet level is control %d, want 0 (-63.5 dB)", cronosAmpQuiet)
	}

	f := newFakeMaxAmp()
	if err := cronosAmpSet(f, cronosAmpDigital); err != nil {
		t.Fatal(err)
	}
	want := []string{"Digital Volume=0", "Ramp Up Switch=1", "Ramp Down Switch=1", "Speaker Volume=11",
		"Safe Mode Switch=0", "Digital Volume=127"}
	if fmt.Sprint(f.writes) != fmt.Sprint(want) {
		t.Fatalf("writes %v, want %v (digital at its minimum while the gain and safe mode change)", f.writes, want)
	}
	if err := cronosAmpSet(f, cronosAmpQuiet); err != nil || f.vals["Digital Volume"] != 0 {
		t.Fatalf("quiet: %v, digital %d", err, f.vals["Digital Volume"])
	}
}

func TestCronosAmpRefuses(t *testing.T) {
	// Above the cap: nothing is written.
	f := newFakeMaxAmp()
	if err := cronosAmpSet(f, cronosAmpDigital+1); err == nil || len(f.writes) != 0 {
		t.Fatalf("above the cap: err %v, writes %v", err, f.writes)
	}
	// Not a MAX98396 card (no safe mode control): unsupported, nothing written.
	f = newFakeMaxAmp()
	f.missing = "Safe Mode Switch"
	if err := cronosAmpSet(f, cronosAmpDigital); !errors.Is(err, errAmpUnsupported) || len(f.writes) != 0 {
		t.Fatalf("no MAX98396: err %v, writes %v", err, f.writes)
	}
	// A level that does not read back (safe mode would not switch off): refused before the digital level,
	// which stays at its minimum.
	f = newFakeMaxAmp()
	f.vals["Safe Mode Switch"] = 1
	f.stuck = "Safe Mode Switch"
	if err := cronosAmpSet(f, cronosAmpDigital); err == nil {
		t.Fatal("a stuck safe mode was accepted")
	}
	if f.vals["Digital Volume"] != cronosAmpQuiet || f.writes[len(f.writes)-1] != "Safe Mode Switch=0" {
		t.Fatalf("after a failed read-back the digital level was still written: %v", f.writes)
	}
	// A missing control after the check: refused.
	f = newFakeMaxAmp()
	f.missing = "Speaker Volume"
	if err := cronosAmpSet(f, cronosAmpDigital); err == nil {
		t.Fatal("a missing Speaker Volume was accepted")
	}
}

func TestCronosAmpCheck(t *testing.T) {
	f := newFakeMaxAmp()
	if err := cronosAmpCheck(f, cronosAmpDigital); err == nil {
		t.Fatal("power-on defaults passed the check")
	}
	if len(f.writes) != 0 {
		t.Fatalf("the check wrote %v", f.writes)
	}
	if err := cronosAmpSet(f, cronosAmpDigital); err != nil {
		t.Fatal(err)
	}
	if err := cronosAmpCheck(f, cronosAmpDigital); err != nil {
		t.Fatalf("after set: %v", err)
	}
}

func TestCronosAmpWatch(t *testing.T) {
	// Levels hold: no fault, the watcher ends with its context.
	f := newFakeMaxAmp()
	if err := cronosAmpSet(f, cronosAmpDigital); err != nil {
		t.Fatal(err)
	}
	fault := make(chan error, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	cronosAmpWatch(ctx, f, cronosAmpDigital, time.Millisecond, fault)
	cancel()
	select {
	case err := <-fault:
		t.Fatalf("fault with steady levels: %v", err)
	default:
	}

	// A chip reset puts the defaults back: quiet at once, one fault.
	f = newFakeMaxAmp()
	if err := cronosAmpSet(f, cronosAmpDigital); err != nil {
		t.Fatal(err)
	}
	f.vals["Safe Mode Switch"], f.vals["Ramp Up Switch"], f.vals["Ramp Down Switch"] = 1, 0, 0
	f.writes = nil
	cronosAmpWatch(context.Background(), f, cronosAmpDigital, time.Millisecond, fault)
	select {
	case <-fault:
	default:
		t.Fatal("no fault after a reset")
	}
	if f.vals["Digital Volume"] != cronosAmpQuiet || f.vals["Speaker Volume"] != 0 || f.vals["Safe Mode Switch"] != 0 {
		t.Fatalf("not quiet after the fault: %v (writes %v)", f.vals, f.writes)
	}
}

func TestCronosAmpTransientFind(t *testing.T) {
	// A control list that could not be read is not an unsupported board: the error is retried.
	f := newFakeMaxAmp()
	f.findErr = errors.New("ioctl failed")
	err := cronosAmpSet(f, cronosAmpDigital)
	if err == nil || errors.Is(err, errAmpUnsupported) {
		t.Fatalf("transient Find: err %v, want a retryable error", err)
	}
}

func TestCronosAmpQuietNow(t *testing.T) {
	// From the loud power-on defaults: Digital Volume is the first write, and one failed write does not stop
	// the rest.
	f := newFakeMaxAmp()
	f.setErr = "Speaker Volume"
	err := cronosAmpQuietNow(f)
	if err == nil {
		t.Fatal("a failed write was not reported")
	}
	if len(f.writes) == 0 || f.writes[0] != "Digital Volume=0" {
		t.Fatalf("writes %v, want Digital Volume first", f.writes)
	}
	// The gain did not take: safe mode goes ON as the remaining cap.
	if f.vals["Digital Volume"] != 0 || f.vals["Safe Mode Switch"] != 1 {
		t.Fatalf("not quiet past the failed write: %v", f.vals)
	}
	// Both levels at their minimum: safe mode goes OFF (its fixed -18 dB is louder than that), and last.
	f = newFakeMaxAmp()
	if err := cronosAmpQuietNow(f); err != nil {
		t.Fatal(err)
	}
	want := []string{"Digital Volume=0", "Speaker Volume=0", "Safe Mode Switch=0"}
	if fmt.Sprint(f.writes) != fmt.Sprint(want) {
		t.Fatalf("writes %v, want %v", f.writes, want)
	}
	// Digital Volume would not move: safe mode on.
	f = newFakeMaxAmp()
	f.stuck = "Digital Volume"
	if err := cronosAmpQuietNow(f); err == nil || f.vals["Safe Mode Switch"] != 1 {
		t.Fatalf("stuck digital: err %v, safe mode %d", err, f.vals["Safe Mode Switch"])
	}
	// Not a MAX98396 card: nothing written.
	f = newFakeMaxAmp()
	f.missing = "Safe Mode Switch"
	if err := cronosAmpQuietNow(f); !errors.Is(err, errAmpUnsupported) || len(f.writes) != 0 {
		t.Fatalf("no MAX98396: err %v, writes %v", err, f.writes)
	}
}

// A level that reads back no values is not a level checked: set and check both fail.
func TestCronosAmpEmptyReadbackFails(t *testing.T) {
	for _, name := range []string{"Speaker Volume", "Safe Mode Switch"} {
		f := newFakeMaxAmp()
		f.empty = name
		if err := cronosAmpSet(f, cronosAmpDigital); err == nil {
			t.Errorf("%s: cronosAmpSet passed on an empty readback", name)
		}
		g := newFakeMaxAmp()
		if err := cronosAmpSet(g, cronosAmpDigital); err != nil {
			t.Fatal(err)
		}
		g.empty = name
		if err := cronosAmpCheck(g, cronosAmpDigital); err == nil {
			t.Errorf("%s: cronosAmpCheck passed on an empty readback", name)
		}
	}
}

// fakeTASAmp is a cronos TAS5805M mixer: only the driver's gain control, 110 = 0 dB.
type fakeTASAmp struct {
	vals    map[string]uint32
	ctl     alsa.Control
	writes  []string
	findErr error
	stuck   bool
}

func newFakeTASAmp() *fakeTASAmp {
	return &fakeTASAmp{vals: map[string]uint32{gainControl: 104},
		ctl: alsa.Control{Name: gainControl, Type: alsa.TypeInteger, Count: 1, Min: 0, Max: 158, Step: 1}}
}

func (f *fakeTASAmp) Find(name string) (alsa.Control, error) {
	if f.findErr != nil {
		return alsa.Control{}, f.findErr
	}
	if name != gainControl {
		return alsa.Control{}, fmt.Errorf("%w named %q", alsa.ErrNoControl, name)
	}
	return f.ctl, nil
}

func (f *fakeTASAmp) Get(c alsa.Control) ([]uint32, error) { return []uint32{f.vals[c.Name]}, nil }

func (f *fakeTASAmp) Set(c alsa.Control, v uint32) error {
	f.writes = append(f.writes, fmt.Sprintf("%s=%d", c.Name, v))
	if !f.stuck {
		f.vals[c.Name] = v
	}
	return nil
}

func TestCronosTAS5805M(t *testing.T) {
	// The MAX98396 setup says unsupported and writes nothing; the TAS5805M setup writes 0 dB and reads it back.
	f := newFakeTASAmp()
	if err := cronosAmpSet(f, cronosAmpDigital); !errors.Is(err, errAmpUnsupported) || len(f.writes) != 0 {
		t.Fatalf("MAX98396 setup on a TAS5805M card: err %v, writes %v", err, f.writes)
	}
	if err := cronosTASSet(f); err != nil || f.vals[gainControl] != gainUnity {
		t.Fatalf("TAS5805M setup: err %v, value %d", err, f.vals[gainControl])
	}
	if want := []string{gainControl + "=110"}; fmt.Sprint(f.writes) != fmt.Sprint(want) {
		t.Fatalf("writes %v, want %v", f.writes, want)
	}
	// A write that does not stick is an error (retried), not silence for good.
	f = newFakeTASAmp()
	f.stuck = true
	if err := cronosTASSet(f); err == nil || errors.Is(err, errAmpUnsupported) {
		t.Fatalf("a stuck gain: err %v", err)
	}
	// A control of another shape (not the TAS5805M's scale) is unsupported, and nothing is written.
	f = newFakeTASAmp()
	f.ctl.Max = 100
	if err := cronosTASSet(f); !errors.Is(err, errAmpUnsupported) || len(f.writes) != 0 {
		t.Fatalf("another scale: err %v, writes %v", err, f.writes)
	}
	// Neither amplifier: unsupported, nothing written.
	m := newFakeMaxAmp()
	m.missing = "Safe Mode Switch"
	if err := cronosTASSet(m); !errors.Is(err, errAmpUnsupported) || len(m.writes) != 0 {
		t.Fatalf("no amplifier: err %v, writes %v", err, m.writes)
	}
	// A mixer that cannot be read says nothing about the board: an error to retry, not unsupported.
	f = newFakeTASAmp()
	f.findErr = errors.New("ioctl failed")
	if err := cronosTASSet(f); err == nil || errors.Is(err, errAmpUnsupported) {
		t.Fatalf("unreadable mixer: err %v", err)
	}
	// The quiet path leaves a TAS5805M card alone.
	f = newFakeTASAmp()
	if err := cronosAmpQuietNow(f); !errors.Is(err, errAmpUnsupported) || len(f.writes) != 0 {
		t.Fatalf("quiet on TAS5805M: err %v, writes %v", err, f.writes)
	}
}
