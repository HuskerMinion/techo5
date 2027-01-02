//go:build !dot && !spot && !panel

// Package camera is the Echo Show's front camera, driven without Android.
//
// The OV02B10 sits behind MediaTek's imgsensor driver (power, clock mux, the init table over
// I2C) and the ISP driver (clocks, register windows, the IMGO DMA). Neither offers V4L2; the
// sensor interface, CSI-2 receiver, timing generator and DMA are programmed here through the ISP
// driver's mmap, the way MediaTek's libcamdrv does on MT8163. docs/camera-research.md has the
// map and the dead ends; cmd/camframe is the standalone version of this file.
//
// Frames arrive as 1600x1200 packed 10-bit Bayer at up to 30 frames a second and are handed out
// two ways: an 800x600 RGBA made on every frame (one pixel per Bayer cell, gray-world white
// balance, a gamma curve) for the live view and the stream, and the packed frame itself, which
// Full() demosaics to 1600x1200 on demand for stills. The sensor runs only while something holds
// it (Acquire), and a little longer, so a run of snapshots does not restart it each time.
package camera

import (
	"errors"
	"fmt"
	"image"
	"log/slog"
	"math"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/gpu"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// sensorSpec is what differs between the two Echo Show 5 generations. Everything else — the
// imgsensor driver that powers the sensor and writes its register table, the CSI-2 receiver, the
// timing generator, the DMA, the picture pipeline — is the same on both.
//
// The 2nd gen (cronos) has an OmniVision OV02B10: 1600x1200 at up to 30 frames a second, the first
// pixel of each Bayer cell red. The 1st gen (checkers) has an OV9734: 1280x720 at up to 30, the
// first pixel blue, and its own exposure limits (framelength 802 lines less a margin of 4, shutter
// from 1 line; both from the driver in the kernel source). The gain scale and its 15.5x ceiling are
// the same on both, and both use one MIPI lane (its settle time: setSettle).
//
// The Show 8 (crown) has the OV9734 as well, so it takes the same profile. Its own kernel says so
// while powering the camera up, read off a unit 2026-09-22:
//
//	[kdSetDriver] :[0][1][1][ov9734_mipi_raw][32]
//	[PowerON]pinSetIdx:0, currSensorName: ov9734_mipi_raw
//
// Worth recording why this needed saying at all: while a Show 8 was still being read as a 1st gen
// Show 5, it picked the right sensor by accident. Telling the boards apart is what turned that into
// a choice someone had to make, and the symptom of making it wrongly is a camera that opens, streams
// nothing, and times out.
type sensorSpec struct {
	w, h       int  // what the sensor hands over
	outW, outH int  // one pixel per Bayer cell: the live view and the stream
	minShut    int  // shortest exposure the driver takes, in lines
	frameLines int  // shutter lines that fit a frame at the sensor's own rate
	maxShut    int  // the longest shutter the exposure loop asks for, in lines: past frameLines the frame rate drops
	blackCap   int  // the most taken as black, on the summed-green scale (blackFor)
	pedestal   int  // the sensor's black level a pixel, taken off before white balance
	blueFirst  bool // the first pixel of each cell is blue, not red
	maxGain    int  // the most gain the driver takes, in 1/64; 0 for aeMaxGain
	ivy        bool // the Smart Display 7's own path (ivy.go)
	v4l2       bool // driven through V4L2 on a mainline kernel (camera_v4l2.go)
}

// hasOV9734 is whether this board carries the OV9734 rather than the OV02B10.
func hasOV9734() bool { return layout.Checkers() || layout.Crown() }

func pickSensor(ov9734 bool) sensorSpec {
	if ov9734 {
		// On the mainline kernel of the 1st gen Show 5 and Show 8 the OV9734 is plain V4L2 too (checkersV4L2).
		return sensorSpec{w: 1280, h: 720, outW: 640, outH: 360, minShut: 1, frameLines: 798, maxShut: 4000,
			blackCap: 64, blueFirst: true, v4l2: layout.CheckersMainline() || layout.CrownMainline()}
	}
	// On the mainline kernel the same OV02B10 is plain V4L2 (camera_v4l2.go, cronosV4L2).
	return sensorSpec{w: 1600, h: 1200, outW: 800, outH: 600, minShut: 4, frameLines: 1200,
		maxShut: longShut(4000, 16000), blackCap: 64, v4l2: layout.CronosMainline()}
}

// athenaSensor is the 2nd gen Show 8's OmniVision OV13855 in its 2x2 binned mode: 2112x1568 at 30
// frames a second, the first pixel of each cell blue (BGGR). A frame is 3209 lines, and the driver
// lets the shutter run to 8 short of that; a longer one would need a longer frame, which the driver
// does not make on its own, so the loop stops there and takes the rest from gain. Its black level is
// 64 a pixel (the darkest 0.1% of a dim room read 64 on every channel, 2026-10-19).
var athenaSensor = sensorSpec{w: 2112, h: 1568, outW: 1056, outH: 784, minShut: 4, frameLines: 3200,
	maxShut: 3200, blackCap: 144, pedestal: 64, blueFirst: true, v4l2: true}

func boardSensor() sensorSpec {
	if layout.AthenaMainline() {
		return athenaSensor
	}
	if layout.ThinkSmart() {
		return thinkSmartSensor
	}
	if layout.Ivy() {
		return ivySensor
	}
	if layout.Amber() {
		return amberSensor
	}
	return pickSensor(hasOV9734())
}

// maxStretch is the most the leveling amplifies a dark frame: past it, the signal is noise.
const maxStretch = 8

// longShut is the longest exposure, in lines: short on Amazon's and LineageOS's kernels, whose drivers
// stop there, and long on the 2nd gen Show 5's mainline kernel, whose driver lets a frame run to about
// half a second in a dark room (16000 lines of 27 us): a longer frame gathers the light that gain
// would only turn into noise, at about two frames a second.
func longShut(short, long int) int {
	if layout.CronosMainline() {
		return long
	}
	return short
}

var sensor = boardSensor()

// v4l2Board is whether this board's camera is the V4L2 one, and whether its chain is there. A 2nd
// gen Show 8 on Amazon's own kernel has neither path TECHO5 knows (its MT8183 ISP is not the
// MT8163's this file programs), so it answers here too, with no camera.
func v4l2Board() (bool, bool) {
	if layout.Athena() && !sensor.v4l2 {
		return true, false
	}
	return sensor.v4l2, sensor.v4l2 && v4l2Available()
}

// Width and Height are the frames handed out.
var Width, Height = sensor.outW, sensor.outH

// ---- the hardware ----

var (
	sensorW, sensorH = sensor.w, sensor.h
	bytesPerLine     = sensorW * 10 / 8 // packed 10-bit Bayer: four pixels in five bytes
	frameBytes       = bytesPerLine * sensorH
)

const (
	slots = 3 // DMA targets in rotation: a finished frame rests two periods

	sensMagic   = 'i'
	nrOpen      = 0
	nrControl   = 20
	nrClose     = 25
	nrSetDriver = 35
	nrSetMCLK   = 60
	nrSetCur    = 70
	nrFeature   = 15
	sensorMain  = 1

	// Sensor features (ACDK_SENSOR_FEATURE_ENUM, from 3000): exposure in lines, gain in 1/64.
	featShutter = 3004
	featGain    = 3006

	ispMagic   = 'k'
	nrIspReset = 0

	ispBase, ispLen       = 0x15000000, 0x10000
	seninfBase, seninfLen = 0x15008000, 0x4000
	mipiBase, mipiLen     = 0x10217000, 0x3000

	// CAM registers (offsets in the CAMINF window).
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

	// SENINF registers (offsets in the SENINF window).
	regSeninfTopCtrl = 0x0000
	regSeninfTopMux  = 0x0008
	regSeninf1Ctrl   = 0x0100
	regSeninf1Mux    = 0x0120
	regTG1PhCnt      = 0x0200
	regTG1SenCk      = 0x0204
	regMipiRxCon38   = 0x0338
	regMipiRxCon3C   = 0x033C
	regMipiRxCon44   = 0x0344
	regMipiRxCon48   = 0x0348
	regNcsi2Ctl      = 0x03A0
	regNcsi2LnrdTim  = 0x03A8
	regNcsi2Dpcm     = 0x03AC
	regNcsi2IntEn    = 0x03B0
	regNcsi2HsrxDbg  = 0x03D8
	regCsi2Ctrl      = 0x0360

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
	_, _, e := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), req, uintptr(arg))
	if e != 0 {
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

func (m *mmio) rd(off uint32) uint32 {
	return atomic.LoadUint32((*uint32)(unsafe.Pointer(&m.mem[off])))
}
func (m *mmio) wr(off, val uint32) {
	atomic.StoreUint32((*uint32)(unsafe.Pointer(&m.mem[off])), val)
}
func (m *mmio) mask(off, clear, set uint32) { m.wr(off, m.rd(off)&^clear|set) }
func (m *mmio) unmap() {
	if m != nil && m.mem != nil {
		syscall.Munmap(m.mem)
	}
}

// device is the open camera: file descriptors, register windows, the frame buffers.
type device struct {
	hold           aeHold // exposure held still through a sudden change, for gestures
	isp, sens, ion int
	cam, sen, mipi *mmio
	buf            []byte
	mva            uint32
	mclk           [3]uint32
	sensorOpen     bool
	iv             *ivyCam  // the Smart Display 7's (ivy.go), on top of the ones above
	v              *v4l2Cam // the mainline kernel's chain (athena); none of the above is used then

	// Exposure control: what is set on the sensor now, and frames to wait before judging it.
	shutter, gain int
	settle        int
}

func open() (*device, error) {
	if sensor.ivy {
		return openIvy()
	}
	d := &device{isp: -1, sens: -1, ion: -1}
	var err error
	if sensor.v4l2 {
		if d.v, err = openV4L2(); err != nil {
			return nil, err
		}
		// A middling exposure to start from, as below.
		d.shutter, d.gain = 1600, 128
		d.v.exposure(d.shutter, d.gain)
		d.settle = aeDelay
		return d, nil
	}
	if d.isp, err = syscall.Open("/dev/camera-isp", syscall.O_RDWR|syscall.O_CLOEXEC, 0); err != nil {
		return nil, fmt.Errorf("open camera-isp: %w", err)
	}
	if d.cam, err = mapWindow(d.isp, ispBase, ispLen); err != nil {
		d.close()
		return nil, err
	}
	if d.sen, err = mapWindow(d.isp, seninfBase, seninfLen); err != nil {
		d.close()
		return nil, err
	}
	if d.mipi, err = mapWindow(d.isp, mipiBase, mipiLen); err != nil {
		d.close()
		return nil, err
	}
	if d.sens, err = syscall.Open("/dev/kd_camera_hw", syscall.O_RDWR|syscall.O_CLOEXEC, 0); err != nil {
		d.close()
		return nil, fmt.Errorf("open kd_camera_hw: %w", err)
	}

	// Sensor master clock: the 48 MHz camtg group, divided by 2 in the SENINF timing generator.
	d.mclk = [3]uint32{1, 1, 0}
	if err := ioctl(d.sens, ioc(3, sensMagic, nrSetMCLK, 12), unsafe.Pointer(&d.mclk[0])); err != nil {
		d.close()
		return nil, fmt.Errorf("SET_MCLK_PLL: %w", err)
	}
	setMCLK1(d.sen, 1)

	// Frame buffers from the ION multimedia heap, mapped for the IMGO port.
	if err := d.allocBuffers(slots*frameBytes, m4uPortIMGO); err != nil {
		d.close()
		return nil, err
	}
	if err := m4uConfig(m4uPortIMGO); err != nil {
		d.close()
		return nil, err
	}

	// Sensor: driver select, power, init table.
	idx := [2]uint32{sensorMain << 16, 0}
	if err := ioctl(d.sens, ioc(3, sensMagic, nrSetDriver, 8), unsafe.Pointer(&idx[0])); err != nil {
		d.close()
		return nil, fmt.Errorf("SET_DRIVER: %w", err)
	}
	cur := uint32(sensorMain)
	ioctl(d.sens, ioc(3, sensMagic, nrSetCur, 4), unsafe.Pointer(&cur))
	if err := ioctl(d.sens, ioc(0, sensMagic, nrOpen, 0), nil); err != nil {
		d.close()
		return nil, fmt.Errorf("sensor open: %w", err)
	}
	d.sensorOpen = true

	d.setupISP()
	setupCSI2(d.sen, d.mipi)

	// Preview mode; the sensor's mode table ends with stream-on.
	window, config := heapNew[[256]byte](), heapNew[[256]byte]()
	ctl := [4]uint32{sensorMain, 0, ptr32(window), ptr32(config)}
	err = ioctl(d.sens, ioc(3, sensMagic, nrControl, 16), unsafe.Pointer(&ctl[0]))
	runtime.KeepAlive(window)
	runtime.KeepAlive(config)
	if err != nil {
		d.close()
		return nil, fmt.Errorf("sensor control: %w", err)
	}
	// A middling exposure to start from; the loop takes it from there.
	d.shutter, d.gain = 600, 128
	d.setFeature(featShutter, uint64(d.shutter))
	d.setFeature(featGain, uint64(d.gain))
	d.settle = aeDelay
	return d, nil
}

// setFeature is KDIMGSENSORIOC_X_FEATURECONCTROL with one integer parameter. The kernel is 64-bit
// and reads the parameter as an unsigned long, so eight bytes go over.
func (d *device) setFeature(id uint32, v uint64) {
	para, size := heapNew[[8]byte](), heapNew[uint32]()
	for i := range para {
		para[i] = byte(v >> (8 * i))
	}
	*size = uint32(len(para))
	ctl := [4]uint32{sensorMain, id, ptr32(para), ptr32(size)}
	err := ioctl(d.sens, ioc(3, sensMagic, nrFeature, 16), unsafe.Pointer(&ctl[0]))
	runtime.KeepAlive(para)
	runtime.KeepAlive(size)
	if err != nil {
		slog.Warn("camera: sensor feature", "id", id, "err", err)
	}
}

// Exposure: the sensor has no automatic mode, so this is it. The frame is metered in zones (meter, in
// exposure.go) and the exposure (shutter lines times gain) is moved toward a target, shutter
// first — up to frameLines, a 30-a-second frame — then gain up to aeMidGain, then longer shutters at
// the cost of frame rate, then the rest of the gain. The picture comes before the rate: gain is noise,
// so it is the last thing traded.
const (
	aeTarget   = 290 // mean of the 10-bit frame to aim for: a lit room, no clipping to speak of
	aeDelay    = 3   // frames between changes: a new exposure takes two frames to show
	aeMinGain  = 64  // 1x
	aeMidGain  = 384 // 6x, before trading frame rate
	aeMaxGain  = 992 // the driver's ceiling, 15.5x
	aeDeadband = 6   // no change inside target ± this
)

// The shortest exposure the sensor takes, the lines that fit one of its frames, and the longest it
// is given (sensorSpec.maxShut: about half a second on the Show 5's mainline kernel, where a dark room
// runs at about two frames a second).
var (
	aeMinShut = sensor.minShut
	aeFrame   = sensor.frameLines
	aeMaxShut = sensor.maxShut
)

// previewShutterLimit keeps a viewed Checkers camera responsive in dim rooms.
// Its original five-frame shutter is preserved for slow users and other boards;
// live previews use one sensor frame period, prioritizing smoother motion.
func previewShutterLimit(maxShut, frameLines int, checkers, live bool) int {
	if checkers && live {
		return min(maxShut, frameLines)
	}
	return maxShut
}

// gainForShorterShutter trades exposure duration for gain where possible, up to the sensor's 15.5x
// ceiling. On Checkers a live preview's shutter is one frame period (798 lines): a dark room's usual
// long exposure (4000 lines at 6x) would want about 30x, so it is held at 15.5x and the live picture is
// about half as bright as the still, the price of a picture that keeps up with movement.
func gainForShorterShutter(shutter, gain, limit int) int {
	return min(aeMaxGain, max(aeMinGain, (shutter*gain+limit/2)/limit))
}

// gainCap is the most gain this board's sensor is asked for.
func gainCap() int {
	if sensor.maxGain > 0 {
		return sensor.maxGain
	}
	return aeMaxGain
}

func (d *device) autoExpose(bayer []byte) {
	maxShut := previewShutterLimit(aeMaxShut, aeFrame, layout.Checkers(), liveUsers.Load() > 0)
	if d.shutter > maxShut {
		// An already-open camera may have settled on a long low-light shutter.
		// Apply the preview cap immediately, even during the settle delay.
		d.setExposure(maxShut, gainForShorterShutter(d.shutter, d.gain, maxShut), -1)
		return
	}
	if d.settle > 0 {
		d.settle--
		return
	}
	mean := int(meter(bayer))
	if d.hold.held(float64(mean)) {
		return
	}
	if mean >= aeTarget-aeDeadband && mean <= aeTarget+aeDeadband {
		return
	}
	// The change wanted, capped to a factor of two per step so a bright window does not swing it.
	ratio := float64(aeTarget) / float64(max(mean, 1))
	if ratio > 2 {
		ratio = 2
	}

	if ratio < 0.5 {
		ratio = 0.5
	}
	want := float64(d.shutter*d.gain) * ratio
	var shutter, gain int
	switch {
	case want <= float64(aeFrame*aeMinGain):
		shutter, gain = int(want/aeMinGain), aeMinGain
	case want <= float64(aeFrame*aeMidGain):
		shutter, gain = aeFrame, int(want)/aeFrame
	case want <= float64(maxShut*aeMidGain):
		shutter, gain = int(want/aeMidGain), aeMidGain
	default:
		shutter, gain = maxShut, int(want/float64(maxShut))
	}
	d.setExposure(min(max(shutter, aeMinShut), maxShut), min(max(gain, aeMinGain), gainCap()), mean)
}

// setExposure asks the sensor for shutter lines and gain, if they changed (mean: the frame's, logged).
func (d *device) setExposure(shutter, gain, mean int) {
	if shutter == d.shutter && gain == d.gain {
		return
	}
	switch {
	case d.v != nil:
		d.v.exposure(shutter, gain)
	case d.iv != nil:
		d.iv.exposure(d, shutter, gain)
	default:
		if shutter != d.shutter {
			d.setFeature(featShutter, uint64(shutter))
		}
		if gain != d.gain {
			d.setFeature(featGain, uint64(gain))
		}
	}
	slog.Debug("camera exposure", "mean", mean, "shutter", shutter, "gain", gain)
	d.shutter, d.gain, d.settle = shutter, gain, aeDelay
}

func (d *device) close() {
	if d.v != nil {
		d.v.close()
		return
	}
	if d.iv != nil {
		d.iv.close(d)
		return
	}
	if d.cam != nil {
		d.cam.mask(regTgVfCon, 1, 0) // view finder off
	}
	if d.sensorOpen {
		ioctl(d.sens, ioc(0, sensMagic, nrClose, 0), nil)
	}
	if d.sen != nil && d.mipi != nil {
		teardownCSI2(d.sen, d.mipi)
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

// allocBuffers takes size bytes from ION, opening it unless it is open, and resolves their address for the
// IMGO, which is port of the M4U.
func (d *device) allocBuffers(size int, port uint32) error {
	var err error
	if d.ion < 0 {
		if d.ion, err = syscall.Open("/dev/ion", syscall.O_RDWR|syscall.O_CLOEXEC, 0); err != nil {
			return fmt.Errorf("open ion: %w", err)
		}
	}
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
	*cfg = ionMMData{MMCmd: ionMMConfigBuffer, Config: ionMMConfig{Handle: a.Handle, ModuleID: port}}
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

// m4uConfig puts the IMGO M4U port into translated mode (MTK_M4U_T_CONFIG_PORT on /proc/m4u).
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

// setupISP programs pass 1: TG -> packer -> IMGO, one byte a pixel, interrupts masked (frame
// sync is the TG's frame counter, polled).
func (d *device) setupISP() {
	cam := d.cam
	ioctl(d.isp, ioc(0, ispMagic, nrIspReset, 0), nil)
	cam.wr(regCtlIntEn, 0)
	cam.wr(regTgVfCon, 0)
	cam.wr(regCtlClkEn, 0x1FFFF)
	cam.wr(regCtlEn1, 1<<0|1<<12) // TG1_EN | PAK_EN: the DMA is fed by the packer
	cam.wr(regCtlEn2, 0)
	cam.wr(regCtlDmaEn, 1<<0)         // IMGO_EN
	cam.wr(regCtlFmtSel, 1<<16|1<<12) // TG1_FMT = RAW10; CAM_OUT_FMT 1 = the packer writes 10-bit packed
	cam.wr(regCtlSel, 0)
	cam.wr(regCtlPixID, 0)               // Bayer, R first
	cam.mask(regCtlMuxSel2, 1<<4, 1<<18) // IMGO_MUX 0 (packer), IMGO_MUX_EN
	cam.wr(regImgoFbc, 0)
	cam.wr(regImgoBase, d.mva)
	cam.wr(regImgoOfst, 0)
	cam.wr(regImgoXsize, uint32(bytesPerLine-1))
	cam.wr(regImgoYsize, uint32(sensorH-1))
	cam.wr(regImgoStride, uint32(bytesPerLine))
	cam.wr(regCtlImgoSize, uint32(sensorW)<<16|uint32(sensorH))
	if cam.rd(regImgoCon) == 0 {
		cam.wr(regImgoCon, 0x80000040)
		cam.wr(regImgoCon2, 0x00200020)
	}
	cam.wr(regTgSenMode, 1<<0|1<<2) // CMOS_EN, SOT_MODE
	cam.wr(regTgVfCon, 1<<12)       // SPDELAY_MODE, continuous
	cam.wr(regTgGrabPxl, uint32(sensorW)<<16)
	cam.wr(regTgGrabLin, uint32(sensorH)<<16)
	cam.wr(regTgPathCfg, 0)
}

// setupCSI2 is SeninfDrvImp's MIPI bring-up for SENINF1/CSI0 feeding TG1: D-PHY analog on, HSRX
// calibration, SENINF1 mux and source, the NCSI2 receiver (1 lane, ECC order 1, setSettle's settle at
// the 364 MHz ISP clock), top mux TG1 <- SENINF1.
func setupCSI2(s, ana *mmio) {
	ana.mask(0x4C, ^uint32(0xFEFBEFBE), 0)
	ana.mask(0x50, ^uint32(0xFEFBEFBE), 0)
	for _, off := range []uint32{0x00, 0x04, 0x08, 0x0C, 0x10} {
		ana.mask(off, 0, 1<<3)
	}
	ana.mask(0x24, 0, 1)
	time.Sleep(30 * time.Microsecond)
	ana.mask(0x20, 0, 3)
	time.Sleep(time.Microsecond)
	for _, off := range []uint32{0x00, 0x04, 0x08, 0x0C, 0x10} {
		ana.mask(off, 0, 1)
	}
	s.wr(regNcsi2HsrxDbg, 0x1F)
	s.mask(regMipiRxCon38, 0, 1)
	s.wr(regMipiRxCon3C, 0x1541)
	s.mask(regMipiRxCon38, 0, 1<<2)
	time.Sleep(500 * time.Microsecond)
	if c44, c48 := s.rd(regMipiRxCon44), s.rd(regMipiRxCon48); c44&0x10001 == 0 || c48&0x101 == 0 {
		slog.Warn("camera: hsrx calibration did not apply", "con44", c44, "con48", c48)
	}
	s.mask(regMipiRxCon38, 1, 0)
	s.wr(regNcsi2HsrxDbg, 0)

	mux := s.rd(regSeninf1Mux)
	mux &^= 0xF<<12 | 1<<8 | 0x3<<28 | 0x3F<<22 | 0x3F<<16 | 1<<10 | 1<<9
	mux |= 1<<31 | 8<<12 | 1<<28 | 0x3B<<22 | 0x3F<<16
	s.wr(regSeninf1Mux, mux)
	s.mask(regSeninf1Ctrl, 0x7<<28|0xF<<12, 1|8<<12)
	s.wr(regNcsi2Dpcm, 0)
	s.wr(regSeninf1Ctrl, s.rd(regSeninf1Ctrl)&0xFFFF0FFF|0x8000)
	setSettle(s, longSettle.Load())
	s.mask(regNcsi2Ctl, 0, 1<<26|1<<16|1<<4|1)
	s.wr(regNcsi2IntEn, 0)
	s.mask(regSeninf1Mux, 0, 3)
	s.mask(regSeninf1Mux, 3, 0)
	s.mask(regSeninfTopMux, 0xF, 0)
}

// How long the receiver waits on the data lane before it looks for the start of a line, in counts of
// 364 MHz, and whether it finds the lane's start by itself (HSRX_DET_EN).
//
// The usual setting is the driver's 85 ns with that detection on. A Show 8 1st gen on Amazon's 4.9
// kernel never saw a frame with it (#1303, dabo53ck, who found the other one): 165 ns with the
// detection off. The driver asks for a 24 MHz sensor clock, but the kernel leaves camtg on the 26 MHz
// crystal (no "cmmclk-always-on" in its device tree, as on the Spot, camera-research.md), so the sensor
// gets 13 MHz and its lane is about half as fast. MIPI's window for this wait (85 ns + 6 bits to
// 145 ns + 10 bits) is about 100 to 170 ns at the full rate, taken as 360 Mbit/s from the driver's 36 MHz
// pixel clock, and 115 to 195 ns at the slow one: 165 ns is inside both.
const (
	settleCounts     = 85 * 364 / 1000
	longSettleCounts = 60
	hsrxDetEn        = 1 << 7
)

// longSettle is whether the long setting is in use: from the start on the Show 8, and whichever of the
// two gave frames last from then on (trySettle).
var longSettle atomic.Bool

func init() { longSettle.Store(layout.Crown()) }

func setSettle(s *mmio, long bool) {
	if long {
		s.mask(regNcsi2Ctl, hsrxDetEn, 0)
		s.wr(regNcsi2LnrdTim, longSettleCounts<<8)
		return
	}
	s.mask(regNcsi2Ctl, 0, hsrxDetEn)
	s.wr(regNcsi2LnrdTim, settleCounts<<8)
}

// trySettle puts the other setting on a running receiver that has given no frame, with the data lane off
// meanwhile and the mux reset after, and reports which it is.
func trySettle(s *mmio) (long bool) {
	long = !longSettle.Load()
	longSettle.Store(long)
	s.mask(regNcsi2Ctl, 1, 0)
	setSettle(s, long)
	s.mask(regNcsi2Ctl, 0, 1)
	s.mask(regSeninf1Mux, 0, 3)
	s.mask(regSeninf1Mux, 3, 0)
	return long
}

// teardownCSI2 is the driver's disable path: receiver lanes off, D-PHY analog off, pads back to
// GPIO mode.
func teardownCSI2(s, ana *mmio) {
	s.mask(regNcsi2Ctl, 0x1F, 0)
	s.mask(regCsi2Ctrl, 0x1F, 0)
	ana.mask(0x24, 1, 0)
	ana.mask(0x20, 1, 0)
	for _, off := range []uint32{0x00, 0x04, 0x08, 0x0C, 0x10} {
		ana.mask(off, 1, 0)
	}
	ana.mask(0x4C, 0, 0x1041041)
	ana.mask(0x50, 0, 0x1041041)
	for _, off := range []uint32{0x00, 0x04, 0x08, 0x0C, 0x10} {
		ana.mask(off, 1<<3, 0)
	}
}

// stream runs the DMA over the slots until stop closes, calling frame with each completed
// frame's Bayer bytes. The TG frame counter (TG_INTER_ST bits 23:16) is the only sync that works
// with interrupts masked; on every tick the DMA is aimed at the next slot, so the one it just
// left is whole and stays untouched for slots-1 more periods.
func (d *device) stream(stop chan struct{}, frame func(bayer []byte)) {
	if d.v != nil {
		d.v.stream(stop, frame)
		return
	}
	if d.iv != nil {
		d.iv.stream(d, stop, frame)
		return
	}
	// The loop has its own thread at a raised priority: it must write the next DMA target within the
	// blanking after each frame starts. One written late has the sensor fill the same slot again, and
	// the slot handed on next still holds the frame from a whole rotation before.
	defer raiseLoopPriority()()
	// Spare Go processors while the loop runs. When its sleep ends the loop's goroutine needs a
	// processor (a P) before it can run a line, and with the encoder, development and the interface
	// keeping every one busy it waited up to a preemption slice (10 ms) for one, whatever its thread's
	// priority: the next target was written late (measured: 34 to 67 wake-ups a minute more than 2 ms
	// late, up to 37 ms, with music playing and a stream encoding). With spares the kernel decides who
	// runs, and it runs this thread first (loopNice). The cost is a few more threads for it to choose from.
	procs := runtime.GOMAXPROCS(0)
	runtime.GOMAXPROCS(procs + spareProcs)
	defer runtime.GOMAXPROCS(procs)
	free := make(chan []byte, handoff)
	handed := make(chan []byte, handoff)
	for range handoff {
		free <- make([]byte, frameBytes)
	}
	worked := make(chan struct{})
	go func() {
		defer close(worked)
		for buf := range handed {
			frame(buf)
			free <- buf
		}
	}()
	defer func() { close(handed); <-worked }()
	cam := d.cam
	cur := 0
	var prints [slots]uint64
	var suspect [slots]bool // targeted by a write that may have come too late to be taken
	logged, leftOut := time.Now(), StaleSlots()
	cam.wr(regImgoBase, d.mva)
	cam.mask(regTgVfCon, 0, 1) // VFDATA_EN
	defer cam.mask(regTgVfCon, 1, 0)
	last := cam.rd(regTgInterSt) >> 16 & 0xFF
	first := true
	quiet := time.Now()
	var tick time.Time              // when the last frame started
	var looked time.Time            // the last look that found no new frame
	period := 60 * time.Millisecond // the sensor's, learnt from the ticks
	window := spinMax               // how long around a frame's start the loop watches, learnt too
	for {
		select {
		case <-stop:
			return
		default:
		}
		cnt := cam.rd(regTgInterSt) >> 16 & 0xFF
		if cnt == last {
			looked = time.Now()
		}
		if cnt == last && !tick.IsZero() {
			// One sleep to just before the next frame is due, then the register is watched without
			// sleeping until it comes: a sleep's wake waits on the Go scheduler, which with every core
			// busy is milliseconds, and the next target has to be written within the blanking.
			since := time.Since(tick)
			if since < period-window {
				sleepHere(period - window - since)
				continue
			}
			if since < period+window {
				continue
			}
		}
		if cnt == last {
			if time.Since(quiet) > 2*time.Second {
				if first && hasOV9734() {
					slog.Warn("camera: no frames for 2s, trying the other settle time", "long", trySettle(d.sen))
				} else {
					slog.Warn("camera: no frames for 2s")
				}
				quiet = time.Now()
			}
			sleepHere(500 * time.Microsecond)
			continue
		}
		last = cnt
		now := time.Now()
		if !tick.IsZero() {
			if d := now.Sub(tick); d > period/2 && d < period*3/2 {
				period += (d - period) / 8
			}
		}
		tick = now
		quiet = now
		done := cur
		cur = (cur + 1) % slots
		cam.wr(regImgoBase, d.mva+uint32(cur*frameBytes))
		// The frame may have started a while before this look found it, and the target written too
		// late: the slot is checked when it comes round (below). A late one widens the watch, and
		// each on time narrows it a little, so it is as short as the sensor's timing allows.
		late := now.Sub(looked) > lateLook
		suspect[cur] = late
		if late {
			window = min(window*2, spinMax)
		} else {
			window = max(window-window/32, spinMin)
		}
		if first {
			first = false // the first tick is the start of the first frame, nothing is complete
			continue
		}
		slot := d.buf[done*frameBytes : (done+1)*frameBytes]
		fp := slotPrint(slot)
		if suspect[done] && fp == prints[done] {
			// Targeted late and not filled since it was last handed on: a frame from a rotation ago,
			// and a viewer sees the picture jump back and catch up. A picture that does not change (a
			// dark room's black) is never taken for one unless the loop was late, when leaving out
			// the same picture again costs nothing.
			suspect[done] = false
			staleSlots.Add(1)
			continue
		}
		suspect[done] = false
		prints[done] = fp
		if n := StaleSlots(); n != leftOut && time.Since(logged) > time.Minute {
			slog.Info("camera: frames left out", "stale", staleSlots.Load(), "behind", busyFrames.Load())
			logged, leftOut = time.Now(), n
		}
		// The loop only copies the frame out: what is done with it (exposure, development, every
		// listener) runs beside it, and a slow one no longer keeps the loop from the next frame.
		select {
		case buf := <-free:
			copy(buf, slot)
			handed <- buf
		default:
			busyFrames.Add(1) // the work behind is two frames behind: this one is left out
		}
	}
}

// handoff is how many copied frames may wait for the work behind the capture loop: one being worked
// on and one waiting, 4.8 MB on a Show 5.
const handoff = 2

// spareProcs is how many Go processors are added while the capture loop runs (see stream).
const spareProcs = 4

// sleepHere sleeps the calling thread in the kernel, so the wake is the kernel's and not a Go timer's:
// a timer is run by another thread at the default priority, which waits its turn behind whatever keeps
// the cores busy. An interrupted sleep only ends early: the loop looks again.
func sleepHere(d time.Duration) {
	ts := unix.NsecToTimespec(int64(d))
	_ = unix.Nanosleep(&ts, nil)
}

// loopNice is the capture loop's thread's nice level while it runs: above everything at the default
// level, and below the speaker's writer (speaker.writeNice, -10), so music and the wake word's chime
// never wait behind the camera.
const loopNice = -5

// raiseLoopPriority locks the calling goroutine to its thread and lowers that thread's nice level
// (PRIO_PROCESS with who 0 is the calling thread), as the speaker's writer does. The returned function
// puts both back. A thread whose level cannot be put back is never handed back to Go's pool: it stays
// locked, and Go retires it with the goroutine.
func raiseLoopPriority() (restore func()) {
	runtime.LockOSThread()
	old, err := unix.Getpriority(unix.PRIO_PROCESS, 0)
	if err != nil || unix.Setpriority(unix.PRIO_PROCESS, 0, loopNice) != nil {
		return runtime.UnlockOSThread
	}
	return func() {
		// getpriority's raw syscall answers 20 - nice; x/sys returns it as is.
		if unix.Setpriority(unix.PRIO_PROCESS, 0, 20-old) == nil {
			runtime.UnlockOSThread()
		}
	}
}

// lateLook is how long before a new frame was found the loop may have last looked for one, and still
// be sure it wrote the next target in time: while it watches it looks continuously.
const lateLook = time.Millisecond

// busyFrames counts frames left out because the work behind the capture loop was that far behind.
var busyFrames atomic.Int64

// spinMin and spinMax bound how long before a frame is due the capture loop wakes and watches for it,
// and how long after it keeps watching. The period is learnt from the frames, and the window from how
// early or late they come: it widens at once for one found late and narrows slowly while they are on
// time. Past the window it looks every half a millisecond.
const (
	spinMin = 1 * time.Millisecond
	spinMax = 4 * time.Millisecond
)

// staleSlots counts frames left out as a slot the sensor did not fill (stream): the loop was late.
var staleSlots atomic.Int64

// StaleSlots is how many frames have been left out since the daemon started: stale, or with the work
// behind the capture loop too far behind to take them.
func StaleSlots() int64 { return staleSlots.Load() + busyFrames.Load() }

// slotPrint fingerprints a DMA slot by eight lines through it, the last among them: a slot the sensor
// did not fill keeps the print it had.
func slotPrint(slot []byte) uint64 {
	h := uint64(14695981039346656037)
	for i := 1; i <= 8; i++ {
		line := sensorH*i/8 - 1
		for _, b := range slot[line*bytesPerLine : (line+1)*bytesPerLine : (line+1)*bytesPerLine][:min(256, bytesPerLine)] {
			h = (h ^ uint64(b)) * 1099511628211
		}
	}
	return h
}

// skip: every frame is converted on the Show; the Smart Display 7 holds back its first (ivy.go).
func (d *device) skip() bool { return d.iv != nil && d.iv.settling(d) }

// ---- conversion ----

// tone is how a frame was leveled: white balance gains and the value that maps to white.
type tone struct {
	gainR, gainB float64
	white        int     // on the 11-bit scale of a summed green pair
	black        int     // on the same scale: what maps to black (blackFor)
	gamma        float64 // output gamma: steeper for a backlit frame (gammaFor)
}

// unpackLine expands one packed line into 10-bit samples, four pixels from every five bytes,
// least significant bits first (the packer's order).
func unpackLine(line []byte, dst []uint16) {
	for i, j := 0, 0; i+5 <= len(line) && j+4 <= len(dst); i, j = i+5, j+4 {
		b0, b1, b2, b3, b4 := uint16(line[i]), uint16(line[i+1]), uint16(line[i+2]), uint16(line[i+3]), uint16(line[i+4])
		dst[j] = b0 | (b1&3)<<8
		dst[j+1] = b1>>2 | (b2&0xF)<<6
		dst[j+2] = b2>>4 | (b3&0x3F)<<4
		dst[j+3] = b3>>6 | b4<<2
	}
}

// convert turns one packed frame into a half-size RGBA picture and the tone it was leveled with.
func convert(raw []byte) (*image.RGBA, tone) {
	t := stats(raw)
	return render(raw, t), t
}

// stats levels one frame: gray-world white balance, the darkest 0.1% at black (within reason), the
// top percentile at white, gamma 1/1.8 or steeper for a backlit frame.
func stats(raw []byte) tone { return sample(raw, statsStep) }

// statsStep is how many cells the measurement moves on by. Levels and white balance come from a
// sixteenth of the frame; sampling every cell measures the same picture for four times the work.
const statsStep = 2

func sample(raw []byte, step int) tone { return sampleIn(raw, step, streamed()) }

// sampleIn is sample over a frame of the given size; it walks the Bayer cells, half the pixels each way.
func sampleIn(raw []byte, step int, geo geometry) tone {
	return sampleWith(raw, step, geo, step%2 != 0)
}

// sampleInUnpacking is sampleIn through whole unpacked lines, whatever the step (the tests' reference).
func sampleInUnpacking(raw []byte, step int, geo geometry) tone {
	return sampleWith(raw, step, geo, true)
}

func sampleWith(raw []byte, step int, geo geometry, unpack bool) tone {
	cellsW, cellsH := geo.w/2, geo.h/2
	var row0, row1 []uint16
	if unpack {
		row0, row1 = make([]uint16, geo.w), make([]uint16, geo.w)
	}
	var sumR, sumG, sumB uint64
	var hist, center [2048]int
	taken, middle := 0, 0
	for y := 0; y < cellsH; y += step {
		l0, l1 := raw[(2*y)*geo.bpl:(2*y+1)*geo.bpl], raw[(2*y+1)*geo.bpl:(2*y+2)*geo.bpl]
		if row0 != nil {
			unpackLine(l0, row0)
			unpackLine(l1, row1)
		}
		down := y >= cellsH/4 && y < cellsH*3/4
		for x := 0; x < cellsW; x += step {
			var r, g, b uint16
			if row0 == nil {
				// An even step takes cells that start a 5-byte group (four pixels, two cells):
				// its first two pixels, read straight from the packed line rather than the whole
				// line unpacked for them, which cost as much as the rest of the frame's work.
				i := x / 2 * 5
				a0, a1, a2 := uint16(l0[i]), uint16(l0[i+1]), uint16(l0[i+2])
				b0, b1, b2 := uint16(l1[i]), uint16(l1[i+1]), uint16(l1[i+2])
				r, b = a0|(a1&3)<<8, b1>>2|(b2&0xF)<<6
				g = (a1>>2 | (a2&0xF)<<6) + (b0 | (b1&3)<<8)
			} else {
				r, g, b = row0[2*x], row0[2*x+1]+row1[2*x], row1[2*x+1]
			}
			if sensor.blueFirst {
				r, b = b, r
			}
			sumR += uint64(r)
			sumG += uint64(g)
			sumB += uint64(b)
			hist[g]++
			taken++
			if down && x >= cellsW/4 && x < cellsW*3/4 {
				center[g]++
				middle++
			}
		}
	}
	n := float64(taken)
	t := tone{gainR: 1, gainB: 1, white: 1, gamma: gammaNormal}
	// On the summed scale, less the sensor's own black: with it left in, every channel looks alike in
	// a dim room and the gains stay near 1 whatever the cast.
	ped := float64(2 * sensor.pedestal)
	avgR, avgG, avgB := float64(sumR)*2/n-ped, float64(sumG)/n-ped, float64(sumB)*2/n-ped
	if avgR > 1 && avgB > 1 && avgG > 1 {
		// Quantized so a steady scene keeps asking for the tables it already has.
		t.gainR = math.Round(avgG/avgR*256) / 256
		t.gainB = math.Round(avgG/avgB*256) / 256
	}
	seen, low := 0, -1
	for v := 0; v < len(hist); v++ {
		seen += hist[v]
		if low < 0 && seen >= taken/1000 {
			low = v
		}
		if seen >= taken*99/100 {
			t.white = v
			break
		}
	}
	median, half := 0, middle/2
	for v, seen := 0, 0; v < len(center); v++ {
		if seen += center[v]; seen >= half {
			median = v
			break
		}
	}
	// The leveling stretches the white point to full scale, but no more than maxStretch: a frame too dark
	// to show is shown dark, not its noise stretched to a white screen.
	if floor := 2*sensor.pedestal + (2046-2*sensor.pedestal)/maxStretch; t.white < floor {
		t.white = floor
	}
	t.gamma = gammaFor(median-2*sensor.pedestal, t.white-2*sensor.pedestal)
	t.black = blackFor(low, t.white)
	return t
}

// render paints the half-size picture: one pixel per Bayer cell, the two greens summed.
// Checkers spreads independent rows across four cores, because its live preview
// would otherwise spend much of each frame unpacking Bayer pixels on one core.
func render(raw []byte, t tone) *image.RGBA {
	workers := 1
	if layout.Checkers() {
		workers = min(4, runtime.GOMAXPROCS(0))
	}
	return renderWithWorkers(raw, t, workers)
}

// renderWithWorkers builds an identical frame whether rows are painted serially or
// in parallel. Each worker owns separate row scratch and disjoint output rows.
func renderWithWorkers(raw []byte, t tone, workers int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, Width, Height))
	lut := t.tables()
	if workers < 2 || Height < 64 {
		renderRows(img, raw, lut, 0, Height)
		return img
	}
	workers = min(workers, Height)
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		from, to := i*Height/workers, (i+1)*Height/workers
		go func() {
			defer wg.Done()
			renderRows(img, raw, lut, from, to)
		}()
	}
	wg.Wait()
	return img
}

func renderRows(img *image.RGBA, raw []byte, lut *[3][2048]uint8, from, to int) {
	row0 := make([]uint16, sensorW)
	row1 := make([]uint16, sensorW)
	for y := from; y < to; y++ {
		unpackLine(raw[(2*y)*bytesPerLine:(2*y+1)*bytesPerLine], row0)
		unpackLine(raw[(2*y+1)*bytesPerLine:(2*y+2)*bytesPerLine], row1)
		pix := img.Pix[y*img.Stride:]
		for x := 0; x < Width; x++ {
			r := row0[2*x]
			g := row0[2*x+1] + row1[2*x]
			b := row1[2*x+1]
			if sensor.blueFirst {
				r, b = b, r
			}
			j := x * 4
			pix[j] = lut[0][r<<1]
			pix[j+1] = lut[1][g]
			pix[j+2] = lut[2][b<<1]
			pix[j+3] = 255
		}
	}
}

// tables are per-channel lookups from an 11-bit level to an 8-bit output: gain, scale to white,
// gamma.
func (t tone) tables() *[3][2048]uint8 {
	lutCache.Lock()
	defer lutCache.Unlock()
	if lutCache.built != nil && lutCache.t == t {
		return lutCache.built
	}
	var lut [3][2048]uint8
	for ch, gain := range []float64{t.gainR, 1, t.gainB} {
		for v := 0; v < 2048; v++ {
			f := float64(v-t.black) * gain / float64(t.white-t.black)
			if f < 0 {
				f = 0
			}
			if f > 1 {
				f = 1
			}
			lut[ch][v] = uint8(math.Pow(f, t.gamma)*255 + 0.5)
		}
	}
	lutCache.t, lutCache.built = t, &lut
	return &lut
}

var lutCache struct {
	sync.Mutex
	t     tone
	built *[3][2048]uint8
}

// Full demosaics the frame at the sensor's own size: bilinear, each pixel's missing two colors averaged from its neighbors, leveled the way the
// half-size picture was, the edges mirrored. Rows are done in bands across every core, two pixels a
// step, and the result kept on the frame, so every viewer of a frame shares one development.
func (f *Frame) Full() *image.RGBA {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.raw == nil {
		return f.rgba
	}
	if f.developed != nil {
		return f.developed
	}
	g := streamed()
	w, h := g.w, g.h
	luts := f.level().tables()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	bands := runtime.NumCPU()
	var wg sync.WaitGroup
	for b := range bands {
		y0, y1 := h*b/bands, h*(b+1)/bands
		wg.Add(1)
		go func() {
			defer wg.Done()
			// Each band unpacks its rows and the ones either side it reads into a buffer of its
			// own; overlapping rows are unpacked twice, which is cheaper than waiting for the
			// neighbors, and no band writes memory another reads.
			lo, hi := max(y0-1, 0), min(y1+1, h)
			px := make([]uint16, (hi-lo)*w)
			for y := lo; y < hi; y++ {
				unpackLine(f.raw[y*g.bpl:(y+1)*g.bpl], px[(y-lo)*w:(y-lo+1)*w])
			}
			for y := y0; y < y1; y++ {
				developRow(img.Pix[y*img.Stride:], px, lo, w, h, y, luts)
			}
		}()
	}
	wg.Wait()
	f.developed = img
	return img
}

// developRow is one row of Full: the pixel and its neighbors in the rows above and below (mirrored at
// the edges, row 1 standing for row -1 and the next-to-last for the one past the end), and the same
// for columns. px holds rows from lo on.
func developRow(out []uint8, px []uint16, lo, w, h, y int, luts *[3][2048]uint8) {
	ym, yp := y-1, y+1
	if ym < 0 {
		ym = 1
	}
	if yp >= h {
		yp = h - 2
	}
	ym, y0, yp := ym-lo, y-lo, yp-lo
	up, cur, dn := px[ym*w:ym*w+w], px[y0*w:y0*w+w], px[yp*w:yp*w+w]
	swap := sensor.blueFirst
	lr, lg, lb := &luts[0], &luts[1], &luts[2]
	put := func(x int, r, g, b uint32) {
		if swap {
			r, b = b, r
		}
		// The tables run on the 11-bit scale of a summed green pair; single samples double up.
		j := x * 4
		out[j] = lr[r<<1]
		out[j+1] = lg[g<<1]
		out[j+2] = lb[b<<1]
		out[j+3] = 255
	}
	for x := 0; x < w; x += 2 {
		xm, xp, xpp := x-1, x+1, x+2
		if xm < 0 {
			xm = 1
		}
		if xpp >= w {
			xpp = w - 2
		}
		c0, c1 := uint32(cur[x]), uint32(cur[xp])
		l0, r1 := uint32(cur[xm]), uint32(cur[xpp])
		u0, u1, d0, d1 := uint32(up[x]), uint32(up[xp]), uint32(dn[x]), uint32(dn[xp])
		um, dm, upp, dpp := uint32(up[xm]), uint32(dn[xm]), uint32(up[xpp]), uint32(dn[xpp])
		if y&1 == 0 {
			// A red row: red at x, green at x+1.
			put(x, c0, (l0+c1+u0+d0)/4, (um+u1+dm+d1)/4)
			put(xp, (c0+r1)/2, c1, (u1+d1)/2)
		} else {
			// A blue row: green at x, blue at x+1.
			put(x, (u0+d0)/2, c0, (l0+c1)/2)
			put(xp, (u0+upp+d0+dpp)/4, (c0+r1+u1+d1)/4, c1)
		}
	}
}

// FullYUYV develops the frame as Full does, straight into YUYV, w*2 bytes a row in dst, for a JPEG
// encoder that takes YUYV (hardware/jpegenc). Each band develops a row at a time into a row of its own
// and converts it from there, so no full-size RGBA picture goes through memory on the way. Full range
// BT.601, as JFIF has it; the chroma of each pair of pixels is their average. A frame Full has already
// developed is converted from that. false if the frame is not a raw one or dst is too small.
func (f *Frame) FullYUYV(dst []byte) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	g := streamed()
	w, h := g.w, g.h
	if f.raw == nil || len(dst) < w*h*2 || w%2 != 0 {
		return false
	}
	luts := f.level().tables()
	img := f.developed
	bands := runtime.NumCPU()
	var wg sync.WaitGroup
	for b := range bands {
		y0, y1 := h*b/bands, h*(b+1)/bands
		wg.Add(1)
		go func() {
			defer wg.Done()
			if img != nil {
				for y := y0; y < y1; y++ {
					rgbaToYUYV(dst[y*w*2:(y+1)*w*2], img.Pix[y*img.Stride:y*img.Stride+w*4])
				}
				return
			}
			lo, hi := max(y0-1, 0), min(y1+1, h)
			px := make([]uint16, (hi-lo)*w)
			for y := lo; y < hi; y++ {
				unpackLine(f.raw[y*g.bpl:(y+1)*g.bpl], px[(y-lo)*w:(y-lo+1)*w])
			}
			row := make([]uint8, w*4)
			for y := y0; y < y1; y++ {
				developRow(row, px, lo, w, h, y, luts)
				rgbaToYUYV(dst[y*w*2:(y+1)*w*2], row)
			}
		}()
	}
	wg.Wait()
	return true
}

