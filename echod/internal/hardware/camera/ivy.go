//go:build !dot && !spot && !panel

package camera

import (
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// The Lenovo Smart Display 7's camera: a SuperPix SP2509, 1600x1200 at 30 frames a second over one MIPI
// lane, behind the same two MediaTek drivers as the Show 5's on a MT8167S. What differs from the Show's
// MT8163 (camera.go), all from Lenovo's published GPL kernel source and tried on a unit 2026-12-24:
//
//   - the D-PHY's analog block is at 0x10011800, and wants three more bits cleared to receive;
//   - the frame DMA is port 8 of the address translator (the M4U), which the kernel turns on as
//     camera-isp opens: nothing is asked of /proc/m4u;
//   - the translator has one address space for the camera and the screen, so a DMA that strays can take
//     the whole display down with it. Hence the checks here that the Show's path does not have;
//   - the kernel's sensor driver turns the sensor's own mirror on and offers no way to turn it off, so
//     the picture is turned round here (unmirror), which also makes its first pixel blue.
//
// The sensor's registers are the kernel driver's business; none are in this file.
var ivySensor = sensorSpec{w: 1600, h: 1200, outW: 800, outH: 600,
	// 7 lines is the driver's shortest. A frame is 1234 lines and the driver never lengthens it, so the
	// shutter stops at 1200 and gain does the rest, to 10x, where the driver stops as well. A room lit by
	// one lamp took all of it.
	minShut: 7, frameLines: 1200, maxShut: 1200, maxGain: 640, blackCap: 64, blueFirst: true, ivy: true}

const (
	ivySlots = 6       // a finished frame rests four periods: time to turn it round
	ivyGuard = 1 << 20 // on either side of the frames, never written by a DMA that behaves
	ivyEdge  = 4096    // the part of each guard looked at with every frame; the rest at the end
	ivyPort  = 8       // M4U_PORT_CAM_IMGO

	// ivyMinMVA is above any RAM (it ends at 0xBD7BFFFF): an address the translator gave out is, and one
	// that is really memory is not.
	ivyMinMVA = 0xC0000000

	ivyMipiBase, ivyMipiLen, ivyMipiOff = 0x10011000, 0x1000, 0x800

	regMMU      = 0x1FC0 // larb1's control of the camera's DMA port: bit 0 is translation
	regImgoCrop = 0x431C

	guardByte = 0xA5
	markWord  = 0x5AC3A55A5AC3A55A

	ivyDriverSlot = 1 // the kernel's place for the SP2509. Others there are for sensors at other voltages.
)

// How long things may take. Tests shorten them.
var (
	ivyQuiet  = 2 * time.Second       // without a frame, or an answer from the sensor's driver
	ivyWatch  = 50 * time.Millisecond // between looks at the kernel's log
	ivyDrain  = 50 * time.Millisecond // for a transfer already under way, once the DMA is off
	ivyBetter = 20 * time.Millisecond // of each frame's 32 slept through before the counter is polled
	ivyPoll   = time.Millisecond      // between looks at the frame counter
	ivyMisses = 15                    // frames in a row that did not arrive whole
)

// ivyBegan is what beats count from: the clock on the wall jumps when the display first hears the time.
var ivyBegan = time.Now()

// ivySys is what the driver asks of the kernel. Tests stand in for it.
var ivySys = struct {
	ioctl  func(fd int, req uintptr, arg unsafe.Pointer) error
	open   func(path string, flags, above int) (int, error)
	window func(fd int, base, length int64) (*mmio, error)
	alloc  func(d *device, size int, port uint32) error
	kmsg   func() (ivyLog, error)
	off    func() string
}{ioctl, openAbove, mapWindow, (*device).allocBuffers, openKmsg, heldOff}

// ivyPinLevels reads the pin table; tests stand in for it.
var ivyPinLevels = layout.SparrowPinLevels

func init() {
	if layout.Ivy() {
		coverClosed = ivyCoverClosed
		streamFault = ivyEnd.get
	}
}

// ivyCoverClosed asks the shutter's pin itself rather than lenscover, which follows it a little behind
// and calls a shutter it could not read open. One that cannot be read is closed here.
func ivyCoverClosed() bool {
	lv, err := ivyPinLevels(layout.IvyShutterPin)
	return err != nil || lv[layout.IvyShutterPin] != layout.IvyShutterOpen
}

// ivyFault is why the last stream ended by itself. A fault that says the DMA is not where it was put is
// for good: the camera stays off until the daemon starts again.
type ivyFault struct {
	mu   sync.Mutex
	err  error
	good bool // for good
}

var ivyEnd ivyFault

// errIvyHeld is a stream ended for the switch or the shutter, which is no fault: run starts another once it
// may, however short the move was.
var errIvyHeld = fmt.Errorf("the microphone switch or the shutter moved: %w", errHeld)

func (f *ivyFault) get() error { f.mu.Lock(); defer f.mu.Unlock(); return f.err }

func (f *ivyFault) set(err error, forGood bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil && (f.good || !forGood) {
		return // the first one, unless this is worse
	}
	f.err, f.good = err, forGood
	if err != errIvyHeld {
		slog.Error("camera: stopped", "err", err, "until_restart", forGood)
	}
}

// again clears the last stream's end for another start, or says why there is none.
func (f *ivyFault) again() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.good {
		return fmt.Errorf("the camera is off until the next restart: %w", f.err)
	}
	f.err = nil
	return nil
}

