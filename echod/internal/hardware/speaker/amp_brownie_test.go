//go:build dot && cannoli && brownie && !laser

package speaker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/lib/alsa"
)

// fakeAmp is the amplifier's registers as the tests see them: the page and the book it is on, and on
// page 0 of book 0 what was written to DEVICE_CTRL_2, in order, with POWER_STATE following the state
// asked for unless stuck. The book is read and written on page 0 alone, and a write to the state's
// register on another page goes nowhere, as on the chip. driver, where set, is the kernel driver
// writing in between: called after each write of the state that landed, with how many have.
type fakeAmp struct {
	page, book uint8
	regs       map[uint8]uint8
	writes     []uint8
	stuck      bool
	driver     func(f *fakeAmp, writes int)
}

func (f *fakeAmp) ReadReg(reg uint8) (uint8, error) {
	switch {
	case reg == ampPage:
		return f.page, nil
	case f.page != 0:
		return 0, nil
	case reg == ampBook:
		return f.book, nil
	case f.book != 0:
		return 0, nil
	}
	return f.regs[reg], nil
}

func (f *fakeAmp) WriteReg(reg, val uint8) error {
	switch {
	case reg == ampPage:
		f.page = val
	case f.page != 0:
	case reg == ampBook:
		f.book = val
	case f.book != 0:
	default:
		f.regs[reg] = val
		if reg == ampCtrl2 {
			f.writes = append(f.writes, val)
			if !f.stuck {
				f.regs[ampPowerState] = val & ampStateMask
			}
			if f.driver != nil {
				f.driver(f, len(f.writes))
			}
		}
	}
	return nil
}

// Both ways go through Hi-Z, the register's other bits are kept, and an amplifier already where it is
// asked to be is not touched.
func TestAmpSetState(t *testing.T) {
	a := &fakeAmp{regs: map[uint8]uint8{ampCtrl2: 0x08 | ampPlay, ampPowerState: ampPlay}}
	if err := ampSetState(a, true); err != nil || len(a.writes) != 0 {
		t.Errorf("a playing amplifier asked to play: err %v, writes %#v", err, a.writes)
	}
	if err := ampSetState(a, false); err != nil {
		t.Fatal(err)
	}
	if want := []uint8{0x08 | ampHiZ, 0x08 | ampDeepSleep}; !reflect.DeepEqual(a.writes, want) {
		t.Errorf("to sleep: wrote %#v, want %#v", a.writes, want)
	}
	a.writes = nil
	if err := ampSetState(a, false); err != nil || len(a.writes) != 0 {
		t.Errorf("a sleeping amplifier asked to sleep: err %v, writes %#v", err, a.writes)
	}
	if err := ampSetState(a, true); err != nil {
		t.Fatal(err)
	}
	if want := []uint8{0x08 | ampHiZ, 0x08 | ampPlay}; !reflect.DeepEqual(a.writes, want) {
		t.Errorf("to play: wrote %#v, want %#v", a.writes, want)
	}
}

// The driver leaves the amplifier on the volume's page: the state is written on its own, and the
// driver's page is put back, also after a wake that failed. An amplifier that never reports Play is an
// error, so the gate tries the wake again (ampWake).
func TestAmpSetStateOnTheDriversPage(t *testing.T) {
	a := &fakeAmp{page: 0x2a, book: 0x8c, regs: map[uint8]uint8{ampCtrl2: ampPlay, ampPowerState: ampPlay}}
	if err := ampSetState(a, false); err != nil {
		t.Fatal(err)
	}
	if want := []uint8{ampHiZ, ampDeepSleep}; !reflect.DeepEqual(a.writes, want) {
		t.Errorf("to sleep: wrote %#v, want %#v", a.writes, want)
	}
	if a.page != 0x2a || a.book != 0x8c {
		t.Errorf("left on book %#02x page %#02x", a.book, a.page)
	}
	a.stuck = true
	if err := ampSetState(a, true); err == nil {
		t.Error("an amplifier that stayed asleep counted as playing")
	}
	if a.page != 0x2a || a.book != 0x8c {
		t.Errorf("after a wake that failed: left on book %#02x page %#02x", a.book, a.page)
	}
}