// gpuDevelops is whether GPUYUYV develops frames on the GPU: on the 2nd gen Show 8, the one board whose
// camera pages have a JPEG encoder to hand the GPU's picture to.
var gpuDevelops = layout.AthenaMainline()

// GPUYUYV develops the frame as FullYUYV does, on the GPU (gpu.DevelopDMABuf), into a buffer of the
// GPU's, and returns that buffer's dmabuf (stride bytes a row) for the JPEG encoder to read in place:
// the picture never comes back through the cores, which read GPU memory uncached on these SoCs. The
// buffer and its descriptor stay the gpu package's and are reused by the next development, so the
// caller encodes it before it develops another frame. ok is false where frames are not developed on
// the GPU, there is no GPU helper, or it failed; the caller then develops on the cores.
func (f *Frame) GPUYUYV() (fd, stride, w, h int, ok bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.raw == nil || !gpuDevelops || !gpu.Available() {
		return -1, 0, 0, 0, false
	}
	g := streamed()
	fd, stride, err := gpu.DevelopDMABuf(f.raw, g.w, g.h, g.bpl, f.level().tables(), sensor.blueFirst)
	if err != nil {
		slog.Debug("camera: gpu development", "err", err)
		return -1, 0, 0, 0, false
	}
	return fd, stride, g.w, g.h, true
}