// ivyLog is the kernel's log from the moment it was opened.
type ivyLog interface {
	lines() []string // the new ones
	Close() error
}

type kmsg int

func openKmsg() (ivyLog, error) {
	fd, err := syscall.Open("/dev/kmsg", syscall.O_RDONLY|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("open kmsg: %w", err)
	}
	if _, err := syscall.Seek(fd, 0, 2); err != nil {
		syscall.Close(fd)
		return nil, fmt.Errorf("kmsg: %w", err)
	}
	return kmsg(fd), nil
}

func (k kmsg) lines() (out []string) {
	buf := make([]byte, 8192)
	for {
		n, err := syscall.Read(int(k), buf)
		switch {
		case err == syscall.EPIPE || err == syscall.EINTR: // some were overwritten before they were read
		case err != nil || n <= 0:
			return out
		default:
			out = append(out, string(buf[:n]))
		}
	}
}

func (k kmsg) Close() error { return syscall.Close(int(k)) }

// openAbove opens path as a descriptor numbered above another. A process that dies has its files let go
// of by this kernel (4.4) from the highest number down, so with the memory lowest, the picture unit next
// and the sensor on top, the sensor loses its power first, the picture unit its clock, and only then does
// the buffer go: a daemon that crashes in the middle of a stream leaves nothing writing to freed memory.
func openAbove(path string, flags, above int) (int, error) {
	fd, err := syscall.Open(path, flags|syscall.O_CLOEXEC, 0)
	if err != nil {
		return -1, fmt.Errorf("open %s: %w", path, err)
	}
	if fd > above {
		return fd, nil
	}
	defer syscall.Close(fd)
	up, err := unix.FcntlInt(uintptr(fd), unix.F_DUPFD_CLOEXEC, above+1)
	if err != nil {
		return -1, fmt.Errorf("open %s: %w", path, err)
	}
	return up, nil
}

// ivyCam is what one run of this camera has besides the device's own fields.
type ivyCam struct {
	log     ivyLog
	ana     *mmio // the analog block, inside d.mipi
	saved   []uint32
	clocked bool
	started bool
	beat    atomic.Int64 // when stream last came round, for watch
	halted  atomic.Bool  // watch turned the DMA off, whatever the reason
	quit    chan struct{}
	watched chan struct{}
	turned  []byte
	steady  int // frames running with the exposure left alone; ivySteady once it has settled
	warm    int // frames so far
}

