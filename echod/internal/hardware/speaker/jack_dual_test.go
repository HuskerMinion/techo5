//go:build dot && cannoli && brownie && !laser

package speaker

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/alsa"
	"github.com/HuskerMinion/techo5/echod/internal/lib/asp"
)

type fakeJackPlayback struct {
	writeErr error
	delay    int
	writes   int
	closed   bool
}

func (f *fakeJackPlayback) Write(b []byte) (int, error) {
	f.writes++
	if f.writeErr != nil {
		return 0, f.writeErr
	}
	return len(b), nil
}
func (f *fakeJackPlayback) Delay() (int, error) { return f.delay, nil }
func (f *fakeJackPlayback) Close() error        { f.closed = true; return nil }

func TestJackDelayLine(t *testing.T) {
	var d jackDelayLine
	in := make([]byte, 4*Channels*2)
	out := make([]byte, len(in))
	for i := range 4 {
		binary.LittleEndian.PutUint16(in[i*4:], uint16(i+1))
		binary.LittleEndian.PutUint16(in[i*4+2:], uint16(i+101))
	}
	d.setDelay(0)
	d.apply(in, out)
	if !reflect.DeepEqual(out, in) {
		t.Fatalf("zero delay modified signal: %v != %v", out, in)
	}

	d.setDelay(2)
	d.apply(in, out)
	want := []int16{0, 0, 0, 0, 1, 101, 2, 102}
	for i, w := range want {
		if got := int16(binary.LittleEndian.Uint16(out[i*2:])); got != w {
			t.Fatalf("first block sample %d = %d, want %d", i, got, w)
		}
	}
	clear(in)
	d.apply(in, out)
	wantTail := []int16{3, 103, 4, 104, 0, 0, 0, 0}
	for i, w := range wantTail {
		if got := int16(binary.LittleEndian.Uint16(out[i*2:])); got != w {
			t.Fatalf("tail sample %d = %d, want %d", i, got, w)
		}
	}
}

func TestTheDot4DualPCMBothConfig(t *testing.T) {
	origArch := brownieArch
	t.Cleanup(func() { brownieArch = origArch })

	brownieArch = "arm"
	j := jackFormatFor(OutputBoth)
	if j == nil || j.device != 2 || j.rate != Rate || j.bits != Bits {
		t.Fatalf("4.9 OutputBoth jackFormatFor = %+v, want DL3 (dev 2) at 48 kHz 16-bit", j)
	}
	if jackFormatFor(OutputSpeaker) != nil || jackFormatFor(OutputHeadphone) != nil {
		t.Error("4.9 jackFormatFor should be nil outside OutputBoth")
	}
	if !reflect.DeepEqual(browniePaths49[OutputBoth], brownieJackPath49) {
		t.Errorf("4.9 OutputBoth path = %+v, want %+v", browniePaths49[OutputBoth], brownieJackPath49)
	}
	if f := formatFor(OutputBoth); f.rate != 96000 {
		t.Errorf("4.9 OutputBoth primary rate = %d, want 96000", f.rate)
	}
	for _, c := range brownieSpeakerRoute49 {
		if c.name == "O20 I20 Switch" || c.name == "O21 I21 Switch" {
			t.Errorf("brownieSpeakerRoute49 must not clear %s (would drop DL3 on DL2 reopen)", c.name)
		}
	}

	brownieArch = "arm64"
	if jackFormatFor(OutputBoth) != nil {
		t.Error("6.18 currently uses GASRC3 on DL2, so jackFormatFor should be nil")
	}
}

func TestDualJackWaitingPathGuardsUnmute(t *testing.T) {
	origArch := brownieArch
	t.Cleanup(func() { brownieArch = origArch })
	brownieArch = "arm"

	p := &Player{out: OutputBoth}
	if !p.jackWaiting() {
		t.Fatal("expected jackWaiting while dual jack stream is not open")
	}
	if got := p.activePath(OutputBoth); !reflect.DeepEqual(got, headphoneOff) {
		t.Fatalf("activePath before DL3 open = %+v, want headphoneOff", got)
	}
	p.jackDual.Store(true)
	if p.jackWaiting() {
		t.Fatal("expected jackWaiting false once dual jack stream is open")
	}
	if got := p.activePath(OutputBoth); !reflect.DeepEqual(got, p.path(OutputBoth)) {
		t.Fatalf("activePath after DL3 open = %+v, want %+v", got, p.path(OutputBoth))
	}
}

