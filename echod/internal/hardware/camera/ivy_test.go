//go:build !dot && !spot && !panel

package camera

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/privacy"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// ivySim is the Smart Display 7's camera without the display: the register windows and the buffer are
// plain memory, and a goroutine is the sensor and the DMA, which obey the registers.
type ivySim struct {
	t              *testing.T
	cam, sen, mipi *mmio
	buf            atomic.Pointer[[]byte] // what the DMA writes to
	maps           [][]byte
	mva            uint32
	late           bool // a new base address counts from the next frame, not at once
	frame          time.Duration

	mu    sync.Mutex
	calls []string
	log   []string
	off   string
	hang  chan struct{} // while set, features block on it
	fail  string        // the call that answers with an error
	ended func()        // called once, by the first look at the log with the DMA off

	at             func(call string) // told of each call, before it is answered
	covered, muted atomic.Bool

	name    string
	silent  atomic.Bool // no frames
	torn    atomic.Bool // half of each frame is missing
	stray   atomic.Bool // writes past the last slot
	written atomic.Int32
}

const (
	simMVA   = 0xFE000000
	simFrame = 20 * time.Millisecond // the real one's is 32
	simWait  = 30 * time.Second      // for what must come, on a machine with much else to do
)

func newIvySim(t *testing.T) *ivySim {
	t.Helper()
	useSensor(t, ivySensor)
	s := &ivySim{t: t, mva: simMVA, name: "[kdSetDriver] :[0][1][1][sp2509_mipi_raw][32]"}
	mem := func(n int) *mmio {
		return &mmio{mem: make([]byte, n)} // not from Mmap: Munmap refuses it, and it stays
	}
	wasSys, wasQuiet, wasWatch, wasDrain, wasBetter, wasPoll := ivySys, ivyQuiet, ivyWatch, ivyDrain, ivyBetter, ivyPoll
	wasFault, wasHeld := streamFault, coverClosed
	// The frames come no faster than one is turned round here: the race detector takes some twenty times as
	// long over it, and the driver would rightly say that no picture arrives whole.
	raw, began := pack(simPixel), time.Now()
	unmirror(make([]byte, frameBytes), raw)
	s.frame = max(simFrame, time.Since(began))
	ivyQuiet, ivyWatch, ivyDrain, ivyBetter, ivyPoll = 50*s.frame, 2*time.Millisecond, 5*time.Millisecond, 0, 50*time.Microsecond
	ivyEnd = ivyFault{}
	streamFault = ivyEnd.get
	coverClosed = func() bool { return s.held() != "" }
	stop, stopped := make(chan struct{}), make(chan struct{})
	ivySys.kmsg = func() (ivyLog, error) { return s, nil }
	ivySys.off = s.held
	ivySys.ioctl = s.ioctl
	ivySys.open = func(path string, flags, above int) (int, error) {
		s.call("open " + path)
		return openAbove("/dev/null", flags, above)
	}
	// The simulation keeps memory of its own: what the driver unmaps is a second view of nothing.
	ivySys.window = func(fd int, base, length int64) (*mmio, error) {
		m := map[int64]*mmio{ispBase: s.cam, seninfBase: s.sen, ivyMipiBase: s.mipi}[base]
		if m == nil || len(m.mem) != int(length) {
			t.Fatalf("window %#x of %#x", base, length)
		}
		return &mmio{mem: m.mem[:length:length]}, nil
	}
	ivySys.alloc = func(d *device, size int, port uint32) error {
		if port != ivyPort {
			t.Errorf("port %d", port)
		}
		// Outside Go's own memory, as the real one is: a DMA is not a data race. A page over, so that
		// Munmap does not know d's slice of it and a DMA left on after close is caught by the test and not
		// by a crash.
		m, err := unix.Mmap(-1, 0, size+4096, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_ANON|unix.MAP_PRIVATE)
		if err != nil {
			return err
		}
		s.maps = append(s.maps, m)
		s.buf.Store(&m)
		d.buf, d.mva = m[:size:size], s.mva
		return nil
	}
	s.cam, s.sen, s.mipi = mem(ispLen), mem(seninfLen), mem(ivyMipiLen)
	s.cam.wr(regMMU, 0x1FFF)
	s.sen.wr(regMipiRxCon44, 0x10001)
	s.sen.wr(regMipiRxCon48, 0x101)
	s.sen.wr(regTG1SenCk, 0x1234)
	s.mipi.wr(ivyMipiOff+0x10, 0x18)
	go s.run(raw, ivyBufferSize()-ivyGuard, stop, stopped)
	t.Cleanup(func() {
		close(stop)
		<-stopped
		for _, m := range s.maps {
			unix.Munmap(m)
		}
		ivySys, ivyQuiet, ivyWatch, ivyDrain, ivyBetter, ivyPoll = wasSys, wasQuiet, wasWatch, wasDrain, wasBetter, wasPoll
		streamFault, coverClosed = wasFault, wasHeld
		ivyEnd = ivyFault{}
	})
	return s
}

