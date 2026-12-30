//go:build spot

// Package camera is the Echo Spot's front camera, driven without Android.
//
// The GC0312 is a VGA sensor on a parallel bus, not MIPI: eight data lines on the CSI0 pads (CMDAT9..2
// in the device tree's default pin state), HSYNC, VSYNC and a pixel clock. The board powers it as the
// sub sensor (pin set 1 in camera_hw/rook). Its frames come in through SENINF4 (parallel source,
// data on pads 9..2), the SENINF1 mux fed from it, TG1 and the packer, one byte a pixel, into the
// IMGO DMA. The settings that differ from the Show's MIPI path were found with cmd/spotcam: the pad
// input enables on all three CSI analog blocks, SENINF_TOP_CTRL with only SENINF1_PCLK_EN (the
// pixel clock select doubles every sample), and both sync polarities at 0.
//
// Frames are 640x480 RGGB at about 30 a second. Every other one is demosaiced (bilinear) to RGBA with
// gray-world white balance and levels; the sensor's automatic exposure is off in its init table, so
// the loop here sets shutter and gain.
package camera

import (
	"errors"
	"fmt"
	"image"
	"log/slog"
	"math"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Width and Height are the frames handed out: the sensor's own size.
const Width, Height = 640, 480

const (
	sensorW, sensorH = Width, Height
	frameBytes       = sensorW * sensorH // one byte a pixel
	slots            = 3

	// convertEvery: frames are demosaiced one in this many (about 15 a second). warmup: the first
	// frames after a start are dropped; the first DMA pass can be empty.
	convertEvery = 2
	warmup       = 3

	sensMagic   = 'i'
	nrOpen      = 0
	nrControl   = 20
	nrClose     = 25
	nrSetDriver = 35
	nrSetMCLK   = 60
	nrSetCur    = 70
	nrFeature   = 15
	// socketSub is DUAL_CAMERA_SUB_SENSOR: only that socket runs the GC0312's power sequence on rook.
	socketSub = 2

	featShutter     = 3004 // lines, 6..4095
	featGain        = 3006 // 1/64
	featSetRegister = 3011 // {u32 address; u32 value}, written over I2C as it is

	ispMagic   = 'k'
	nrIspReset = 0

	ispBase, ispLen       = 0x15000000, 0x10000
	seninfBase, seninfLen = 0x15008000, 0x4000
	mipiBase, mipiLen     = 0x10217000, 0x3000

	regCtlEn1      = 0x4004
	regCtlEn2      = 0x4008
	regCtlDmaEn    = 0x400C
	regCtlFmtSel   = 0x4010
	regCtlSel      = 0x4018
	regCtlPixID    = 0x401C
	regCtlIntEn    = 0x4020
	regCtlMuxSel2  = 0x4078
	regImgoFbc     = 0x40F4
	regImgoBase    = 0x4300
	regImgoOfst    = 0x4304
	regImgoXsize   = 0x4308
	regImgoYsize   = 0x430C
	regImgoStride  = 0x4310
	regImgoCon     = 0x4314
	regImgoCon2    = 0x4318
	regCtlImgoSize = 0x414C
	regCtlClkEn    = 0x4150
	regTgSenMode   = 0x4410
	regTgVfCon     = 0x4414
	regTgGrabPxl   = 0x4418
	regTgGrabLin   = 0x441C
	regTgPathCfg   = 0x4420
	regTgInterSt   = 0x444C

	regSeninfTopCtrl = 0x0000
	regSeninfTopMux  = 0x0008
	regSeninf1Ctrl   = 0x0100
	regSeninf1Mux    = 0x0120
	regTG1PhCnt      = 0x0200
	regTG1SenCk      = 0x0204
	regSeninf4Ctrl   = 0x0D00
	regSeninf4Mux    = 0x0D20

	// padInputs are the GPI input enables of the CSI analog blocks, set for a parallel sensor.
	padInputs = 0x1041041

	ionHeapMultimedia = 10
	ionCmdSystem      = 0
	ionCmdMultimedia  = 1
	ionSysGetPhys     = 1
	ionMMConfigBuffer = 0
	m4uPortIMGO       = 24
)

type ionAlloc struct {
	Len, Align, HeapIDMask, Flags uint32
	Handle                        int32
}
type ionFd struct{ Handle, Fd int32 }
type ionCustom struct{ Cmd, Arg uint32 }
type ionMMConfig struct {
	Handle                                           int32
	ModuleID, Security, Coherent, IovaStart, IovaEnd uint32
}
type ionMMData struct {
	MMCmd  uint32
	Config ionMMConfig
	_      [64]byte
}
type ionSysGetPhysP struct {
	Handle       int32
	PhyAddr, Len uint32
}
type ionSysData struct {
	SysCmd uint32
	Phys   ionSysGetPhysP
	_      [128]byte
}
type m4uPort struct {
	PortID                                            int32
	Virtuality, Security, Domain, Distance, Direction uint32
}

func ioc(dir, typ, nr, size uintptr) uintptr { return dir<<30 | size<<16 | typ<<8 | nr }

func ioctl(fd int, req uintptr, arg unsafe.Pointer) error {
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), req, uintptr(arg)); e != 0 {
		return e
	}
	return nil
}