func TestDualJackFillProducesUntunedStereoAlignedToDelay(t *testing.T) {
	origArch := brownieArch
	t.Cleanup(func() { brownieArch = origArch })
	brownieArch = "arm"

	p := newTestPlayer()
	p.out = OutputBoth
	p.outNow.Store(OutputBoth)
	p.SetVolume(VolumeSteps)
	p.jackDual.Store(true)
	p.on.Store(true)

	// Attach synthetic linked tuning so willTune is true and speaker output is tuned mono.
	tun, err := asp.LoadSet(syntheticTuningDir(t), asp.Set{
		Name: "linked-dual-fixture",
		EQ:   []asp.Bucket{{UpTo: 1, Name: "EQ.cfg"}},
		MBCL: "MBCL.cfg", Taps: 1024, VendorDynamics: true, MixAfter: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	p.attachTuning(tun)
	wantFrames := int(p.tuneDelay * Rate / time.Second)
	if wantFrames <= 0 {
		t.Fatalf("expected positive tuneDelay from linked tuning, got %v", p.tuneDelay)
	}

	buf := make([]byte, period*Channels*2)
	p.pending = make([]int16, period*Channels)
	for i := range period {
		p.pending[i*2] = 4000
		p.pending[i*2+1] = -2000
	}
	p.fill(buf)
	if !p.jackFilled {
		t.Fatal("expected jackFilled in dual OutputBoth")
	}
	// First dFrames frames of jackOut should be zero-padded delay; frame dFrames should hold raw stereo.
	dFrames := p.jackDelay.frames
	if dFrames != wantFrames && dFrames != wantFrames+1 {
		t.Fatalf("unexpected jackDelay.frames=%d wantFrames=%d", dFrames, wantFrames)
	}
	for i := range dFrames {
		l := int16(binary.LittleEndian.Uint16(p.jackOut[i*4:]))
		r := int16(binary.LittleEndian.Uint16(p.jackOut[i*4+2:]))
		if l != 0 || r != 0 {
			t.Fatalf("delay frame %d = %d/%d, want 0/0 (dFrames=%d wantFrames=%d)", i, l, r, dFrames, wantFrames)
		}
	}
	off := dFrames * 4
	jl := int16(binary.LittleEndian.Uint16(p.jackOut[off:]))
	jr := int16(binary.LittleEndian.Uint16(p.jackOut[off+2:]))
	if jl != 4000 || jr != -2000 {
		t.Fatalf("jackOut frame %d = %d/%d, want raw stereo 4000/-2000 (dFrames=%d raw0=%d/%d)", dFrames, jl, jr, dFrames, int16(binary.LittleEndian.Uint16(p.jackRaw[0:])), int16(binary.LittleEndian.Uint16(p.jackRaw[2:])))
	}
	// Speaker output must remain mono (L == R).
	for i := range period {
		sl := int16(binary.LittleEndian.Uint16(buf[i*4:]))
		sr := int16(binary.LittleEndian.Uint16(buf[i*4+2:]))
		if sl != sr {
			t.Fatalf("speaker frame %d not mono: %d/%d", i, sl, sr)
		}
	}
}

func TestDualJackFillUntunedStillDelaysOncePerPeriod(t *testing.T) {
	origArch := brownieArch
	t.Cleanup(func() { brownieArch = origArch })
	brownieArch = "arm"

	p := newTestPlayer()
	p.out = OutputBoth
	p.outNow.Store(OutputBoth)
	p.SetVolume(VolumeSteps)
	p.jackDual.Store(true)
	p.on.Store(false)
	p.upLate.Store(int64(24 * time.Second / Rate))

	buf := make([]byte, period*Channels*2)
	p.pending = make([]int16, period*Channels)
	p.pending[0], p.pending[1] = 3000, -1500
	p.fill(buf)
	if !p.jackFilled {
		t.Fatal("expected jackFilled in untuned dual OutputBoth")
	}
	dFrames := p.jackDelay.frames
	if dFrames != 24 {
		t.Fatalf("jackDelay.frames = %d, want 24", dFrames)
	}
	for i := range dFrames {
		if l := int16(binary.LittleEndian.Uint16(p.jackOut[i*4:])); l != 0 {
			t.Fatalf("delay frame %d L = %d, want 0", i, l)
		}
	}
	jl := int16(binary.LittleEndian.Uint16(p.jackOut[dFrames*4:]))
	jr := int16(binary.LittleEndian.Uint16(p.jackOut[dFrames*4+2:]))
	if jl != 3000 || jr != -1500 {
		t.Fatalf("jackOut frame %d = %d/%d, want 3000/-1500 (delay applied more than once per period?)", dFrames, jl, jr)
	}
}

func TestDualJackWriterFailsGracefullyAndCloses(t *testing.T) {
	origOpen := openJackPlayback
	t.Cleanup(func() { openJackPlayback = origOpen })

	fake := &fakeJackPlayback{writeErr: errors.New("boom"), delay: 2048}
	openJackPlayback = func(*alsa.Mixer, *jackStream) (playback, error) { return fake, nil }

	spec := &jackStream{device: 2, rate: Rate, bits: Bits}
	j, err := startDualJack(nil, spec)
	if err != nil {
		t.Fatalf("startDualJack failed: %v", err)
	}
	j.push(make([]byte, period*Channels*2))
	deadline := time.Now().Add(time.Second)
	for !j.failed.Load() {
		if time.Now().After(deadline) {
			t.Fatal("expected dualJack to mark failed after write error")
		}
		time.Sleep(time.Millisecond)
	}
	// Further pushes must return immediately without blocking.
	for range 10 {
		j.push(make([]byte, period*Channels*2))
	}
	j.close(nil)
	if !fake.closed {
		t.Fatal("expected dualJack.close to close underlying playback")
	}
}

func TestDualJackStopsAfterRepeatedUnderruns(t *testing.T) {
	origOpen := openJackPlayback
	t.Cleanup(func() { openJackPlayback = origOpen })

	fake := &fakeJackPlayback{writeErr: alsa.ErrUnderrun, delay: 0}
	openJackPlayback = func(*alsa.Mixer, *jackStream) (playback, error) { return fake, nil }

	spec := &jackStream{device: 2, rate: Rate, bits: Bits}
	j, err := startDualJack(nil, spec)
	if err != nil {
		t.Fatalf("startDualJack failed: %v", err)
	}
	j.push(make([]byte, period*Channels*2))
	deadline := time.Now().Add(time.Second)
	for !j.failed.Load() {
		if time.Now().After(deadline) {
			t.Fatal("expected dualJack to fail after repeated underruns")
		}
		time.Sleep(time.Millisecond)
	}
	if fake.writes != dualJackMaxUnderruns {
		t.Fatalf("writes = %d, want %d", fake.writes, dualJackMaxUnderruns)
	}
	j.close(nil)
	if !fake.closed {
		t.Fatal("expected dualJack.close to close underlying playback")
	}
}

type blockingJackPlayback struct {
	started  chan struct{}
	release  chan struct{}
	writes   atomic.Int32
	writeErr error
	closed   atomic.Bool
}

func (f *blockingJackPlayback) Write(b []byte) (int, error) {
	if f.writes.Add(1) == 1 {
		close(f.started)
		<-f.release
	}
	if f.writeErr != nil {
		return 0, f.writeErr
	}
	return len(b), nil
}
func (f *blockingJackPlayback) Delay() (int, error) { return 0, nil }
func (f *blockingJackPlayback) Close() error        { f.closed.Store(true); return nil }

func TestDualJackCloseDropsQueuedBuffers(t *testing.T) {
	origOpen := openJackPlayback
	t.Cleanup(func() { openJackPlayback = origOpen })

	fake := &blockingJackPlayback{
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
	openJackPlayback = func(*alsa.Mixer, *jackStream) (playback, error) { return fake, nil }

	spec := &jackStream{device: 2, rate: Rate, bits: Bits}
	j, err := startDualJack(nil, spec)
	if err != nil {
		t.Fatalf("startDualJack failed: %v", err)
	}
	periodBuf := make([]byte, period*Channels*2)
	j.push(periodBuf)
	<-fake.started
	for range dualJackQueueDepth - 1 {
		j.push(periodBuf)
	}
	closed := make(chan struct{})
	go func() {
		j.close(nil)
		close(closed)
	}()
	deadline := time.Now().Add(time.Second)
	for !j.closing.Load() {
		if time.Now().After(deadline) {
			close(fake.release)
			t.Fatal("expected close to set closing flag")
		}
		time.Sleep(time.Millisecond)
	}
	close(fake.release)
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("dualJack.close did not return promptly")
	}
	if got := fake.writes.Load(); got != 1 {
		t.Fatalf("writes = %d, want 1 (queued buffers should be dropped on close)", got)
	}
	if !fake.closed.Load() {
		t.Fatal("expected dualJack.close to close underlying playback")
	}
}

func TestDualJackCloseDuringUnderrunStopsImmediately(t *testing.T) {
	origOpen := openJackPlayback
	t.Cleanup(func() { openJackPlayback = origOpen })

	fake := &blockingJackPlayback{
		started:  make(chan struct{}),
		release:  make(chan struct{}),
		writeErr: alsa.ErrUnderrun,
	}
	openJackPlayback = func(*alsa.Mixer, *jackStream) (playback, error) { return fake, nil }

	spec := &jackStream{device: 2, rate: Rate, bits: Bits}
	j, err := startDualJack(nil, spec)
	if err != nil {
		t.Fatalf("startDualJack failed: %v", err)
	}
	j.push(make([]byte, period*Channels*2))
	<-fake.started
	closed := make(chan struct{})
	go func() {
		j.close(nil)
		close(closed)
	}()
	deadline := time.Now().Add(time.Second)
	for !j.closing.Load() {
		if time.Now().After(deadline) {
			close(fake.release)
			t.Fatal("expected close to set closing flag")
		}
		time.Sleep(time.Millisecond)
	}
	close(fake.release)
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("dualJack.close did not return promptly")
	}
	if got := fake.writes.Load(); got != 1 {
		t.Fatalf("writes = %d, want 1 (closing should skip underrun retries)", got)
	}
	if !fake.closed.Load() {
		t.Fatal("expected dualJack.close to close underlying playback")
	}
}

func TestJackDelayLineResetClearsTail(t *testing.T) {
	var d jackDelayLine
	in := make([]byte, 4*Channels*2)
	out := make([]byte, len(in))
	for i := range 4 {
		binary.LittleEndian.PutUint16(in[i*4:], uint16(i+1))
		binary.LittleEndian.PutUint16(in[i*4+2:], uint16(i+101))
	}
	d.setDelay(2)
	d.apply(in, out)
	d.reset()
	clear(in)
	d.apply(in, out)
	for i, b := range out {
		if b != 0 {
			t.Fatalf("byte %d after reset = %d, want 0", i, b)
		}
	}
}

func TestBrownieStartFullScope(t *testing.T) {
	origArch, origGlob := brownieArch, brownieMAX98396Glob
	t.Cleanup(func() { brownieArch, brownieMAX98396Glob = origArch, origGlob })

	dir := t.TempDir()
	dev := filepath.Join(dir, "0-003d")
	if err := os.Mkdir(dev, 0o755); err != nil {
		t.Fatal(err)
	}
	maxGlob := filepath.Join(dir, "[0-9]*-*")
	noneGlob := filepath.Join(t.TempDir(), "[0-9]*-*")

	brownieArch = "arm"
	brownieMAX98396Glob = maxGlob
	if !brownieStartFull() {
		t.Error("4.9 MAX98396 should enable startFull")
	}

	brownieMAX98396Glob = noneGlob
	if brownieStartFull() {
		t.Error("4.9 TAS5805M should keep startFull off")
	}

	brownieArch = "arm64"
	brownieMAX98396Glob = maxGlob
	if brownieStartFull() {
		t.Error("mainline 6.18 should keep startFull off")
	}
}