func (s *ivySim) call(c string) { s.mu.Lock(); s.calls = append(s.calls, c); s.mu.Unlock() }

func (s *ivySim) held() string {
	if s.covered.Load() || s.muted.Load() {
		return "covered or muted"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.off
}

func (s *ivySim) hold(why string) { s.mu.Lock(); s.off = why; s.mu.Unlock() }

func (s *ivySim) say(l string) { s.mu.Lock(); s.log = append(s.log, l); s.mu.Unlock() }

func (s *ivySim) lines() []string {
	off := !s.running()
	s.mu.Lock()
	ended := s.ended
	if off {
		s.ended = nil
	}
	s.mu.Unlock()
	if off && ended != nil {
		ended()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.log
	s.log = nil
	return l
}

func (s *ivySim) Close() error { return nil }

func (s *ivySim) did(c string) (n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, x := range s.calls {
		if strings.HasPrefix(x, c) {
			n++
		}
	}
	return n
}

func (s *ivySim) ioctl(fd int, req uintptr, arg unsafe.Pointer) error {
	name := map[uintptr]string{nrSetDriver: "driver", nrSetCur: "current", nrOpen: "power", nrClose: "off", nrControl: "mode", nrFeature: "feature"}[req&0xFF]
	switch {
	case req>>8&0xFF == ispMagic:
		name = "reset"
	case req&0xFF == nrSetMCLK:
		name = map[uint32]string{0: "clock off", 1: "clock on"}[*(*uint32)(arg)]
	case req&0xFF == nrSetDriver:
		if v := *(*uint32)(arg); v != 1<<16|1 {
			s.t.Errorf("driver index %#x", v)
		}
		s.say(s.name)
	}
	if name == "off" && s.running() {
		s.t.Error("the sensor was closed with the DMA on")
	}
	s.call(name)
	if s.at != nil {
		s.at(name)
	}
	s.mu.Lock()
	hang, fail := s.hang, s.fail == name
	s.mu.Unlock()
	if hang != nil && name == "feature" {
		<-hang
	}
	if fail {
		return syscall.EIO
	}
	return nil
}

func (s *ivySim) running() bool { return s.cam.rd(regTgVfCon)&1 == 1 && s.cam.rd(regCtlDmaEn)&1 == 1 }

// simPixel is a pixel of the sensor's frame as it comes: green, blue / red, green, each pixel telling its
// column, turned left to right by the sensor.
func simPixel(x, y int) uint16 {
	x = 1599 - x
	switch {
	case y%2 == 0 && x%2 == 0:
		return 300 // blue
	case y%2 == 1 && x%2 == 1:
		return 100 + uint16(x/4) // red, brighter to the right of the room
	}
	return 200
}

func (s *ivySim) run(raw []byte, end int, stop, stopped chan struct{}) {
	defer close(stopped)
	base, was := uint32(0), false
	for {
		select {
		case <-stop:
			return
		case <-time.After(s.frame):
		}
		if !s.running() || s.silent.Load() {
			if was && !s.silent.Load() { // the frame under way is counted to its end, and the one after
				for range 2 {
					s.cam.wr(regTgInterSt, (s.cam.rd(regTgInterSt)>>16+1)&0xFF<<16)
					time.Sleep(s.frame / 2)
				}
			}
			was = false
			continue
		}
		if !s.late || !was {
			base = s.cam.rd(regImgoBase)
		}
		was = true
		at := int(base - s.mva)
		n := len(raw)
		if s.torn.Load() {
			n /= 2
		}
		buf := *s.buf.Load()
		copy(buf[at:], raw[:n])
		if s.stray.Load() {
			buf[end+100] = 0
		}
		s.written.Add(1)
		base = s.cam.rd(regImgoBase)
		s.cam.wr(regTgInterSt, (s.cam.rd(regTgInterSt)>>16+1)&0xFF<<16)
	}
}

// watching makes liveUsers what a picture being looked at does.
func watching(t *testing.T) {
	liveUsers.Add(1)
	t.Cleanup(func() { liveUsers.Add(-1) })
}

func TestIvyStreamsAndPutsEverythingBack(t *testing.T) {
	for _, late := range []bool{false, true} {
		t.Run(fmt.Sprint("late=", late), func(t *testing.T) {
			s := newIvySim(t)
			watching(t)
			s.late = late
			sen, ana := append([]byte(nil), s.sen.mem...), append([]byte(nil), s.mipi.mem...)
			d, err := open()
			if err != nil {
				t.Fatal(err)
			}
			stop := make(chan struct{})
			n := 0
			d.stream(stop, func(raw []byte) {
				if n++; n == 1 {
					img, _ := convert(raw)
					l, r := img.RGBAAt(100, 300), img.RGBAAt(700, 300)
					if l.R >= r.R || l.G != r.G || l.B != r.B {
						t.Errorf("late=%v: left %v right %v: red should rise to the right", late, l, r)
					}
				}
				if n == 5 {
					close(stop)
				}
			})
			if s.running() {
				t.Error("the DMA was left on by stream")
			}
			d.close()
			if err := ivyEnd.get(); err != nil {
				t.Errorf("late=%v: %v", late, err)
			}
			want := "open /dev/ion,open /dev/camera-isp,open /dev/kd_camera_hw,driver,current,clock on,power,reset,mode,feature,feature,off,clock off"
			if got := strings.Join(s.calls, ","); got != want {
				t.Errorf("calls\n%s\nwant\n%s", got, want)
			}
			if string(sen) != string(s.sen.mem) || string(ana) != string(s.mipi.mem) {
				t.Error("the receiver's registers were not put back")
			}
		})
	}
}

// Nothing that is wrong before the sensor has power gives it any.
func TestIvyRefusesBeforePower(t *testing.T) {
	for name, set := range map[string]func(*ivySim){
		"translation off":  func(s *ivySim) { s.cam.wr(regMMU, 0x1FFE) },
		"address in RAM":   func(s *ivySim) { s.mva = 0x80000000 },
		"address unround":  func(s *ivySim) { s.mva = simMVA + 8 },
		"address wraps":    func(s *ivySim) { s.mva = 0xFFFFF000 },
		"already running":  func(s *ivySim) { s.cam.wr(regTgVfCon, 1) },
		"another sensor":   func(s *ivySim) { s.name = "[gc2375h_mipi_raw]" },
		"two sensors":      func(s *ivySim) { s.name += " ov5645_mipi" },
		"no word":          func(s *ivySim) { s.name = "" },
		"muted or covered": func(s *ivySim) { s.off = "muted" },
		"driver error":     func(s *ivySim) { s.fail = "driver" },
		"no clock":         func(s *ivySim) { s.fail = "clock on" },
		"no kernel log":    func(s *ivySim) { ivySys.kmsg = func() (ivyLog, error) { return nil, errors.New("no") } },
	} {
		t.Run(name, func(t *testing.T) {
			s := newIvySim(t)
			set(s)
			d, err := open()
			if err == nil || d != nil {
				t.Fatal("it opened")
			}
			if errors.Is(err, syscall.EIO) {
				t.Error("EIO would be taken for the Show's privacy latch")
			}
			if s.did("power") != 0 {
				t.Error("the sensor was powered")
			}
			if s.did("clock on") > 0 && s.fail != "clock on" && s.did("clock off") != 1 {
				t.Error("the clock was left on")
			}
			if ivyEnd.again() != nil {
				t.Error("it may not try again")
			}
		})
	}
}

// An open that fails with the sensor on turns it off again.
func TestIvyOpenFailingHalfWayPowersOff(t *testing.T) {
	for _, at := range []string{"power", "mode", "feature"} {
		t.Run(at, func(t *testing.T) {
			s := newIvySim(t)
			s.fail = at
			if _, err := open(); err == nil {
				t.Fatal(at, "opened")
			}
			if s.did("off") != 1 || s.did("clock off") != 1 || s.running() {
				t.Errorf("%s: calls %v", at, s.calls)
			}
		})
	}
}

func TestIvyStopsAtTheFirstFault(t *testing.T) {
	for _, c := range []struct {
		name    string
		set     func(*ivySim)
		forGood bool
	}{
		{"translator fault", func(s *ivySim) { s.say("mtk_iommu: fault type=0x5 iova=0x1234") }, true},
		{"written outside", func(s *ivySim) { s.stray.Store(true) }, true},
		{"translation lost", func(s *ivySim) { s.cam.wr(regMMU, 0) }, true},
		{"stride changed", func(s *ivySim) { s.cam.wr(regImgoStride, 2048) }, true},
		{"second DMA", func(s *ivySim) { s.cam.wr(regCtlDmaEn, 3) }, true},
		{"no frames", func(s *ivySim) { s.silent.Store(true) }, false},
		{"frames in part", func(s *ivySim) { s.torn.Store(true) }, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newIvySim(t)
			watching(t)
			d, err := open()
			if err != nil {
				t.Fatal(err)
			}
			n := 0
			d.stream(make(chan struct{}), func([]byte) {
				if n++; n == 3 {
					c.set(s)
				}
			})
			if ivyEnd.get() == nil || s.running() {
				t.Fatalf("fault %v, DMA on %v", ivyEnd.get(), s.running())
			}
			d.close()
			if s.did("off") != 1 {
				t.Error("the sensor was left on")
			}
			s.silent.Store(false)
			s.torn.Store(false)
			d, err = open()
			if (err != nil) != c.forGood {
				t.Errorf("the next open: %v", err)
			}
			if d != nil {
				d.close()
			} else if s.did("power") != 1 {
				t.Error("powered again after a fault for good")
			}
		})
	}
}

// A sensor call that never comes back must not leave the DMA running, nor may a mute that comes then.
func TestIvyWatchStopsTheDMAWhileTheDriverHangs(t *testing.T) {
	for _, muted := range []bool{false, true} {
		t.Run(fmt.Sprint("muted=", muted), func(t *testing.T) {
			s := newIvySim(t)
			if muted {
				ivyQuiet = time.Minute
			}
			watching(t)
			d, err := open()
			if err != nil {
				t.Fatal(err)
			}
			hang := make(chan struct{})
			s.mu.Lock()
			s.hang = hang
			s.mu.Unlock()
			stop, done := make(chan struct{}), make(chan struct{})
			var once sync.Once
			go func() {
				defer close(done)
				d.stream(stop, func([]byte) {
					once.Do(func() {
						if muted {
							s.hold("muted")
						}
					})
					d.setExposure(700, 200, 0)
				})
			}()
			for end := time.Now().Add(simWait); s.running() || s.did("feature") < 3; time.Sleep(time.Millisecond) {
				if time.Now().After(end) {
					t.Fatal("the DMA ran on")
				}
			}
			close(hang)
			close(stop)
			<-done
			d.close()
		})
	}
}

// The whole of it, as Home Assistant asks: a picture; the shutter closed with somebody watching; open
// again; a fault, which every later request hears about.
func TestIvyThroughTheCamera(t *testing.T) {
	s := newIvySim(t)
	c := offDevice(t, nil)
	if f, err := c.Snapshot(context.Background()); err != nil || f.Image() == nil {
		t.Fatal(err)
	}
	release, err := c.Acquire()
	if err != nil {
		t.Fatal(err)
	}
	defer c.idleStop()
	defer release()
	wait := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(simWait); !ok(); time.Sleep(2 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("never: " + what)
			}
		}
	}
	s.hold("covered")
	wait("off when covered", func() bool { return !c.Running() && s.did("off") == 1 && c.Last().Blank() })
	if _, err := c.Snapshot(context.Background()); err == nil {
		t.Error("a picture with the shutter closed")
	}
	if s.did("power") != 1 {
		t.Error("powered with the shutter closed")
	}
	s.hold("")
	wait("on again", func() bool { return c.Running() && !c.Last().Blank() })
	s.say("fault type=0x1")
	wait("off at the fault", func() bool { return !c.Running() && c.Last().Blank() })
	if _, err := c.Snapshot(context.Background()); err == nil || !strings.Contains(err.Error(), "until the next restart") {
		t.Errorf("after a fault: %v", err)
	}
	if s.did("power") != 2 || s.did("off") != 2 {
		t.Errorf("power %d off %d", s.did("power"), s.did("off"))
	}
}