func openIvy() (_ *device, err error) {
	if err := ivyEnd.again(); err != nil {
		return nil, err
	}
	iv := &ivyCam{}
	d := &device{isp: -1, sens: -1, ion: -1, iv: iv}
	defer func() {
		if err != nil {
			iv.close(d)
			// Not wrapped: an EIO here is not the Show's privacy latch (startFailed).
			if !errors.Is(err, errHeld) {
				err = errors.New("camera: " + err.Error())
			}
		}
	}()
	if iv.log, err = ivySys.kmsg(); err != nil {
		return nil, err // without it a fault would go unseen
	}
	if d.ion, err = ivySys.open("/dev/ion", syscall.O_RDWR, 2); err != nil {
		return nil, err
	}
	if err = ivySys.alloc(d, ivyBufferSize(), ivyPort); err != nil {
		return nil, err
	}
	if d.mva < ivyMinMVA || d.mva&0xFFF != 0 || uint64(d.mva)+uint64(ivyBufferSize()) > 1<<32 || len(d.buf) < ivyBufferSize() {
		return nil, fmt.Errorf("the buffer's address %#x is not one the camera may write to", d.mva)
	}
	fill(d.buf[:ivyGuard], guardByte)
	fill(d.buf[ivyBufferSize()-ivyGuard:], guardByte)
	if d.isp, err = ivySys.open("/dev/camera-isp", syscall.O_RDWR, d.ion); err != nil {
		return nil, err
	}
	if d.cam, err = ivySys.window(d.isp, ispBase, ispLen); err != nil {
		return nil, err
	}
	if d.sen, err = ivySys.window(d.isp, seninfBase, seninfLen); err != nil {
		return nil, err
	}
	if d.mipi, err = ivySys.window(d.isp, ivyMipiBase, ivyMipiLen); err != nil {
		return nil, err
	}
	iv.ana = &mmio{mem: d.mipi.mem[ivyMipiOff:]}
	if v := d.cam.rd(regMMU); v&1 == 0 {
		return nil, fmt.Errorf("address translation is off for the camera (%#x)", v)
	}
	if d.cam.rd(regTgVfCon)&1 != 0 {
		return nil, errors.New("the picture unit is already running")
	}
	if d.sens, err = ivySys.open("/dev/kd_camera_hw", syscall.O_RDWR, d.isp); err != nil {
		return nil, err
	}

	// The driver, and the kernel's word that it is the right one, before anything has power.
	idx := [2]uint32{sensorMain<<16 | ivyDriverSlot, 0}
	if err = ivySys.ioctl(d.sens, ioc(3, sensMagic, nrSetDriver, 8), unsafe.Pointer(&idx[0])); err != nil {
		return nil, fmt.Errorf("SET_DRIVER: %w", err)
	}
	if !ivyNamed(iv.log.lines()) {
		return nil, errors.New("the kernel did not say it picked the SP2509's driver")
	}
	cur := uint32(sensorMain)
	if err = ivySys.ioctl(d.sens, ioc(3, sensMagic, nrSetCur, 4), unsafe.Pointer(&cur)); err != nil {
		return nil, fmt.Errorf("SET_CURRENT_SENSOR: %w", err)
	}
	if err = iv.clock(d, 1); err != nil {
		return nil, err
	}
	iv.save(d.sen)
	ivyMCLK(d.sen)

	// The last look at the switch and the shutter before the sensor has power.
	if why := ivySys.off(); why != "" {
		return nil, fmt.Errorf("%s: %w", why, errHeld)
	}
	d.sensorOpen = true // also for an open that fails half way: close powers it off again
	if err = ivySys.ioctl(d.sens, ioc(0, sensMagic, nrOpen, 0), nil); err != nil {
		return nil, fmt.Errorf("sensor open: %w", err)
	}
	ivySys.ioctl(d.isp, ioc(0, ispMagic, nrIspReset, 0), nil)
	iv.setupISP(d)
	iv.setupCSI2(d.sen)

	window, config := heapNew[[256]byte](), heapNew[[256]byte]()
	ctl := [4]uint32{sensorMain, 0, ptr32(window), ptr32(config)}
	err = ivySys.ioctl(d.sens, ioc(3, sensMagic, nrControl, 16), unsafe.Pointer(&ctl[0]))
	runtime.KeepAlive(window)
	runtime.KeepAlive(config)
	if err != nil {
		return nil, fmt.Errorf("sensor control: %w", err)
	}
	// A middling exposure to start from, as on the Show.
	d.shutter, d.gain, d.settle = 600, 128, aeDelay
	for _, f := range [][2]int{{featShutter, d.shutter}, {featGain, d.gain}} {
		if err = iv.feature(d, uint32(f[0]), f[1]); err != nil {
			return nil, err
		}
	}
	return d, nil
}

