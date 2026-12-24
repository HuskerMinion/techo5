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

	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// ivySim is the Smart Display 7's camera without the display: the register windows and the buffer are
// plain memory, and a goroutine is the sensor and the DMA, which obey the registers.
type ivySim struct {
	t              *testing.T
	cam, sen, mipi *mmio
	at             atomic.Pointer[[]byte] // the buffer
	maps           [][]byte
	mva            uint32
	late           bool // a new base address counts from the next frame, not at once

	mu    sync.Mutex
	calls []string
	log   []string
	off   string
	hang  chan struct{} // while set, features block on it
	fail  string        // the call that answers with an error

	name    string
	silent  atomic.Bool // no frames
	torn    atomic.Bool // half of each frame is missing
	stray   atomic.Bool // writes past the last slot
	written atomic.Int32
}

const (
	simMVA   = 0xFE000000
	simFrame = 20 * time.Millisecond // the real one's is 32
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
	ivyQuiet, ivyWatch, ivyDrain, ivyBetter, ivyPoll = time.Second, 2*time.Millisecond, 5*time.Millisecond, 0, 50*time.Microsecond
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
		s.at.Store(&m)
		d.buf, d.mva = m[:size:size], s.mva
		return nil
	}
	s.cam, s.sen, s.mipi = mem(ispLen), mem(seninfLen), mem(ivyMipiLen)
	s.cam.wr(regMMU, 0x1FFF)
	s.sen.wr(regMipiRxCon44, 0x10001)
	s.sen.wr(regMipiRxCon48, 0x101)
	s.sen.wr(regTG1SenCk, 0x1234)
	s.mipi.wr(ivyMipiOff+0x10, 0x18)
	go s.run(pack(simPixel), ivyBufferSize()-ivyGuard, stop, stopped)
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

func (s *ivySim) held() string { s.mu.Lock(); defer s.mu.Unlock(); return s.off }

func (s *ivySim) hold(why string) { s.mu.Lock(); s.off = why; s.mu.Unlock() }

func (s *ivySim) say(l string) { s.mu.Lock(); s.log = append(s.log, l); s.mu.Unlock() }

func (s *ivySim) lines() []string {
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
		case <-time.After(simFrame):
		}
		if !s.running() || s.silent.Load() {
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
		buf := *s.at.Load()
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
			for end := time.Now().Add(5 * time.Second); s.running() || s.did("feature") < 3; time.Sleep(time.Millisecond) {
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
	defer release()
	wait := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(8 * time.Second); !ok(); time.Sleep(2 * time.Millisecond) {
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
