//go:build !dot && !spot && !panel

package mic

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fakeADC struct {
	got    []byte
	failAt int // the write that fails, from 1; 0: none
	n      int
}

func (f *fakeADC) WriteReg(r, v uint8) error {
	f.n++
	if f.n == f.failAt {
		return errors.New("no answer")
	}
	f.got = append(f.got, r, v)
	return nil
}
func (f *fakeADC) Close() error { return nil }

// ivyBench stands in for the converter, its table and the pins, whose controller starts at base 387.
func ivyBench(t *testing.T, table []byte) (*fakeADC, string) {
	t.Helper()
	tp, gp, open, pin := ivyTablePath, ivyGPIO, ivyOpenADC, ivyMicPin
	t.Cleanup(func() { ivyTablePath, ivyGPIO, ivyOpenADC, ivyMicPin = tp, gp, open, pin })
	d := t.TempDir()
	for name, v := range map[string]string{
		"gpiochip380/label": "mt6392-pinctrl\n", "gpiochip380/base": "380\n",
		"gpiochip387/label": "1000b000.pinctrl\n", "gpiochip387/base": "387\n",
		"gpio406/direction": "in\n",
	} {
		p := filepath.Join(d, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(v), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ivyGPIO, ivyTablePath = d, filepath.Join(d, "mic_init.bin")
	if table != nil {
		if err := os.WriteFile(ivyTablePath, table, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	adc := &fakeADC{}
	ivyOpenADC = func() (ivyRegs, error) { return adc, nil }
	return adc, filepath.Join(d, "gpio406", "direction")
}

func TestIvyWake(t *testing.T) {
	adc, dir := ivyBench(t, []byte{0, 0, 1, 1, 0x52, 0})
	if err := ivyWake(); err != nil {
		t.Fatal(err)
	}
	if string(adc.got) != string([]byte{0, 0, 1, 1, 0x52, 0}) {
		t.Errorf("wrote % x", adc.got)
	}
	if b, _ := os.ReadFile(dir); string(b) != "high" {
		t.Errorf("reset pin left %q, want high", b)
	}
}

// A write that fails ends the setup there, with the converter back in reset.
func TestIvyWakeStopsAtAFailedWrite(t *testing.T) {
	adc, dir := ivyBench(t, []byte{0, 0, 1, 1, 0x52, 0})
	adc.failAt = 2
	if err := ivyWake(); err == nil || !strings.Contains(err.Error(), "write 2 of 3") {
		t.Fatalf("err = %v", err)
	}
	if adc.n != 2 {
		t.Errorf("%d writes tried, want 2", adc.n)
	}
	if b, _ := os.ReadFile(dir); string(b) != "low" {
		t.Errorf("reset pin left %q, want low", b)
	}
}

// Without the unit's own table, or with a file that is not one, nothing is driven or written.
func TestIvyWakeNeedsTheTable(t *testing.T) {
	for _, table := range [][]byte{nil, {}, {0, 0, 1}, make([]byte, ivyTableBytes+2)} {
		adc, dir := ivyBench(t, table)
		if err := ivyWake(); err == nil {
			t.Errorf("%d bytes: no error", len(table))
		}
		if b, _ := os.ReadFile(dir); adc.n != 0 || string(b) != "in\n" {
			t.Errorf("%d bytes: %d writes, pin %q", len(table), adc.n, b)
		}
	}
}

// A controller that is not where it is expected is not guessed at.
func TestIvyWakeNeedsTheSoCsPins(t *testing.T) {
	adc, dir := ivyBench(t, []byte{0, 0})
	if err := os.WriteFile(filepath.Join(ivyGPIO, "gpiochip387", "label"), []byte("another\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ivyWake(); err == nil || adc.n != 0 {
		t.Errorf("err %v, %d writes", err, adc.n)
	}
	if b, _ := os.ReadFile(dir); string(b) != "in\n" {
		t.Errorf("pin driven: %q", b)
	}
}

func TestSilenceWatch(t *testing.T) {
	ivyBench(t, nil)
	on := true
	ivyMicPin = func() (bool, error) { return on, nil }
	now, wakes := time.Unix(1000, 0), 0
	w := &silenceWatch{now: func() time.Time { return now }, wake: func() error { wakes++; return nil },
		spawn: func(f func()) { f() }}
	run := func(d time.Duration, pcm []byte) {
		for end := now.Add(d); now.Before(end); now = now.Add(10 * time.Millisecond) {
			w.heard(pcm)
		}
	}
	dead, live := make([]byte, 1920), append(make([]byte, 1919), 1)
	expect := func(what string, n int) {
		t.Helper()
		if wakes != n {
			t.Fatalf("%s: %d wakes, want %d", what, wakes, n)
		}
	}
	run(10*time.Second, live)
	expect("live", 0)
	on = false
	run(time.Minute, dead)
	expect("switched off", 0)
	on = true
	run(time.Second, dead)
	run(time.Second, live)
	expect("back by itself", 0)
	on = false
	run(time.Minute, dead)
	on = true
	run(10*time.Minute, dead)
	expect("dead after an unmute: once, never a loop", 1)
	run(time.Second, live)
	run(10*time.Second, dead)
	expect("dead again after sound", 2)
	on = false
	run(time.Second, dead)
	on = true
	run(10*time.Second, dead)
	expect("dead after the next unmute", 3)
}

// The display's frame: S16_LE pairs at 48 kHz, each microphone at its own full level in the 16 kHz frame.
func TestIvyKernelKeepsBothMicrophones(t *testing.T) {
	k := ivyKernel
	k.heard, k.before = nil, nil
	c := newPairedCaptureFor(&k, 48000)
	const frames = 1600
	in := make([]byte, frames*3*4)
	for i := 0; i < len(in); i += 4 {
		in[i], in[i+1] = 0x00, 0x40   // half scale
		in[i+2], in[i+3] = 0x00, 0xe0 // a quarter, the other way
	}
	out := make([]byte, frames*Channels*Bits/8)
	c.convert(out, in, nil)
	last := out[(frames-1)*Channels*3:]
	s24 := func(b []byte) float64 {
		return float64(int32(uint32(b[0])<<8|uint32(b[1])<<16|uint32(b[2])<<24)>>8) / (1 << 23)
	}
	if l, r := s24(last), s24(last[3:]); l < 0.495 || l > 0.505 || r < -0.255 || r > -0.245 {
		t.Errorf("microphones read %.3f and %.3f, want 0.5 and -0.25", l, r)
	}
}