// simMute is the microphone switch of the simulation.
type simMute struct {
	unmuted
	s *ivySim
}

func (m simMute) Get() (bool, error) { return m.s.muted.Load(), nil }

// viewer is somebody watching s through a Camera, with the switch and the shutter apart.
func (s *ivySim) viewer(t *testing.T) (c *Camera, release func()) {
	t.Helper()
	c = offDevice(t, nil)
	muteSwitch = func() (privacy.Mute, error) { return simMute{s: s}, nil }
	coverClosed = s.covered.Load
	release, err := c.Acquire()
	if err != nil {
		t.Fatal(err)
	}
	// Off before the simulation goes: a viewer lets go once, however often it is asked to.
	t.Cleanup(func() {
		release()
		c.idleStop()
		c.mu.Lock()
		gone := c.stopped
		c.mu.Unlock()
		<-gone
	})
	return c, release
}

// live waits for a picture made from now on.
func (s *ivySim) live(t *testing.T, c *Camera, what string) {
	t.Helper()
	from := time.Now()
	for f := c.Last(); f == nil || f.Blank() || f.At.Before(from); f = c.Last() {
		if err := ivyEnd.get(); err != nil && !errors.Is(err, errHeld) {
			t.Fatalf("%s: %v", what, err)
		}
		if time.Since(from) > simWait {
			t.Fatalf("%s: no picture again", what)
		}
		time.Sleep(time.Millisecond)
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(simWait); !ok(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("never: " + what)
		}
	}
}