type mmio struct{ mem []byte }

func mapWindow(fd int, base, length int64) (*mmio, error) {
	mem, err := syscall.Mmap(fd, base, int(length), syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_SHARED)
	if err != nil {
		return nil, fmt.Errorf("mmap %#x: %w", base, err)
	}
	return &mmio{mem: mem}, nil
}

func (m *mmio) rd(off uint32) uint32        { return *(*uint32)(unsafe.Pointer(&m.mem[off])) }
func (m *mmio) wr(off, val uint32)          { *(*uint32)(unsafe.Pointer(&m.mem[off])) = val }
func (m *mmio) mask(off, clear, set uint32) { m.wr(off, m.rd(off)&^clear|set) }
func (m *mmio) unmap() {
	if m != nil && m.mem != nil {
		syscall.Munmap(m.mem)
	}
}

type device struct {
	hold           aeHold // exposure held still through a sudden change, for gestures
	isp, sens, ion int
	cam, sen, mipi *mmio
	buf            []byte
	mva            uint32
	mclk           [3]uint32
	sensorOpen     bool

	shutter, gain int
	settle        int
	n             int // frames seen, for convertEvery

	v4 *spotV4L2 // the 6.18 kernel's V4L2 chain; nil on the 4.9 vendor path
}

func open() (*device, error) {
	if spotMainline() {
		return openSpotV4L2()
	}
	d := &device{isp: -1, sens: -1, ion: -1}
	fail := func(err error) (*device, error) {
		d.close()
		return nil, err
	}
	var err error
	if d.isp, err = syscall.Open("/dev/camera-isp", syscall.O_RDWR|syscall.O_CLOEXEC, 0); err != nil {
		return nil, fmt.Errorf("open camera-isp: %w", err)
	}
	if d.cam, err = mapWindow(d.isp, ispBase, ispLen); err != nil {
		return fail(err)
	}
	if d.sen, err = mapWindow(d.isp, seninfBase, seninfLen); err != nil {
		return fail(err)
	}
	if d.mipi, err = mapWindow(d.isp, mipiBase, mipiLen); err != nil {
		return fail(err)
	}
	if d.sens, err = syscall.Open("/dev/kd_camera_hw", syscall.O_RDWR|syscall.O_CLOEXEC, 0); err != nil {
		return fail(fmt.Errorf("open kd_camera_hw: %w", err))
	}

	// Sensor master clock: the 48 MHz camtg group divided by 2 (24 MHz, what the driver asks for). On
	// rook's kernel the group is not switched and the sensor gets 13 MHz: see raisePLL.
	d.mclk = [3]uint32{1, 1, 0}
	if err := ioctl(d.sens, ioc(3, sensMagic, nrSetMCLK, 12), unsafe.Pointer(&d.mclk[0])); err != nil {
		return fail(fmt.Errorf("SET_MCLK_PLL: %w", err))
	}
	setMCLK1(d.sen, 1)

	if err := d.allocBuffers(); err != nil {
		return fail(err)
	}
	if err := m4uConfig(m4uPortIMGO); err != nil {
		return fail(err)
	}

	idx := [2]uint32{socketSub << 16, 0}
	if err := ioctl(d.sens, ioc(3, sensMagic, nrSetDriver, 8), unsafe.Pointer(&idx[0])); err != nil {
		return fail(fmt.Errorf("SET_DRIVER: %w", err))
	}
	cur := uint32(socketSub)
	ioctl(d.sens, ioc(3, sensMagic, nrSetCur, 4), unsafe.Pointer(&cur))
	if err := ioctl(d.sens, ioc(0, sensMagic, nrOpen, 0), nil); err != nil {
		return fail(fmt.Errorf("sensor open: %w", err))
	}
	d.sensorOpen = true

	d.setupISP()
	setupParallel(d.sen, d.mipi)

	window, config := heapNew[[256]byte](), heapNew[[256]byte]()
	ctl := [4]uint32{socketSub, 0, ptr32(window), ptr32(config)}
	err = ioctl(d.sens, ioc(3, sensMagic, nrControl, 16), unsafe.Pointer(&ctl[0]))
	runtime.KeepAlive(window)
	runtime.KeepAlive(config)
	if err != nil {
		return fail(fmt.Errorf("sensor control: %w", err))
	}
	d.shutter, d.gain = 400, 96
	d.setFeature(featShutter, uint64(d.shutter))
	d.setFeature(featGain, uint64(d.gain))
	d.settle = aeDelay
	return d, nil
}