// ivyNamed is whether the kernel's lines name the SP2509's driver and no other sensor's.
func ivyNamed(lines []string) bool {
	all := strings.Join(lines, "\n")
	return strings.Contains(all, "[sp2509_mipi_raw]") && !strings.Contains(all, "ov56") && !strings.Contains(all, "gc2375")
}

func ivyBufferSize() int { return 2*ivyGuard + (ivySlots*frameBytes+0xFFF)&^0xFFF }

func fill(b []byte, v byte) {
	for i := range b {
		b[i] = v
	}
}

func (iv *ivyCam) clock(d *device, on uint32) error {
	m := [3]uint32{on, 1, 0}
	if err := ivySys.ioctl(d.sens, ioc(3, sensMagic, nrSetMCLK, 12), unsafe.Pointer(&m[0])); err != nil {
		return fmt.Errorf("SET_MCLK_PLL: %w", err)
	}
	iv.clocked = on != 0
	return nil
}

// feature is setFeature, through ivySys and with its error.
func (iv *ivyCam) feature(d *device, id uint32, v int) error {
	para, size := heapNew[[8]byte](), heapNew[uint32]()
	binary.LittleEndian.PutUint64(para[:], uint64(v))
	*size = uint32(len(para))
	ctl := [4]uint32{sensorMain, id, ptr32(para), ptr32(size)}
	err := ivySys.ioctl(d.sens, ioc(3, sensMagic, nrFeature, 16), unsafe.Pointer(&ctl[0]))
	runtime.KeepAlive(para)
	runtime.KeepAlive(size)
	if err != nil {
		return fmt.Errorf("sensor feature %d: %w", id, err)
	}
	return nil
}

func (iv *ivyCam) exposure(d *device, shutter, gain int) {
	var errs []error
	if shutter != d.shutter {
		errs = append(errs, iv.feature(d, featShutter, shutter))
	}
	if gain != d.gain {
		errs = append(errs, iv.feature(d, featGain, gain))
	}
	if err := errors.Join(errs...); err != nil {
		slog.Warn("camera: exposure", "err", err)
	}
}

const (
	ivySteady = 2
	ivyWarm   = 24 // frames at most: under two seconds for a picture, of the six it may take
)

// settling is whether a frame is one of the first, before the exposure has found the room: a still is the
// first frame handed out, and in a dim room that would be a dark one.
func (iv *ivyCam) settling(d *device) bool {
	if iv.steady >= ivySteady || iv.warm >= ivyWarm {
		return false
	}
	iv.warm++
	if iv.steady++; d.settle > 0 {
		iv.steady = 0
	}
	return iv.steady < ivySteady && iv.warm < ivyWarm
}

// The registers the receiver's setup touches, put back as they were by restore.
var (
	ivyAnaRegs = []uint32{0x00, 0x04, 0x08, 0x0C, 0x10, 0x20, 0x24, 0x48, 0x4C, 0x50}
	ivySenRegs = []uint32{regTG1SenCk, regMipiRxCon24, regMipiRxCon38, regMipiRxCon3C, regCsi2Ctrl, regNcsi2Ctl,
		regNcsi2LnrdTim, regNcsi2Dpcm, regNcsi2IntEn, regNcsi2HsrxDbg, regSeninfTopMux, regTG1PhCnt,
		regSeninf1Ctrl, regSeninf1Mux, regSeninfTopCtrl}
)

const regMipiRxCon24 = 0x0324