// The 4.9 board's gate is the state alone (nothing for the mixer either way), while mainline 6.18
// (arm64) disables the raw I2C idle gate so userspace never races tas5805m.c's trigger workqueue.
func TestBrownieIdleGate(t *testing.T) {
	oldGlob := brownieMAX98396Glob
	oldArch := brownieArch
	t.Cleanup(func() {
		brownieMAX98396Glob = oldGlob
		brownieArch = oldArch
	})
	brownieMAX98396Glob = filepath.Join(t.TempDir(), "max98396", "[0-9]*-*")

	brownieArch = "arm"
	g := brownieIdleGate()
	if g == nil || g.state == nil {
		t.Fatal("no idle gate on 4.9 arm TAS5805M brownie")
	}
	if seq := g.sleep(); len(seq) != 0 {
		t.Errorf("sleep writes the mixer: %+v", seq)
	}
	if on, unmute := g.wake(true); len(on) != 0 || len(unmute) != 0 {
		t.Errorf("wake writes the mixer: on %+v, unmute %+v", on, unmute)
	}

	brownieArch = "arm64"
	if g64 := brownieIdleGate(); g64 != nil {
		t.Fatalf("mainline 6.18 arm64 brownie returned non-nil idle gate: %+v", g64)
	}
	var amp tas5805m
	if err := amp.set(false); err != nil {
		t.Errorf("tas5805m.set(false) on arm64 returned %v, want nil", err)
	}
	if err := amp.set(true); err != nil {
		t.Errorf("tas5805m.set(true) on arm64 returned %v, want nil", err)
	}
}

// The driver selecting its own page between a write of the state and the next one is caught: the
// change fails, so the gate does not count it made, and the driver's page is left as it is now rather
// than put back to the one it had before.
func TestAmpSetStateCatchesTheDriversPage(t *testing.T) {
	a := &fakeAmp{page: 0x10, book: 0x8c, regs: map[uint8]uint8{ampCtrl2: ampPlay, ampPowerState: ampPlay}}
	a.driver = func(f *fakeAmp, writes int) {
		if writes == 1 {
			f.book, f.page = 0x8c, 0x2a
		}
	}
	err := ampSetState(a, false)
	if !errors.Is(err, errAmpMoved) {
		t.Fatalf("the page moved under the sleep: err %v", err)
	}
	if want := []uint8{ampHiZ}; !reflect.DeepEqual(a.writes, want) {
		t.Errorf("wrote %#v after the page moved, want %#v", a.writes, want)
	}
	if a.page != 0x2a || a.book != 0x8c {
		t.Errorf("the driver's page was not left alone: book %#02x page %#02x", a.book, a.page)
	}

	// The same on the way to Play, the page moving after the last write.
	a = &fakeAmp{regs: map[uint8]uint8{ampCtrl2: ampDeepSleep, ampPowerState: ampDeepSleep}}
	a.driver = func(f *fakeAmp, writes int) {
		if writes == 2 {
			f.page = 0x2a
		}
	}
	if err := ampSetState(a, true); !errors.Is(err, errAmpMoved) {
		t.Errorf("the page moved under the wake: err %v", err)
	}
}

// The driver writing the state itself, on page 0, between this write and its read back is caught too,
// and there the page is the one to put back.
func TestAmpSetStateCatchesTheDriversState(t *testing.T) {
	a := &fakeAmp{page: 0x2a, book: 0x8c, regs: map[uint8]uint8{ampCtrl2: ampPlay, ampPowerState: ampPlay}}
	a.driver = func(f *fakeAmp, writes int) {
		if writes == 2 {
			f.regs[ampCtrl2] = ampPlay // a stream starting
		}
	}
	err := ampSetState(a, false)
	if err == nil || errors.Is(err, errAmpMoved) {
		t.Fatalf("the driver's Play under the sleep: err %v", err)
	}
	if a.page != 0x2a || a.book != 0x8c {
		t.Errorf("left on book %#02x page %#02x", a.book, a.page)
	}
}