// setFeature is KDIMGSENSORIOC_X_FEATURECONCTROL with one integer parameter (eight bytes: the kernel
// is 64-bit).
func (d *device) setFeature(id uint32, v uint64) {
	if d.v4 != nil {
		switch id {
		case featShutter:
			d.v4.setShutter(int(v))
		case featGain:
			d.v4.setGain(int(v))
		}
		return
	}
	para, size := heapNew[[8]byte](), heapNew[uint32]()
	for i := range para {
		para[i] = byte(v >> (8 * i))
	}
	*size = uint32(len(para))
	ctl := [4]uint32{socketSub, id, ptr32(para), ptr32(size)}
	err := ioctl(d.sens, ioc(3, sensMagic, nrFeature, 16), unsafe.Pointer(&ctl[0]))
	runtime.KeepAlive(para)
	runtime.KeepAlive(size)
	if err != nil {
		slog.Warn("camera: sensor feature", "id", id, "err", err)
	}
}

func (d *device) close() {
	if d.v4 != nil {
		d.v4.close()
		return
	}
	if d.cam != nil {
		d.cam.mask(regTgVfCon, 1, 0)
	}
	if d.sensorOpen {
		ioctl(d.sens, ioc(0, sensMagic, nrClose, 0), nil)
	}
	if d.mipi != nil {
		for _, base := range []uint32{0x0000, 0x1000, 0x2000} {
			d.mipi.mask(base+0x4C, padInputs, 0)
			d.mipi.mask(base+0x50, padInputs, 0)
		}
	}
	if d.sens >= 0 {
		d.mclk[0] = 0
		ioctl(d.sens, ioc(3, sensMagic, nrSetMCLK, 12), unsafe.Pointer(&d.mclk[0]))
		syscall.Close(d.sens)
	}
	if d.buf != nil {
		unix.Munmap(d.buf)
	}
	if d.ion >= 0 {
		syscall.Close(d.ion)
	}
	d.cam.unmap()
	d.sen.unmap()
	d.mipi.unmap()
	if d.isp >= 0 {
		syscall.Close(d.isp)
	}
}

func (d *device) allocBuffers() error {
	var err error
	if d.ion, err = syscall.Open("/dev/ion", syscall.O_RDWR|syscall.O_CLOEXEC, 0); err != nil {
		return fmt.Errorf("open ion: %w", err)
	}
	size := (slots*frameBytes + 4095) &^ 4095
	a := ionAlloc{Len: uint32(size), Align: 4096, HeapIDMask: 1 << ionHeapMultimedia}
	if err := ioctl(d.ion, ioc(3, 'I', 0, unsafe.Sizeof(a)), unsafe.Pointer(&a)); err != nil {
		return fmt.Errorf("ion alloc: %w", err)
	}
	share := ionFd{Handle: a.Handle}
	if err := ioctl(d.ion, ioc(3, 'I', 4, unsafe.Sizeof(share)), unsafe.Pointer(&share)); err != nil {
		return fmt.Errorf("ion share: %w", err)
	}
	d.buf, err = unix.Mmap(int(share.Fd), 0, size, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED)
	syscall.Close(int(share.Fd))
	if err != nil {
		return fmt.Errorf("mmap ion buffer: %w", err)
	}
	cfg := heapNew[ionMMData]()
	*cfg = ionMMData{MMCmd: ionMMConfigBuffer, Config: ionMMConfig{Handle: a.Handle, ModuleID: m4uPortIMGO}}
	c := ionCustom{Cmd: ionCmdMultimedia, Arg: ptr32(cfg)}
	err = ioctl(d.ion, ioc(3, 'I', 6, unsafe.Sizeof(c)), unsafe.Pointer(&c))
	runtime.KeepAlive(cfg)
	if err != nil {
		return fmt.Errorf("ion config buffer: %w", err)
	}
	phys := heapNew[ionSysData]()
	*phys = ionSysData{SysCmd: ionSysGetPhys, Phys: ionSysGetPhysP{Handle: a.Handle}}
	c = ionCustom{Cmd: ionCmdSystem, Arg: ptr32(phys)}
	err = ioctl(d.ion, ioc(3, 'I', 6, unsafe.Sizeof(c)), unsafe.Pointer(&c))
	runtime.KeepAlive(phys)
	if err != nil {
		return fmt.Errorf("ion get phys: %w", err)
	}
	if phys.Phys.PhyAddr == 0 {
		return errors.New("ion gave no device address for the IMGO port")
	}
	d.mva = phys.Phys.PhyAddr
	return nil
}