func (iv *ivyCam) save(sen *mmio) {
	for _, r := range ivyAnaRegs {
		iv.saved = append(iv.saved, iv.ana.rd(r))
	}
	for _, r := range ivySenRegs {
		iv.saved = append(iv.saved, sen.rd(r))
	}
}

func (iv *ivyCam) restore(sen *mmio) {
	if iv.saved == nil {
		return
	}
	sen.mask(regNcsi2Ctl, 0x1F, 0)
	iv.ana.mask(0x24, 1, 0)
	iv.ana.mask(0x20, 1, 0)
	for _, r := range ivyAnaRegs[:5] {
		iv.ana.mask(r, 1, 0)
	}
	n := len(ivyAnaRegs)
	for i := n - 1; i >= 0; i-- {
		iv.ana.wr(ivyAnaRegs[i], iv.saved[i])
	}
	for i, r := range ivySenRegs {
		sen.wr(r, iv.saved[n+i])
	}
	iv.saved = nil
}

// ivyMCLK is setMCLK1 for this chip, which wants SENINF1 on first: 24 MHz.
func ivyMCLK(s *mmio) {
	s.mask(regSeninf1Mux, 0, 1<<31)
	s.mask(regSeninf1Ctrl, 0, 1)
	s.mask(regTG1PhCnt, 0, 1<<31)
	s.mask(regSeninfTopCtrl, 0, 0xc00)
	s.mask(regTG1SenCk, 0x3f3f3f, 1|1<<16)
	s.mask(regTG1PhCnt, 3|1<<2|1<<6|1<<28, 1|1<<28)
	time.Sleep(time.Millisecond)
}

// slot is where frame n goes, in the buffer.
func (iv *ivyCam) slot(n int) int { return ivyGuard + n%ivySlots*frameBytes }

// setupISP is the Show's pass 1 with the crop cleared, and the DMA's engine on last.
func (iv *ivyCam) setupISP(d *device) {
	cam := d.cam
	cam.wr(regCtlIntEn, 0)
	cam.wr(regTgVfCon, 0)
	cam.wr(regCtlDmaEn, 0)
	cam.wr(regCtlClkEn, 0x1FFFF)
	cam.wr(regCtlEn1, 1<<0|1<<12)
	cam.wr(regCtlEn2, 0)
	cam.wr(regCtlFmtSel, 1<<16|1<<12)
	cam.wr(regCtlSel, 0)
	cam.wr(regCtlPixID, 0)
	cam.mask(regCtlMuxSel2, 1<<4, 1<<18)
	cam.wr(regImgoFbc, 0)
	cam.wr(regImgoBase, d.mva+uint32(iv.slot(0)))
	cam.wr(regImgoOfst, 0)
	cam.wr(regImgoXsize, uint32(bytesPerLine-1))
	cam.wr(regImgoYsize, uint32(sensorH-1))
	cam.wr(regImgoStride, uint32(bytesPerLine))
	cam.wr(regImgoCrop, 0)
	cam.wr(regCtlImgoSize, uint32(sensorW)<<16|uint32(sensorH))
	if cam.rd(regImgoCon) == 0 {
		cam.wr(regImgoCon, 0x80000040)
		cam.wr(regImgoCon2, 0x00200020)
	}
	cam.wr(regTgSenMode, 1<<0|1<<2)
	cam.wr(regTgVfCon, 1<<12)
	cam.wr(regTgGrabPxl, uint32(sensorW)<<16)
	cam.wr(regTgGrabLin, uint32(sensorH)<<16)
	cam.wr(regTgPathCfg, 0)
	cam.wr(regCtlDmaEn, 1<<0)
}