// Runtime amplifier detection uses bound sysfs I2C devices: TAS5805M units keep the I2C idle gate
// even when the max98396 driver is compiled into the kernel, while MAX98396 units disable the gate
// and skip raw TAS5805M I2C writes.
func TestBrownieAmpRevisionFromSysfs(t *testing.T) {
	old := brownieMAX98396Glob
	oldArch := brownieArch
	t.Cleanup(func() {
		brownieMAX98396Glob = old
		brownieArch = oldArch
	})
	brownieArch = "arm"

	t.Run("tas5805m_no_driver_dir", func(t *testing.T) {
		brownieMAX98396Glob = filepath.Join(t.TempDir(), "max98396", "[0-9]*-*")
		if brownieMAX98396() {
			t.Fatal("detected MAX98396 when driver directory does not exist")
		}
		g := brownieIdleGate()
		if g == nil || g.state == nil {
			t.Fatal("TAS5805M revision lost its idle gate")
		}
	})

	t.Run("tas5805m_driver_unbound", func(t *testing.T) {
		dir := t.TempDir()
		for _, attr := range []string{"bind", "unbind", "uevent", "module"} {
			if err := os.WriteFile(filepath.Join(dir, attr), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		brownieMAX98396Glob = filepath.Join(dir, "[0-9]*-*")
		if brownieMAX98396() {
			t.Fatal("detected MAX98396 when only driver attributes exist")
		}
		g := brownieIdleGate()
		if g == nil || g.state == nil {
			t.Fatal("TAS5805M revision with unbound max98396 driver lost its idle gate")
		}
	})

	t.Run("max98396_bound_0_003d", func(t *testing.T) {
		dir := t.TempDir()
		for _, attr := range []string{"bind", "unbind", "uevent"} {
			if err := os.WriteFile(filepath.Join(dir, attr), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Mkdir(filepath.Join(dir, "0-003d"), 0o755); err != nil {
			t.Fatal(err)
		}
		brownieMAX98396Glob = filepath.Join(dir, "[0-9]*-*")
		if !brownieMAX98396() {
			t.Fatal("failed to detect bound MAX98396 at 0-003d")
		}
		if g := brownieIdleGate(); g != nil {
			t.Errorf("MAX98396 revision got non-nil idle gate: %+v", g)
		}
		var amp tas5805m
		if err := amp.set(false); err != nil {
			t.Errorf("tas5805m.set(false) on MAX98396 returned %v, want nil", err)
		}
		if err := amp.set(true); err != nil {
			t.Errorf("tas5805m.set(true) on MAX98396 returned %v, want nil", err)
		}
	})
}

// fakeBrownieMixer implements both kctlMixer and ampMixer for end-to-end brownie speaker tests,
// recording every write and readback in exact order along with optional faults.
type fakeBrownieMixer struct {
	vals    map[string]uint32
	maxVals map[string]int64
	ops     []string
	found   []string
	missing map[string]bool
	stuck   map[string]bool
	setErr  map[string]bool
	getErr  map[string]bool
	empty   map[string]bool
}

func newFakeBrownieMAX98396Mixer() *fakeBrownieMixer {
	return &fakeBrownieMixer{
		vals: map[string]uint32{
			"O04 I40 Switch":      0,
			"O05 I41 Switch":      0,
			"O04 I20 Switch":      1,
			"O05 I21 Switch":      1,
			"Speaker Safe Mode A": 1,
			"Speaker Volume A":    17,
			"Digital Volume A":    127,
			"DC Blocker Switch A": 0,
			"Ramp Up Switch A":    0,
		},
		maxVals: map[string]int64{
			"O04 I40 Switch":      1,
			"O05 I41 Switch":      1,
			"O04 I20 Switch":      1,
			"O05 I21 Switch":      1,
			"Speaker Safe Mode A": 1,
			"Speaker Volume A":    17,
			"Digital Volume A":    127,
			"DC Blocker Switch A": 1,
			"Ramp Up Switch A":    1,
		},
		missing: map[string]bool{},
		stuck:   map[string]bool{},
		setErr:  map[string]bool{},
		getErr:  map[string]bool{},
		empty:   map[string]bool{},
	}
}

func newFakeBrownieTAS5805MMixer() *fakeBrownieMixer {
	return &fakeBrownieMixer{
		vals: map[string]uint32{
			"O04 I40 Switch":                    0,
			"O05 I41 Switch":                    0,
			"O04 I20 Switch":                    1,
			"O05 I21 Switch":                    1,
			"Master TAS5805m Playback Volume A": 110,
		},
		maxVals: map[string]int64{
			"O04 I40 Switch":                    1,
			"O05 I41 Switch":                    1,
			"O04 I20 Switch":                    1,
			"O05 I21 Switch":                    1,
			"Master TAS5805m Playback Volume A": 255,
		},
		missing: map[string]bool{},
		stuck:   map[string]bool{},
		setErr:  map[string]bool{},
		getErr:  map[string]bool{},
		empty:   map[string]bool{},
	}
}

func (f *fakeBrownieMixer) Find(name string) (alsa.Control, error) {
	f.found = append(f.found, name)
	if f.missing[name] {
		return alsa.Control{}, fmt.Errorf("%w named %q", alsa.ErrNoControl, name)
	}
	if _, ok := f.vals[name]; !ok {
		return alsa.Control{}, fmt.Errorf("%w named %q", alsa.ErrNoControl, name)
	}
	return alsa.Control{Name: name, Count: 1, Max: f.maxVals[name]}, nil
}

func (f *fakeBrownieMixer) Get(c alsa.Control) ([]uint32, error) {
	if f.getErr[c.Name] {
		return nil, fmt.Errorf("read %q failed", c.Name)
	}
	if f.empty[c.Name] {
		f.ops = append(f.ops, fmt.Sprintf("get %s=[]", c.Name))
		return nil, nil
	}
	v := f.vals[c.Name]
	f.ops = append(f.ops, fmt.Sprintf("get %s=%d", c.Name, v))
	return []uint32{v}, nil
}

func (f *fakeBrownieMixer) Set(c alsa.Control, v uint32) error {
	f.ops = append(f.ops, fmt.Sprintf("set %s=%d", c.Name, v))
	if f.setErr[c.Name] {
		return fmt.Errorf("write %q failed", c.Name)
	}
	if maxVal, ok := f.maxVals[c.Name]; ok && int64(v) > maxVal {
		return fmt.Errorf("%s: value %d exceeds max %d", c.Name, v, maxVal)
	}
	if !f.stuck[c.Name] {
		f.vals[c.Name] = v
	}
	return nil
}

func (f *fakeBrownieMixer) SetInt(name string, v uint32) error {
	c, err := f.Find(name)
	if err != nil {
		return err
	}
	return f.Set(c, v)
}

func (f *fakeBrownieMixer) SetEnum(name, _ string) error {
	_, err := f.Find(name)
	return err
}

func (f *fakeBrownieMixer) SetBytes(name string, _ []byte) error {
	_, err := f.Find(name)
	return err
}

type fakeBrowniePlayback struct {
	writes int
	closed bool
}

func (f *fakeBrowniePlayback) Write(b []byte) (int, error) {
	f.writes++
	return len(b), nil
}

func (*fakeBrowniePlayback) Delay() (int, error) { return 0, errors.New("fake") }

func (f *fakeBrowniePlayback) Close() error {
	f.closed = true
	return nil
}

func withBrownieRevision(t *testing.T, max98396 bool) {
	t.Helper()
	old := brownieMAX98396Glob
	t.Cleanup(func() { brownieMAX98396Glob = old })

	dir := t.TempDir()
	if max98396 {
		if err := os.Mkdir(filepath.Join(dir, "0-003d"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	brownieMAX98396Glob = filepath.Join(dir, "[0-9]*-*")
}

func withFakeBrownieMixer(t *testing.T, m *fakeBrownieMixer) {
	t.Helper()
	oldAmp, oldKctl := heldAmpMixer, heldKctlMixer
	t.Cleanup(func() {
		heldAmpMixer = oldAmp
		heldKctlMixer = oldKctl
	})
	heldAmpMixer = func(p *Player) ampMixer {
		if pb, _ := p.device(); pb != nil {
			return m
		}
		return nil
	}
	heldKctlMixer = func(p *Player) kctlMixer {
		if pb, _ := p.device(); pb != nil {
			return m
		}
		return nil
	}
}

func wantBrownieMAX98396OpenOps() []string {
	// On 6.18 DL2's routes are in the init and the speaker's path; on 4.9 they are the stream's (formatFor).
	routes := byKernel([]string{"set O04 I40 Switch=1", "set O05 I41 Switch=1"}, nil)
	return slices.Concat(routes, []string{
		"set O04 I20 Switch=0",
		"set O05 I21 Switch=0",
		"set Speaker Safe Mode A=1", // quiet on open (initializeMixer)
		"get Speaker Safe Mode A=1",
		"set Speaker Safe Mode A=1", // setup engages and sees the cap before any level
		"get Speaker Safe Mode A=1",
		"set Speaker Volume A=11",
		"set Digital Volume A=126",
		"set DC Blocker Switch A=1",
		"set Ramp Up Switch A=1",
		"get Speaker Volume A=11",
		"get Digital Volume A=126",
		"get DC Blocker Switch A=1",
		"get Ramp Up Switch A=1",
		"set Speaker Safe Mode A=0",
		"get Speaker Safe Mode A=0",
	}, routes)
}

// (a) Normal open on a MAX98396 Echo Dot 4th gen writes the stock speaker-maxim levels, reads each
// back, and clears "Speaker Safe Mode A" only after every level verified, in that order.
func TestBrownieMAX98396NormalOpen(t *testing.T) {
	withBrownieRevision(t, true)
	m := newFakeBrownieMAX98396Mixer()
	withFakeBrownieMixer(t, m)

	p := New()
	p.pb = &fakeBrowniePlayback{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := p.Run(ctx); err != nil {
		t.Fatalf("Run failed on normal MAX98396 open: %v", err)
	}

	if want := wantBrownieMAX98396OpenOps(); !reflect.DeepEqual(m.ops, want) {
		t.Fatalf("ops =\n%v\nwant\n%v", m.ops, want)
	}
	if m.vals["Speaker Volume A"] != 11 ||
		m.vals["Digital Volume A"] != 126 ||
		m.vals["DC Blocker Switch A"] != 1 ||
		m.vals["Ramp Up Switch A"] != 1 ||
		m.vals["Speaker Safe Mode A"] != 0 {
		t.Fatalf("unexpected final mixer values: %+v", m.vals)
	}
}

// (b) Missing Speaker Volume A (or any required MAX98396 control) leaves safe mode on and fails open
// so playback stays silent.
func TestBrownieMAX98396MissingControlStaysSafe(t *testing.T) {
	for _, missing := range []string{
		"Speaker Volume A",
		"Digital Volume A",
		"DC Blocker Switch A",
		"Ramp Up Switch A",
		"Speaker Safe Mode A",
	} {
		t.Run(missing, func(t *testing.T) {
			withBrownieRevision(t, true)
			m := newFakeBrownieMAX98396Mixer()
			m.missing[missing] = true
			withFakeBrownieMixer(t, m)

			p := New()
			pb := &fakeBrowniePlayback{}
			p.pb = pb
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			if err := p.Run(ctx); err == nil {
				t.Fatalf("Run succeeded with missing %q", missing)
			}
			if pb.writes != 0 {
				t.Errorf("playback wrote %d times after missing %q", pb.writes, missing)
			}
			if m.vals["Speaker Safe Mode A"] != 1 {
				t.Errorf("Speaker Safe Mode A = %d, want 1", m.vals["Speaker Safe Mode A"])
			}
			if slices.Contains(m.ops, "set Speaker Safe Mode A=0") {
				t.Errorf("Speaker Safe Mode A was cleared despite missing %q: %v", missing, m.ops)
			}
		})
	}
}

// (c) A stuck write (readback differs), empty readback, or write error leaves safe mode on (or sets
// it back to 1) and fails open so playback stays silent.
func TestBrownieMAX98396StuckWriteStaysSafe(t *testing.T) {
	cases := []struct {
		name  string
		setup func(m *fakeBrownieMixer)
	}{
		{
			name:  "stuck_speaker_volume",
			setup: func(m *fakeBrownieMixer) { m.stuck["Speaker Volume A"] = true },
		},
		{
			name:  "stuck_digital_volume",
			setup: func(m *fakeBrownieMixer) { m.stuck["Digital Volume A"] = true },
		},
		{
			name:  "stuck_dc_blocker",
			setup: func(m *fakeBrownieMixer) { m.stuck["DC Blocker Switch A"] = true },
		},
		{
			name:  "stuck_ramp_up",
			setup: func(m *fakeBrownieMixer) { m.stuck["Ramp Up Switch A"] = true },
		},
		{
			name:  "empty_readback",
			setup: func(m *fakeBrownieMixer) { m.empty["Speaker Volume A"] = true },
		},
		{
			name:  "write_error",
			setup: func(m *fakeBrownieMixer) { m.setErr["Speaker Volume A"] = true },
		},
		{
			name: "stuck_starting_with_safe_mode_off",
			setup: func(m *fakeBrownieMixer) {
				m.vals["Speaker Safe Mode A"] = 0
				m.stuck["Speaker Volume A"] = true
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withBrownieRevision(t, true)
			m := newFakeBrownieMAX98396Mixer()
			tc.setup(m)
			withFakeBrownieMixer(t, m)

			p := New()
			pb := &fakeBrowniePlayback{}
			p.pb = pb
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			if err := p.Run(ctx); err == nil {
				t.Fatalf("Run succeeded for %s", tc.name)
			}
			if pb.writes != 0 {
				t.Errorf("playback wrote %d times for %s", pb.writes, tc.name)
			}
			if m.vals["Speaker Safe Mode A"] != 1 {
				t.Errorf("Speaker Safe Mode A = %d, want 1", m.vals["Speaker Safe Mode A"])
			}
			if slices.Contains(m.ops, "set Speaker Safe Mode A=0") {
				t.Errorf("Speaker Safe Mode A was cleared for %s: %v", tc.name, m.ops)
			}
		})
	}

	t.Run("safe_mode_stuck_at_0", func(t *testing.T) {
		withBrownieRevision(t, true)
		m := newFakeBrownieMAX98396Mixer()
		m.vals["Speaker Safe Mode A"] = 0
		m.stuck["Speaker Safe Mode A"] = true
		withFakeBrownieMixer(t, m)

		p := New()
		pb := &fakeBrowniePlayback{}
		p.pb = pb
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := p.Run(ctx); err == nil {
			t.Fatal("Run succeeded with safe mode stuck at 0")
		}
		if pb.writes != 0 {
			t.Errorf("playback wrote %d times with safe mode stuck at 0", pb.writes)
		}
		for _, op := range m.ops {
			if strings.HasPrefix(op, "set Speaker Volume A") || strings.HasPrefix(op, "set Digital Volume A") {
				t.Errorf("a level was written with the cap not engaged: %v", m.ops)
				break
			}
		}
	})

	t.Run("stuck_safe_mode_clear", func(t *testing.T) {
		withBrownieRevision(t, true)
		m := newFakeBrownieMAX98396Mixer()
		m.stuck["Speaker Safe Mode A"] = true
		withFakeBrownieMixer(t, m)

		p := New()
		p.pb = &fakeBrowniePlayback{}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := p.Run(ctx); err == nil {
			t.Fatal("Run succeeded when Speaker Safe Mode A stayed 1")
		}
		if m.vals["Speaker Safe Mode A"] != 1 {
			t.Errorf("Speaker Safe Mode A = %d, want 1", m.vals["Speaker Safe Mode A"])
		}
	})
}

// (d) Close never clears Speaker Safe Mode A, both after a normal open and after a failed open.
func TestBrownieMAX98396CloseDoesNotClearSafeMode(t *testing.T) {
	t.Run("after_normal_open", func(t *testing.T) {
		withBrownieRevision(t, true)
		m := newFakeBrownieMAX98396Mixer()
		withFakeBrownieMixer(t, m)

		p := New()
		pb := &fakeBrowniePlayback{}
		p.pb = pb
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := p.Run(ctx); err != nil {
			t.Fatal(err)
		}
		if m.vals["Speaker Safe Mode A"] != 0 {
			t.Fatalf("precondition: Speaker Safe Mode A = %d, want 0", m.vals["Speaker Safe Mode A"])
		}

		m.ops = nil
		if err := p.Close(); err != nil {
			t.Fatalf("Close failed: %v", err)
		}
		if !pb.closed {
			t.Error("Close did not close playback")
		}
		if slices.Contains(m.ops, "set Speaker Safe Mode A=0") {
			t.Errorf("Close cleared Speaker Safe Mode A: %v", m.ops)
		}
		if m.vals["Speaker Safe Mode A"] != 1 {
			t.Errorf("Speaker Safe Mode A after Close = %d, want 1", m.vals["Speaker Safe Mode A"])
		}
	})

	t.Run("after_failed_open", func(t *testing.T) {
		withBrownieRevision(t, true)
		m := newFakeBrownieMAX98396Mixer()
		m.missing["Speaker Volume A"] = true
		withFakeBrownieMixer(t, m)

		p := New()
		p.pb = &fakeBrowniePlayback{}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := p.Run(ctx); err == nil {
			t.Fatal("expected failed open with missing Speaker Volume A")
		}

		m.ops = nil
		if err := p.Close(); err != nil {
			t.Fatalf("Close failed: %v", err)
		}
		if slices.Contains(m.ops, "set Speaker Safe Mode A=0") {
			t.Errorf("Close cleared Speaker Safe Mode A after failed open: %v", m.ops)
		}
		if m.vals["Speaker Safe Mode A"] != 1 {
			t.Errorf("Speaker Safe Mode A after Close = %d, want 1", m.vals["Speaker Safe Mode A"])
		}
	})
}

// (e) Reopen after Close and Player.Reopen both repeat the full set + readback + clear sequence.
func TestBrownieMAX98396ReopenRepeatsSequence(t *testing.T) {
	withBrownieRevision(t, true)
	m := newFakeBrownieMAX98396Mixer()
	withFakeBrownieMixer(t, m)

	p := New()
	p.pb = &fakeBrowniePlayback{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := p.Run(ctx); err != nil {
		t.Fatalf("first Run failed: %v", err)
	}
	if err := p.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if m.vals["Speaker Safe Mode A"] != 1 {
		t.Fatalf("Speaker Safe Mode A after Close = %d, want 1", m.vals["Speaker Safe Mode A"])
	}

	// Simulate register drift while closed, then reopen and run again.
	m.vals["Speaker Volume A"] = 17
	m.vals["Digital Volume A"] = 127
	m.vals["DC Blocker Switch A"] = 0
	m.vals["Ramp Up Switch A"] = 0
	m.ops = nil

	p.pb = &fakeBrowniePlayback{}
	if err := p.Run(ctx); err != nil {
		t.Fatalf("second Run after Close failed: %v", err)
	}
	if want := wantBrownieMAX98396OpenOps(); !reflect.DeepEqual(m.ops, want) {
		t.Fatalf("reopen-after-close ops =\n%v\nwant\n%v", m.ops, want)
	}

	// Player.Reopen repeats the same sequence while open.
	m.vals["Speaker Volume A"] = 17
	m.vals["Digital Volume A"] = 127
	m.ops = nil
	p.Reopen()
	if want := wantBrownieMAX98396OpenOps(); !reflect.DeepEqual(m.ops, want) {
		t.Fatalf("Player.Reopen ops =\n%v\nwant\n%v", m.ops, want)
	}
	if m.vals["Speaker Safe Mode A"] != 0 {
		t.Fatalf("Speaker Safe Mode A after Reopen = %d, want 0", m.vals["Speaker Safe Mode A"])
	}

	// A failed Player.Reopen leaves safe mode on rather than clearing it.
	m.stuck["Speaker Volume A"] = true
	m.vals["Speaker Volume A"] = 17
	m.ops = nil
	p.Reopen()
	if slices.Contains(m.ops, "set Speaker Safe Mode A=0") {
		t.Errorf("failed Reopen cleared Speaker Safe Mode A: %v", m.ops)
	}
	if m.vals["Speaker Safe Mode A"] != 1 {
		t.Errorf("Speaker Safe Mode A after failed Reopen = %d, want 1", m.vals["Speaker Safe Mode A"])
	}
}

// (f) On a TAS5805M board (no bound MAX98396), Run, Reopen, and Close keep existing behavior and
// never look up, read, or write any MAX98396 control.
func TestBrownieTAS5805MUnchangedNoMAXControlsTouched(t *testing.T) {
	withBrownieRevision(t, false)
	m := newFakeBrownieTAS5805MMixer()
	withFakeBrownieMixer(t, m)

	p := New()
	p.pb = &fakeBrowniePlayback{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := p.Run(ctx); err != nil {
		t.Fatalf("Run failed on TAS5805M board: %v", err)
	}
	p.Reopen()
	if err := p.Close(); err != nil {
		t.Fatalf("Close failed on TAS5805M board: %v", err)
	}

	// On 4.9 DL2's routes are the stream's, written as it opens (formatFor), which this fake playback never does.
	routed := byKernel[uint32](1, 0)
	if m.vals["O04 I40 Switch"] != routed || m.vals["O05 I41 Switch"] != routed ||
		m.vals["O04 I20 Switch"] != 0 || m.vals["O05 I21 Switch"] != 0 {
		t.Errorf("DL2/I20/I21 switches unexpected: %+v", m.vals)
	}
	if m.vals["Master TAS5805m Playback Volume A"] != 110 {
		t.Errorf("TAS5805M volume changed: %d", m.vals["Master TAS5805m Playback Volume A"])
	}
	if slices.Contains(m.found, "Master TAS5805m Playback Volume A") {
		t.Errorf("TAS5805M volume was touched unexpectedly (found=%v, ops=%v)", m.found, m.ops)
	}
	maxControls := []string{
		"Speaker Safe Mode A",
		"Speaker Volume A",
		"Digital Volume A",
		"DC Blocker Switch A",
		"Ramp Up Switch A",
	}
	for _, ctl := range maxControls {
		if slices.Contains(m.found, ctl) {
			t.Errorf("TAS5805M board looked up MAX98396 control %q (found=%v)", ctl, m.found)
		}
	}
}

// The Dot 4's gate moves its one amplifier, at 0-002c, and no other address.
func TestTheDot4IdleGateMovesItsOneAmplifier(t *testing.T) {
	var got []uint8
	was, wasGlob := ampSetAt, brownieMAX98396Glob
	ampSetAt = func(addr uint8, play bool) error {
		got = append(got, addr)
		return nil
	}
	brownieMAX98396Glob = filepath.Join(t.TempDir(), "none")
	t.Cleanup(func() { ampSetAt, brownieMAX98396Glob = was, wasGlob })
	g := brownieIdleGate()
	if g == nil || !g.set(false) || !g.set(true) {
		t.Fatal("the gate did not move the amplifier")
	}
	if !slices.Equal(got, []uint8{0x2c, 0x2c}) {
		t.Errorf("the gate wrote to %#02x", got)
	}
}