// The shutter and the switch, moved again and again with somebody watching: the DMA the watch turns off is
// not a fault, and the picture comes back each time, however short the move.
func TestIvyComesBackFromEveryMove(t *testing.T) {
	for _, what := range []string{"shutter", "switch", "both", "one inside the other"} {
		t.Run(what, func(t *testing.T) { comesBack(t, what) })
	}
}

func comesBack(t *testing.T, what string) {
	s := newIvySim(t)
	c, release := s.viewer(t)
	for i := range 8 {
		s.live(t, c, fmt.Sprint(what, " ", i))
		s.covered.Store(what != "switch")
		s.muted.Store(what == "switch" || what == "both")
		if i%4 != 3 { // every fourth is let go of at once, seen or not
			eventually(t, "the DMA off", func() bool { return !s.running() })
		}
		time.Sleep(time.Duration(i%3) * 60 * time.Millisecond)
		if what == "one inside the other" {
			s.muted.Store(true)
			s.covered.Store(false)
			time.Sleep(20 * time.Millisecond)
			if n := s.did("power"); i%4 != 3 && s.running() {
				t.Errorf("ran muted, power on %d times", n)
			}
		}
		s.covered.Store(false)
		s.muted.Store(false)
	}
	s.live(t, c, what)
	release()
}