func m4uConfig(port int32) error {
	fd, err := syscall.Open("/proc/m4u", syscall.O_RDWR|syscall.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("open /proc/m4u: %w", err)
	}
	defer syscall.Close(fd)
	p := m4uPort{PortID: port, Virtuality: 1, Distance: 1}
	if err := ioctl(fd, ioc(1, 'g', 11, 4), unsafe.Pointer(&p)); err != nil {
		return fmt.Errorf("m4u config port %d: %w", port, err)
	}
	return nil
}

// setMCLK1 is camera_isp.c's ISP_set_mclk1 + ISP_MCLK1_EN: CMMCLK = camtg / (clkcnt + 1).
func setMCLK1(s *mmio, clkcnt uint32) {
	clkfPol := uint32(0)
	if clkcnt&1 == 0 {
		clkfPol = 1
	}
	clkfEdge := uint32(1)
	if clkcnt > 1 {
		clkfEdge = (clkcnt + 1) >> 1
	}
	s.mask(regTG1PhCnt, 1<<31, 1<<31)
	s.mask(regSeninfTopCtrl, 0xc00, 0x300)
	s.mask(regTG1SenCk, 0x3f|0x3f00|0x3f0000, clkfEdge|clkcnt<<16)
	s.mask(regTG1PhCnt, 0x3|0x4|1<<6|1<<28, 1|clkfPol<<2|1<<28)
	s.mask(regSeninf1Mux, 1<<31, 1<<31)
	s.mask(regSeninf1Ctrl, 1<<31, 1)
	s.mask(regTG1PhCnt, 1<<29, 1<<29)
}

// setupISP programs pass 1 for 8-bit output: TG1 -> packer -> IMGO, interrupts masked.
func (d *device) setupISP() {
	cam := d.cam
	ioctl(d.isp, ioc(0, ispMagic, nrIspReset, 0), nil)
	cam.wr(regCtlIntEn, 0)
	cam.wr(regTgVfCon, 0)
	cam.wr(regCtlClkEn, 0x1FFFF)
	cam.wr(regCtlEn1, 1<<0|1<<12) // TG1_EN | PAK_EN
	cam.wr(regCtlEn2, 0)
	cam.wr(regCtlDmaEn, 1<<0) // IMGO_EN
	cam.wr(regCtlFmtSel, 1<<16)
	cam.wr(regCtlSel, 0)
	cam.wr(regCtlPixID, 0) // R first
	cam.mask(regCtlMuxSel2, 1<<4, 1<<18)
	cam.wr(regImgoFbc, 0)
	cam.wr(regImgoBase, d.mva)
	cam.wr(regImgoOfst, 0)
	cam.wr(regImgoXsize, sensorW-1)
	cam.wr(regImgoYsize, sensorH-1)
	cam.wr(regImgoStride, sensorW)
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
}