// setupCSI2 is the Show's receiver setup as this chip has it: one lane, 85 ns settle at 312 MHz less the
// receiver's own ten cycles.
func (iv *ivyCam) setupCSI2(s *mmio) {
	ana := iv.ana
	ana.wr(0x48, 0)
	ana.mask(0x4C, ^uint32(0xFEFBEFBE), 0)
	ana.mask(0x50, 1, 0)
	for _, r := range ivyAnaRegs[:5] {
		ana.mask(r, 0, 1<<3)
	}
	for _, r := range []uint32{0x00, 0x0C, 0x10} {
		ana.mask(r, 1<<4, 0) // without these the lanes stay the parallel port's and nothing arrives
	}
	ana.mask(0x24, 0, 1)
	time.Sleep(30 * time.Microsecond)
	ana.mask(0x20, 0xC, 3)
	time.Sleep(time.Microsecond)
	for _, r := range ivyAnaRegs[:5] {
		ana.mask(r, 0, 1)
	}
	s.mask(regNcsi2HsrxDbg, 0, 0x1F)
	s.mask(regMipiRxCon38, 0, 1)
	s.wr(regMipiRxCon3C, 0x1541)
	s.mask(regMipiRxCon38, 0, 1<<2)
	time.Sleep(500 * time.Microsecond)
	if c44, c48 := s.rd(regMipiRxCon44), s.rd(regMipiRxCon48); c44&0x10001 == 0 || c48&0x101 == 0 {
		slog.Warn("camera: hsrx calibration did not apply", "con44", c44, "con48", c48)
	}
	s.mask(regMipiRxCon38, 1, 0)
	s.mask(regNcsi2HsrxDbg, 0x1F, 0)

	s.mask(regSeninf1Mux, 0xF<<12|1<<8|0x3<<28|0x3F<<22|0x3F<<16|3<<9, 1<<31|8<<12|1<<28|0x3B<<22|0x3F<<16)
	s.mask(regSeninf1Ctrl, 0x7<<28|0xF<<12, 1|8<<12)
	s.wr(regNcsi2Dpcm, 0)
	s.mask(regNcsi2Ctl, 1<<7, 0)
	s.wr(regNcsi2LnrdTim, (85*312-3120)/1000<<8)
	s.mask(regNcsi2Ctl, 0, 1<<26|1<<16|1<<4|1)
	s.mask(regMipiRxCon24, 0xFF<<24, 0xE4<<24)
	s.wr(regNcsi2IntEn, 0)
	s.mask(regSeninf1Mux, 0, 3)
	s.mask(regSeninf1Mux, 3, 0)
	s.mask(regSeninfTopMux, 0xF, 0)
}

// dmaOff stops the frames and their DMA. Plain writes to registers, so it works while the sensor's driver
// hangs, and from any goroutine.
func dmaOff(cam *mmio) {
	cam.wr(regTgVfCon, 1<<12)
	cam.wr(regCtlDmaEn, 0)
}

// aimed is whether the hardware holds what it was told: one DMA, through the translator, of one frame,
// into one of the slots.
func (iv *ivyCam) aimed(d *device) error {
	cam := d.cam
	base := cam.rd(regImgoBase) - d.mva - ivyGuard
	if base%uint32(frameBytes) != 0 || base/uint32(frameBytes) >= ivySlots {
		return fmt.Errorf("the DMA is aimed outside its buffer (%#x, buffer at %#x)", cam.rd(regImgoBase), d.mva)
	}
	for _, r := range []struct{ reg, mask, want uint32 }{
		{regMMU, 1, 1},
		{regCtlDmaEn, ^uint32(0), 1},
		{regImgoOfst, ^uint32(0), 0},
		{regImgoCrop, ^uint32(0), 0},
		{regImgoXsize, ^uint32(0), uint32(bytesPerLine - 1)},
		{regImgoYsize, ^uint32(0), uint32(sensorH - 1)},
		{regImgoStride, 0x3FFF, uint32(bytesPerLine)},
	} {
		if v := cam.rd(r.reg); v&r.mask != r.want {
			return fmt.Errorf("camera register %#x reads %#x, not %#x", r.reg, v, r.want)
		}
	}
	return nil
}

// guards is whether depth bytes of both guards, on the frames' side, are as they were left.
func (iv *ivyCam) guards(d *device, depth int) error {
	end := ivyBufferSize() - ivyGuard
	for _, g := range [][]byte{d.buf[ivyGuard-depth : ivyGuard], d.buf[end : end+depth]} {
		for i := 0; i+8 <= len(g); i += 8 {
			if binary.LittleEndian.Uint64(g[i:]) != guardByte*0x0101010101010101 {
				return errors.New("the camera wrote outside its frames")
			}
		}
	}
	return nil
}