// A move while the camera starts, at each of its steps, or while the exposure is being set.
func TestIvyMovesDuringTheStart(t *testing.T) {
	for _, step := range []string{"driver", "clock on", "power", "reset", "mode", "feature"} {
		t.Run(step, func(t *testing.T) {
			s := newIvySim(t)
			var once sync.Once
			s.at = func(call string) {
				if call == step {
					once.Do(func() { s.covered.Store(true) })
				}
			}
			c, release := s.viewer(t)
			defer release()
			eventually(t, "off", func() bool { return s.covered.Load() && !s.running() && s.did("clock off") == 1 && !c.Running() })
			if before := s.did("power"); before != s.did("off") || (step == "driver" || step == "clock on") && before != 0 {
				t.Errorf("power %d, off %d", before, s.did("off"))
			}
			time.Sleep(50 * time.Millisecond)
			s.covered.Store(false)
			s.live(t, c, step)
		})
	}
}

// The last viewer leaving is no fault either, with the shutter moving as they go or not.
func TestIvyLastViewerLeaves(t *testing.T) {
	for _, moving := range []bool{false, true} {
		t.Run(fmt.Sprint("moving=", moving), func(t *testing.T) {
			s := newIvySim(t)
			c, release := s.viewer(t)
			s.live(t, c, "first")
			release()
			s.covered.Store(moving)
			c.idleStop() // what the timer does after linger
			s.covered.Store(false)
			if c.Running() || s.running() || s.did("power") != s.did("off") {
				t.Fatal("left on")
			}
			if err := ivyEnd.get(); err != nil && !errors.Is(err, errHeld) {
				t.Fatal(err)
			}
			if _, err := c.Snapshot(context.Background()); err != nil {
				t.Errorf("the next one: %v", err)
			}
		})
	}
}