// setupParallel is SeninfDrvImp's parallel path (setSeninf4Ctrl, setSeninf4Parallel, the mux, the top
// mux) with the values the Spot needs.
func setupParallel(s, ana *mmio) {
	for _, base := range []uint32{0x0000, 0x1000, 0x2000} {
		ana.mask(base+0x4C, 0, padInputs)
		ana.mask(base+0x50, 0, padInputs)
	}
	// SENINF4: enabled, source 3 (parallel), PAD2CAM_DATA_SEL 4 (eight bits on data 9..2).
	s.mask(regSeninf4Ctrl, 0x7<<28|0xF<<12, 1|3<<12|4<<28)
	m4 := s.rd(regSeninf4Mux)
	s.wr(regSeninf4Mux, m4|3)
	s.wr(regSeninf4Mux, m4&^3)
	// Mux 1: enabled, parallel source, FIFO flush 0x1B / push 0x1F, full write on, sync polarities 0.
	mux := s.rd(regSeninf1Mux)
	mux &^= 0xF<<12 | 1<<8 | 0x3<<28 | 0x3F<<22 | 0x3F<<16 | 1<<10 | 1<<9 | 1<<7
	mux |= 1<<31 | 3<<12 | 1<<28 | 0x1B<<22 | 0x1F<<16
	s.wr(regSeninf1Mux, mux)
	s.mask(regSeninf1Mux, 0, 3)
	s.mask(regSeninf1Mux, 3, 0)
	s.mask(regSeninfTopMux, 0xF, 3) // mux 1 <- SENINF4
	// The pixel clock: SENINF1_PCLK_EN only (bit 10); PCLK_SEL doubles every sample.
	s.mask(regSeninfTopCtrl, 0xF00, 1<<10)
}

// stream runs the DMA over the slots, aimed at another one on every TG frame tick, and hands out
// each frame from the slot it landed in.
//
// The ISP takes IMGO's address for a frame 0.7 to 1 ms after the counter ticks (measured on a Spot:
// written by a thread spinning on the counter, the address is used for the frame starting then up to
// 700 µs after the tick, and for the frame after that from 1 ms on). A loop that sleeps a millisecond
// between looks at the counter writes on either side of that, and about half the frames went into
// the slot aimed at a tick earlier; the slot handed out then held the frame from three ticks before,
// and the picture jumped back and forth. Rather than racing the ISP, each slot carries a mark in its
// last bytes from the moment it is aimed at (and again once its frame has been handed out); the
// frame's last line overwrites it, so at each tick the frame just finished is in whichever of the
// last two slots aimed at lost its mark. The next aim is the third slot, never the one the ISP may be
// filling now nor the one being handed out. A tick where neither lost its mark hands out nothing.
func (d *device) stream(stop chan struct{}, frame func(bayer []byte)) {
	if d.v4 != nil {
		d.v4.stream(stop, frame)
		return
	}
	cam := d.cam
	aim := func(slot int) { cam.wr(regImgoBase, d.mva+uint32(slot*frameBytes)) }
	r := ring{aimed: 0, before: -1}
	d.mark(r.aimed)
	aim(r.aimed)
	cam.mask(regTgVfCon, 0, 1)
	defer cam.mask(regTgVfCon, 1, 0)
	last := cam.rd(regTgInterSt) >> 16 & 0xFF
	quiet := time.Now()
	var clock clockCheck
	for {
		select {
		case <-stop:
			return
		default:
		}
		cnt := cam.rd(regTgInterSt) >> 16 & 0xFF
		if cnt == last {
			if time.Since(quiet) > 2*time.Second {
				slog.Warn("camera: no frames for 2s")
				quiet = time.Now()
			}
			time.Sleep(time.Millisecond)
			continue
		}
		last = cnt
		quiet = time.Now()
		if decided, slow, period := clock.tick(quiet, cnt); decided && slow {
			d.raisePLL(period)
		}
		d.tick(&r, aim, frame)
	}
}

// ring is where stream has aimed the DMA: the slot aimed at last, and the one aimed at before it (-1
// before there is one).
type ring struct{ aimed, before int }

// tick is stream's work at a frame tick: aim at the next slot, then hand out the frame that just
// ended, if one did, from the slot it landed in.
func (d *device) tick(r *ring, aim func(slot int), frame func(bayer []byte)) {
	done := landed(r.aimed, r.before, d.filled)
	next := nextSlot(r.aimed, done, r.before)
	d.mark(next)
	aim(next)
	r.before, r.aimed = r.aimed, next
	if done < 0 {
		return // the first tick, an empty first pass, or a frame whose tick the loop did not see
	}
	frame(d.slot(done))
	d.mark(done) // a later frame landing here again is then told from this one
}

// markLen is how many bytes at the end of a slot carry its mark; markByte is the mark's i-th byte, a
// pattern no row of a picture is going to repeat by chance.
const markLen = 32

func markByte(i int) byte { return byte(0x5A ^ i*41) }

func (d *device) slot(i int) []byte { return d.buf[i*frameBytes : (i+1)*frameBytes] }