// The marks are a few bytes down the length of a slot, there until a frame is written over them: one that
// still has any was not written whole, or not where it was looked for.
func ivyMarks(slot []byte, each func(at []byte)) {
	const marks = 8
	for i := range marks {
		each(slot[i*(frameBytes-8)/(marks-1)&^7:][:8])
	}
}

func ivyMark(slot []byte) {
	ivyMarks(slot, func(at []byte) { binary.LittleEndian.PutUint64(at, markWord) })
}

func ivyWhole(slot []byte) bool {
	whole := true
	ivyMarks(slot, func(at []byte) { whole = whole && binary.LittleEndian.Uint64(at) != markWord })
	return whole
}

// watch looks after a stream from beside it: a translator fault in the kernel's log, the switch or the
// shutter, and a stream held up in the sensor's driver. Each turns the DMA off there and then.
func (iv *ivyCam) watch(d *device) {
	defer close(iv.watched)
	t := time.NewTicker(ivyWatch)
	defer t.Stop()
	for i := 1; ; i++ {
		select {
		case <-iv.quit:
			return
		case <-t.C:
		}
		switch {
		case iv.faulted():
		case i%5 == 1 && ivySys.off() != "":
			ivyEnd.set(errIvyHeld, false)
		case time.Since(ivyBegan)-time.Duration(iv.beat.Load()) > ivyQuiet:
			ivyEnd.set(errors.New("the camera's driver stopped answering"), false)
		default:
			continue
		}
		// In this order: stream, finding the DMA off, must find out that it was turned off here.
		iv.halted.Store(true)
		dmaOff(d.cam)
		return
	}
}

// faulted looks for an address fault in the kernel's new lines, the camera's or not: after one, whose it
// was is not worth guessing.
func (iv *ivyCam) faulted() bool {
	for _, l := range iv.log.lines() {
		if strings.Contains(l, "fault type=") {
			ivyEnd.set(errors.New("the address translator reported a fault"), true)
			return true
		}
	}
	return false
}

// stream is the Show's, with the checks, and with the frame handed over the one two ticks back. The base
// address a tick writes is taken up at once or at the next frame; two back is finished either way.
func (iv *ivyCam) stream(d *device, stop chan struct{}, frame func(bayer []byte)) {
	cam := d.cam
	if err := errors.Join(iv.aimed(d), iv.guards(d, ivyGuard)); err != nil {
		ivyEnd.set(err, true)
		return
	}
	for n := range ivySlots {
		ivyMark(d.buf[iv.slot(n):][:frameBytes])
	}
	iv.turned = make([]byte, frameBytes)
	iv.beat.Store(int64(time.Since(ivyBegan)))
	iv.quit, iv.watched = make(chan struct{}), make(chan struct{})
	go iv.watch(d)
	iv.started = true
	defer dmaOff(cam)
	counter := func() uint32 { return cam.rd(regTgInterSt) >> 16 & 0xFF }
	last := counter()
	cam.mask(regTgVfCon, 0, 1) // VFDATA_EN
	quiet, missed, sent := time.Now(), 0, 0
	var spent time.Duration
	defer func() {
		if sent > 0 {
			slog.Info("camera: frames", "sent", sent, "each", (spent / time.Duration(sent)).Round(100*time.Microsecond))
		}
	}()
	for n := 0; ; {
		select {
		case <-stop:
			return
		default:
		}
		if ivyEnd.get() != nil {
			return
		}
		iv.beat.Store(int64(time.Since(ivyBegan)))
		cnt := counter()
		if cnt == last {
			if time.Since(quiet) > ivyQuiet {
				ivyEnd.set(errors.New("the camera sent no picture"), false)
				return
			}
			time.Sleep(ivyPoll)
			continue
		}
		last, quiet = cnt, time.Now()
		n++
		cam.wr(regImgoBase, d.mva+uint32(iv.slot(n)))
		if n < 4 { // the first frame may have been joined half way
			continue
		}
		done := d.buf[iv.slot(n-2):][:frameBytes]
		// Fifteen a second for somebody watching, half that for the rest: turning a frame round is most of
		// what one costs.
		every := 4
		if liveUsers.Load() > 0 {
			every = 2
		}
		if n%every == 0 {
			err := errors.Join(iv.aimed(d), iv.guards(d, ivyEdge))
			if iv.halted.Load() {
				return // close looks at the guards once more
			}
			if err != nil {
				dmaOff(cam)
				ivyEnd.set(err, true)
				return
			}
			whole := ivyWhole(done)
			if whole {
				unmirror(iv.turned, done)
				// Written over meanwhile, if this took as long as the frame rests.
				whole = (counter()-cnt)&0xFF < ivySlots-2
			}
			if !whole {
				if missed++; missed >= ivyMisses {
					ivyEnd.set(errors.New("the camera's pictures do not arrive whole"), false)
					return
				}
			} else {
				missed = 0
				frame(iv.turned)
				sent++
				spent += time.Since(quiet)
			}
		}
		ivyMark(done)
		if rest := ivyBetter - time.Since(quiet); rest > 0 {
			time.Sleep(rest)
		}
	}
}