// A real fault during a deliberate stop, or found right after it, still keeps the camera off.
func TestIvyFaultDuringADeliberateStop(t *testing.T) {
	for name, fault := range map[string]func(*ivySim){
		"translator":      func(s *ivySim) { s.say("mtk-iommu 10203000.m4u: fault type=0x5 iova=0x0 larb=1 port=0") },
		"written outside": func(s *ivySim) { (*s.buf.Load())[ivyGuard-9] = 0 },
	} {
		for _, stop := range []string{"shutter", "switch", "leaving"} {
			t.Run(name+"/"+stop, func(t *testing.T) {
				s := newIvySim(t)
				c, release := s.viewer(t)
				defer release()
				s.live(t, c, "first")
				if stop != "leaving" {
					// From inside the driver's last look, so that no wait of the test's decides whether the
					// fault comes before it.
					s.mu.Lock()
					s.ended = func() { fault(s) }
					s.mu.Unlock()
				}
				switch stop {
				case "shutter":
					s.covered.Store(true)
				case "switch":
					s.muted.Store(true)
				case "leaving":
					release()
					fault(s)
					c.idleStop()
				}
				eventually(t, "closed", func() bool { return !c.Running() && s.did("clock off") == 1 })
				s.covered.Store(false)
				s.muted.Store(false)
				// The black frame of the stop can still be on its way, and refuses the first of these for
				// its own reason. None may bring a picture, and the fault must be what is left.
				eventually(t, "refused for the fault", func() bool {
					f, err := c.Snapshot(context.Background())
					if f != nil || err == nil {
						t.Fatal("a picture after a fault")
					}
					return strings.Contains(err.Error(), "until the next restart")
				})
				for range 3 {
					if f, err := c.Snapshot(context.Background()); f != nil || err == nil || !strings.Contains(err.Error(), "until the next restart") {
						t.Errorf("a later one: %v", err)
					}
				}
				if s.did("power") != 1 {
					t.Error("powered again")
				}
			})
		}
	}
}

// What the camera's own network stream leans on (feature/camstream): two viewers on one start, every
// frame handed on, the black one last when it is held off, nothing for a viewer who comes meanwhile,
// pictures again after it, and the power off behind the last of them.
func TestIvyFeedsAStream(t *testing.T) {
	for _, what := range []string{"shutter", "switch"} {
		t.Run(what, func(t *testing.T) {
			s := newIvySim(t)
			c, first := s.viewer(t)
			second, err := c.Acquire()
			if err != nil {
				t.Fatal(err)
			}
			var newest atomic.Pointer[Frame]
			defer c.Frames.Listen(func(f *Frame) { newest.Store(f) })()
			picture := func() bool { f := newest.Load(); return f != nil && !f.Blank() }
			eventually(t, "a picture", picture)
			if b := newest.Load().Image().Bounds(); b.Dx() != 800 || b.Dy() != 600 {
				t.Errorf("a picture of %v", b)
			}
			hold := &s.covered
			if what == "switch" {
				hold = &s.muted
			}
			hold.Store(true)
			eventually(t, "black, with the power off", func() bool {
				return newest.Load().Blank() && !s.running() && s.did("off") == 1
			})
			time.Sleep(100 * time.Millisecond)
			if !newest.Load().Blank() || s.did("power") != 1 {
				t.Error("a picture or the power while held off")
			}
			if release, err := c.Acquire(); err == nil {
				release()
				t.Error("a viewer let in while held off")
			}
			hold.Store(false)
			eventually(t, "a picture again", picture)
			first()
			c.mu.Lock()
			users := c.users
			c.mu.Unlock()
			if users != 1 || !c.Running() {
				t.Errorf("%d users after one left, running %t", users, c.Running())
			}
			second()
			c.idleStop()
			eventually(t, "off", func() bool { return !c.Running() && !s.running() && s.did("power") == 2 && s.did("off") == 2 })
		})
	}
}