// mark writes the mark into slot i's last bytes, for the DMA's last line to overwrite.
func (d *device) mark(i int) {
	tail := d.slot(i)[frameBytes-markLen:]
	for j := range tail {
		tail[j] = markByte(j)
	}
}

// filled reports whether a frame has ended in slot i since it was marked.
func (d *device) filled(i int) bool {
	for j, v := range d.slot(i)[frameBytes-markLen:] {
		if v != markByte(j) {
			return true
		}
	}
	return false
}

// landed is the slot the frame that just ended went into: the one aimed at last if it was filled
// (the aim was in time), else the one aimed at before it (it was not, and the ISP kept the older
// address), else -1.
func landed(aimed, before int, filled func(int) bool) int {
	switch {
	case filled(aimed):
		return aimed
	case before >= 0 && filled(before):
		return before
	}
	return -1
}

// nextSlot is the slot to aim at next: not aimed, which the ISP may be filling now if this aim is late,
// nor done, being handed out; with nothing done, not before either. -1 stands for no slot.
func nextSlot(aimed, done, before int) int {
	if done < 0 {
		done = before
	}
	for i := 1; i < slots; i++ {
		if n := (aimed + i) % slots; n != done {
			return n
		}
	}
	return (aimed + 1) % slots // unreachable with three slots
}

// The sensor's clock, and the frame rate with it.
//
// SET_MCLK_PLL does nothing on rook's kernel: kd_sensorlist.c looks its clocks up only when the
// device tree says "cmmclk-always-on", rook's does not, and the clk_set_parent on handles never
// looked up returns without doing anything. camtg stays on the 26 MHz crystal (debugfs's
// clk_summary while streaming: camtg_sel 26000000, univpll_d26 unused), the TG's divide by 2 makes
// 13 MHz of it rather than 24, and the sensor ran at 16 frames a second, not 30. The TG cannot
// pass the 26 MHz through undivided: with CLKCNT 0 the pad is silent and the sensor's open fails
// with EIO. So the sensor's own PLL makes up for it: register 0xf8 is its multiplier less one,
// 0x04 in the driver's init table (24 MHz x 5, the driver's 15 MHz pixel clock); 0x08 (x 9) gives
// 13 MHz x 9, the PLL at 117 MHz against the 120 it was set up for, and 29.3 frames a second on a
// Spot (16.3 before, the picture's level and sharpness as before). It is raised only when the
// first frames show the slow clock, so a kernel that does switch camtg is not overclocked: the
// shortest of the first frame periods, before exposure has lengthened any, as one after a start can
// run long (83 ms seen once where the rest were 61).
const (
	regPLL        = 0xf8
	pllSlowClock  = 0x08
	slowFrame     = 45 * time.Millisecond // a frame at 24 MHz takes 34 ms, at 13 MHz 61
	clockCheckLen = 3                     // frame periods measured; exposure first acts after aeDelay
)

// clockCheck measures the first frame periods after a start, for raisePLL.
type clockCheck struct {
	at       time.Time // the last tick
	cnt      uint32    // its count
	n        int       // single periods measured
	shortest time.Duration
	done     bool
}

// tick takes a tick seen at t with frame count cnt, and reports when the check ends whether the
// sensor is on the slow clock, with the shortest period seen. A gap of more than one count (a tick
// the loop did not see) measures nothing.
func (c *clockCheck) tick(t time.Time, cnt uint32) (decided, slow bool, period time.Duration) {
	if c.done {
		return false, false, 0
	}
	if !c.at.IsZero() && (cnt-c.cnt)&0xFF == 1 {
		if p := t.Sub(c.at); c.n == 0 || p < c.shortest {
			c.shortest = p
		}
		c.n++
	}
	c.at, c.cnt = t, cnt
	if c.n < clockCheckLen {
		return false, false, 0
	}
	c.done = true
	return true, c.shortest > slowFrame, c.shortest
}

var pllSaid sync.Once

// raisePLL sets the sensor's PLL for 30 frames a second on a 13 MHz clock.
func (d *device) raisePLL(period time.Duration) {
	pllSaid.Do(func() {
		slog.Info("camera: the sensor's clock is 13 MHz (camtg was not switched to 48 MHz); its PLL is raised for 30 frames a second",
			"frame", period.Round(time.Millisecond))
	})
	d.setFeature(featSetRegister, regPLL|pllSlowClock<<32)
}

// skip reports whether this frame is left unconverted (convertEvery); exposure still sees it.
func (d *device) skip() bool {
	d.n++
	return d.n <= warmup || d.n%convertEvery != 0
}