// unmirror is a packed frame turned left to right: the groups of four pixels in reverse, and the pixels
// in each. A frame whose lines start green, blue and red, green comes out blue, green and green, red: the
// blue-first order of the other sensors. src is read a line at a time, as it is slow memory.
func unmirror(dst, src []byte) {
	line := make([]byte, bytesPerLine)
	for y := 0; y < len(src); y += bytesPerLine {
		copy(line, src[y:y+bytesPerLine])
		out := dst[y : y+bytesPerLine]
		for i, j := 0, bytesPerLine-5; j >= 0; i, j = i+5, j-5 {
			in, o := line[i:i+5:i+5], out[j:j+5:j+5]
			lo := uint32(in[0]) | uint32(in[1])<<8 | uint32(in[2])<<16 | uint32(in[3])<<24
			p0, p1, p2, p3 := lo&0x3FF, lo>>10&0x3FF, lo>>20&0x3FF, lo>>30|uint32(in[4])<<2
			lo = p3 | p2<<10 | p1<<20 | p0<<30
			o[0], o[1], o[2], o[3], o[4] = byte(lo), byte(lo>>8), byte(lo>>16), byte(lo>>24), byte(p0>>2)
		}
	}
}

// close undoes openIvy from wherever it got to: the DMA, the sensor, the receiver, the clock, and the
// buffer last.
func (iv *ivyCam) close(d *device) {
	if d.cam != nil && (iv.started || d.sensorOpen) {
		dmaOff(d.cam)
	}
	if iv.quit != nil {
		close(iv.quit)
		<-iv.watched
	}
	if iv.started {
		time.Sleep(ivyDrain)
		iv.faulted()
		if err := iv.guards(d, ivyGuard); err != nil {
			ivyEnd.set(err, true)
		}
	}
	if d.sensorOpen {
		if err := ivySys.ioctl(d.sens, ioc(0, sensMagic, nrClose, 0), nil); err != nil {
			slog.Warn("camera: sensor close", "err", err) // closing its file cuts its power as well
		}
		d.sensorOpen = false
	}
	if iv.saved != nil {
		iv.restore(d.sen)
	}
	if iv.clocked {
		if err := iv.clock(d, 0); err != nil {
			slog.Warn("camera: clock off", "err", err)
		}
	}
	if d.sens >= 0 {
		syscall.Close(d.sens)
	}
	d.cam.unmap()
	d.sen.unmap()
	d.mipi.unmap()
	if d.isp >= 0 {
		syscall.Close(d.isp)
	}
	if d.buf != nil {
		unix.Munmap(d.buf)
	}
	if d.ion >= 0 {
		syscall.Close(d.ion)
	}
	if iv.log != nil {
		iv.log.Close()
	}
}