// rgbaToYUYV is one row of RGBA as YUYV, two pixels a step.
func rgbaToYUYV(out, src []uint8) {
	for len(out) >= 4 && len(src) >= 8 {
		r0, g0, b0 := int32(src[0]), int32(src[1]), int32(src[2])
		r1, g1, b1 := int32(src[4]), int32(src[5]), int32(src[6])
		r, g, b := r0+r1, g0+g1, b0+b1
		out[0] = uint8((19595*r0 + 38470*g0 + 7471*b0 + 1<<15) >> 16)
		out[1] = clamp8((-11059*r - 21709*g + 32768*b + 257<<16) >> 17)
		out[2] = uint8((19595*r1 + 38470*g1 + 7471*b1 + 1<<15) >> 16)
		out[3] = clamp8((32768*r - 27439*g - 5329*b + 257<<16) >> 17)
		out, src = out[4:], src[8:]
	}
}

func clamp8(v int32) uint8 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return uint8(v)
}

// lumaGrid samples one green pair per grid cell, at the cell's middle, from the packed frame: the
// Bayer cell (x, y) is pixels (2x, 2y) to (2x+1, 2y+1), and its greens are (2x+1, 2y) and (2x, 2y+1).
func lumaGrid(raw []byte, w, h int) []uint8 {
	out := make([]uint8, w*h)
	px := func(line []byte, x int) uint16 {
		i := x / 4 * 5
		if i+4 >= len(line) {
			return 0
		}
		b := line[i : i+5]
		switch x % 4 {
		case 0:
			return uint16(b[0]) | uint16(b[1]&3)<<8
		case 1:
			return uint16(b[1])>>2 | uint16(b[2]&0xF)<<6
		case 2:
			return uint16(b[2])>>4 | uint16(b[3]&0x3F)<<4
		}
		return uint16(b[3])>>6 | uint16(b[4])<<2
	}
	for gy := range h {
		y := (2*gy + 1) * Height / (2 * h)
		if (2*y+2)*bytesPerLine > len(raw) {
			continue
		}
		row0 := raw[(2*y)*bytesPerLine : (2*y+1)*bytesPerLine]
		row1 := raw[(2*y+1)*bytesPerLine : (2*y+2)*bytesPerLine]
		for gx := range w {
			x := (2*gx + 1) * Width / (2 * w)
			g := px(row0, 2*x+1) + px(row1, 2*x) // 11 bits
			// Less the sensor's black level, so a dark room reads as dark on every sensor:
			// presence and the palm gesture judge texture against the mean.
			g -= min(g, uint16(2*sensor.pedestal))
			out[gy*w+gx] = uint8(min(g>>3, 255))
		}
	}
	return out
}

// streamed is the geometry of the frames the stream hands out.
func streamed() geometry { return geometry{sensorW, sensorH, bytesPerLine} }

// geometry is a packed frame's size: the sensor's pixels, and its bytes a line.
type geometry struct{ w, h, bpl int }

// Dims is the frame's size: the sensor's whole frame; 0 for a frame with nothing in it.
func (f *Frame) Dims() (w, h int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.raw == nil {
		return 0, 0
	}
	return sensorW, sensorH
}