// Exposure: shutter in lines (504 is one frame at 30 a second; longer ones slow the frame rate) and
// gain in 1/64, moved together toward a mean of the raw frame.
const (
	aeTarget   = 58 // mean of the 8-bit raw frame
	aeDeadband = 4
	aeDelay    = 2
	aeMinShut  = 6
	aeFrame    = 500
	aeMaxShut  = 1500 // 10 frames a second
	aeMinGain  = 64
	aeMidGain  = 256
	aeMaxGain  = 1024
)

func meter(raw []byte) int {
	sum, n := 0, 0
	for y := 8; y < sensorH-8; y += 6 {
		row := raw[y*sensorW : (y+1)*sensorW]
		for x := 8; x < sensorW-8; x += 5 {
			sum += int(row[x])
			n++
		}
	}
	return sum / max(n, 1)
}

func (d *device) autoExpose(raw []byte) {
	if d.settle > 0 {
		d.settle--
		return
	}
	mean := meter(raw)
	if d.hold.held(float64(mean)) {
		return
	}
	if mean >= aeTarget-aeDeadband && mean <= aeTarget+aeDeadband {
		return
	}
	ratio := math.Min(math.Max(float64(aeTarget)/float64(max(mean, 1)), 0.5), 2)
	want := float64(d.shutter*d.gain) * ratio
	var shutter, gain int
	switch {
	case want <= float64(aeFrame*aeMinGain):
		shutter, gain = int(want/aeMinGain), aeMinGain
	case want <= float64(aeFrame*aeMidGain):
		shutter, gain = aeFrame, int(want/aeFrame)
	case want <= float64(aeMaxShut*aeMidGain):
		shutter, gain = int(want/aeMidGain), aeMidGain
	default:
		shutter, gain = aeMaxShut, int(want/aeMaxShut)
	}
	shutter = min(max(shutter, aeMinShut), aeMaxShut)
	gain = min(max(gain, aeMinGain), aeMaxGain)
	if shutter == d.shutter && gain == d.gain {
		return
	}
	if shutter != d.shutter {
		d.setFeature(featShutter, uint64(shutter))
	}
	if gain != d.gain {
		d.setFeature(featGain, uint64(gain))
	}
	slog.Debug("camera exposure", "mean", mean, "shutter", shutter, "gain", gain)
	d.shutter, d.gain, d.settle = shutter, gain, aeDelay
}

// ---- conversion ----

// tone is how a frame was leveled.
type tone struct {
	gainR, gainB float64
	black, white int // 8-bit raw levels mapped to black and white
}

// convert demosaics one RGGB frame to RGBA at full size.
func convert(raw []byte) (*image.RGBA, tone) {
	t := stats(raw)
	return render(raw, t), t
}

// stats measures gray-world white balance on the 2x2 cells, and the black and white points from the
// green histogram (0.2 % and 99.5 %).
func stats(raw []byte) tone {
	var sumR, sumG, sumB uint64
	var hist [256]int
	n := 0
	for y := 0; y+1 < sensorH; y += 2 {
		r0 := raw[y*sensorW : (y+1)*sensorW]
		r1 := raw[(y+1)*sensorW : (y+2)*sensorW]
		for x := 0; x+1 < sensorW; x += 2 {
			sumR += uint64(r0[x])
			g := (uint32(r0[x+1]) + uint32(r1[x])) / 2
			sumG += uint64(g)
			sumB += uint64(r1[x+1])
			hist[g]++
			n++
		}
	}
	t := tone{gainR: 1, gainB: 1, black: 0, white: 255}
	if sumR > 0 && sumB > 0 {
		t.gainR = math.Min(float64(sumG)/float64(sumR), 3)
		t.gainB = math.Min(float64(sumG)/float64(sumB), 3)
	}
	seen, low := 0, -1
	for v := 0; v < 256; v++ {
		seen += hist[v]
		if low < 0 && seen >= n/500 {
			low = v
		}
		if seen >= n*995/1000 {
			t.white = v
			break
		}
	}
	t.black = min(max(low, 0), 16)
	if t.white < t.black+24 {
		t.white = t.black + 24
	}
	return t
}