func TestIvyExposureStaysInItsLimits(t *testing.T) {
	s := newIvySim(t)
	d, err := open()
	if err != nil {
		t.Fatal(err)
	}
	defer d.close()
	dark, bright := pack(func(int, int) uint16 { return 9 }), pack(func(int, int) uint16 { return 1023 })
	run := func(raw []byte) int {
		before := s.did("feature")
		for range 200 {
			d.autoExpose(raw)
			if d.shutter < 7 || d.shutter > 1200 || d.gain < 64 || d.gain > 640 {
				t.Fatalf("shutter %d gain %d", d.shutter, d.gain)
			}
		}
		return s.did("feature") - before
	}
	if n := run(dark); d.shutter != 1200 || d.gain != 640 || n > 12 {
		t.Errorf("dark: shutter %d gain %d after %d calls", d.shutter, d.gain, n)
	}
	if n := run(dark); n != 0 {
		t.Errorf("a settled exposure still made %d calls on the bus it shares with the speaker and microphones", n)
	}
	if run(bright); d.shutter != 7 || d.gain != 64 {
		t.Errorf("bright: shutter %d gain %d", d.shutter, d.gain)
	}
}

// The first picture handed out is one the exposure has settled on, or the best there is after a while.
func TestIvyHoldsBackTheFirstFrames(t *testing.T) {
	newIvySim(t)
	first := func(room float64) (frames int, d *device) {
		d, err := open()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(d.close)
		for frames = 1; frames < 100; frames++ {
			v := uint16(min(room*float64(d.shutter*d.gain), 1023))
			d.autoExpose(pack(func(int, int) uint16 { return v }))
			if !d.skip() {
				break
			}
		}
		if d.skip() {
			t.Error("held back again")
		}
		return frames, d
	}
	// The room of the first picture taken: 25 of 1023 at the exposure a start has.
	if n, d := first(25.0 / (600 * 128)); n > ivyWarm || d.shutter*d.gain < 600000 {
		t.Errorf("dim room: frame %d at shutter %d gain %d", n, d.shutter, d.gain)
	}
	if n, _ := first(290.0 / (600 * 128)); n > 6 {
		t.Errorf("a room that needs no change waited %d frames", n)
	}
	if n, _ := first(0); n > ivyWarm {
		t.Errorf("a dark room waited %d frames", n)
	}
}

func TestUnmirror(t *testing.T) {
	useSensor(t, ivySensor)
	pix := func(x, y int) uint16 { return uint16((x*7 + y*13) & 0x3FF) }
	src, want := pack(pix), pack(func(x, y int) uint16 { return pix(1599-x, y) })
	got, back := make([]byte, len(src)), make([]byte, len(src))
	unmirror(got, src)
	if string(got) != string(want) {
		t.Error("not turned round")
	}
	unmirror(back, got)
	if string(back) != string(src) {
		t.Error("twice is not the same again")
	}
}

func TestIvyShutterThatCannotBeReadIsClosed(t *testing.T) {
	was := ivyPinLevels
	defer func() { ivyPinLevels = was }()
	for _, c := range []struct {
		level  bool
		err    error
		closed bool
	}{{false, nil, false}, {true, nil, true}, {false, errors.New("no"), true}} {
		ivyPinLevels = func(...int) (map[int]bool, error) { return map[int]bool{layout.IvyShutterPin: c.level}, c.err }
		if got := ivyCoverClosed(); got != c.closed {
			t.Errorf("%+v: closed %v", c, got)
		}
	}
}

func TestOpenAboveNumbersFilesInOrder(t *testing.T) {
	last := 2
	for range 3 {
		fd, err := openAbove("/dev/null", syscall.O_RDWR, last+5)
		if err != nil || fd <= last+5 {
			t.Fatal(fd, err)
		}
		defer syscall.Close(fd)
		if fl, _ := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0); fl&unix.FD_CLOEXEC == 0 {
			t.Error("a child process would hold the camera")
		}
		last = fd
	}
}

func BenchmarkUnmirror(b *testing.B) {
	src := make([]byte, 2400000)
	dst := make([]byte, len(src))
	for b.Loop() {
		unmirror(dst, src)
	}
}