// lut maps a raw level (times 4, so a channel gain can carry fractions) to 8-bit output.
func (t tone) lut(gain float64) *[1024]uint8 {
	var l [1024]uint8
	span := float64(t.white - t.black)
	for v := 0; v < 1024; v++ {
		f := (float64(v)/4*gain - float64(t.black)) / span
		f = math.Min(math.Max(f, 0), 1)
		l[v] = uint8(math.Pow(f, 1/2.2)*255 + 0.5)
	}
	return &l
}

// render is bilinear on RGGB: each pixel's missing colors are averaged from its neighbors.
// Values carry two extra bits (times 4) into the lookups.
func render(raw []byte, t tone) *image.RGBA {
	w, h := sensorW, sensorH
	lr, lg, lb := t.lut(t.gainR), t.lut(1), t.lut(t.gainB)
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	at := func(x, y int) uint32 {
		if x < 0 {
			x = 1
		} else if x >= w {
			x = w - 2
		}
		if y < 0 {
			y = 1
		} else if y >= h {
			y = h - 2
		}
		return uint32(raw[y*w+x])
	}
	for y := 0; y < h; y++ {
		inner := y > 0 && y < h-1
		for x := 0; x < w; x++ {
			var r, g, b uint32
			i := y*w + x
			if inner && x > 0 && x < w-1 {
				c := uint32(raw[i])
				up, dn, lf, rt := uint32(raw[i-w]), uint32(raw[i+w]), uint32(raw[i-1]), uint32(raw[i+1])
				switch (y&1)<<1 | x&1 {
				case 0:
					r, g, b = c*4, up+dn+lf+rt, uint32(raw[i-w-1])+uint32(raw[i-w+1])+uint32(raw[i+w-1])+uint32(raw[i+w+1])
				case 1:
					g, r, b = c*4, (lf+rt)*2, (up+dn)*2
				case 2:
					g, b, r = c*4, (lf+rt)*2, (up+dn)*2
				default:
					b, g, r = c*4, up+dn+lf+rt, uint32(raw[i-w-1])+uint32(raw[i-w+1])+uint32(raw[i+w-1])+uint32(raw[i+w+1])
				}
			} else {
				c := at(x, y)
				switch (y&1)<<1 | x&1 {
				case 0:
					r, g, b = c*4, at(x-1, y)+at(x+1, y)+at(x, y-1)+at(x, y+1), at(x-1, y-1)+at(x+1, y-1)+at(x-1, y+1)+at(x+1, y+1)
				case 1:
					g, r, b = c*4, (at(x-1, y)+at(x+1, y))*2, (at(x, y-1)+at(x, y+1))*2
				case 2:
					g, b, r = c*4, (at(x-1, y)+at(x+1, y))*2, (at(x, y-1)+at(x, y+1))*2
				default:
					b, g, r = c*4, at(x-1, y)+at(x+1, y)+at(x, y-1)+at(x, y+1), at(x-1, y-1)+at(x+1, y-1)+at(x-1, y+1)+at(x+1, y+1)
				}
			}
			j := i * 4
			img.Pix[j] = lr[min(r, 1023)]
			img.Pix[j+1] = lg[min(g, 1023)]
			img.Pix[j+2] = lb[min(b, 1023)]
			img.Pix[j+3] = 255
		}
	}
	return img
}

// Full is the frame at full size: the same picture as Image, which is already the sensor's size.
func (f *Frame) Full() *image.RGBA { return f.Image() }

// lumaGrid samples one green pair per grid cell, at the cell's middle, from the RGGB frame.
func lumaGrid(raw []byte, w, h int) []uint8 {
	out := make([]uint8, w*h)
	for gy := range h {
		y := (2*gy + 1) * sensorH / (2 * h) &^ 1 // the top of a 2x2 cell
		for gx := range w {
			x := (2*gx + 1) * sensorW / (2 * w) &^ 1
			if (y+1)*sensorW+x+1 >= len(raw) {
				continue
			}
			g := (uint16(raw[y*sensorW+x+1]) + uint16(raw[(y+1)*sensorW+x])) / 2
			out[gy*w+gx] = uint8(g)
		}
	}
	return out
}

// v4l2Board: the Spot's camera is the V4L2 one on the 6.18 kernel, and the vendor path's on 4.9.
func v4l2Board() (bool, bool) {
	if spotMainline() {
		return true, spotV4L2Available()
	}
	return false, false
}

// RecycleYCbCr is nothing here: this camera makes no YCbCr pictures.
func RecycleYCbCr(*image.YCbCr) {}

// StaleSlots is none here: only the Show's own capture loop leaves stale slots out.
func StaleSlots() int64 { return 0 }
