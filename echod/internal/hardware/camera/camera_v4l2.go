//go:build !dot && !spot && !panel

package camera

// The Echo Show 8 2nd gen (athena) on its mainline kernel: the OV13855 behind MediaTek's sensor
// interface (seninf) and CAMSV, all plain V4L2 (tools/linux/athena/kernel/patches/patch-camera.py).
// CAMSV writes the frame as MediaTek packs 10-bit Bayer, least significant bits first, which is the
// Show 5's IMGO layout too: everything from the frame on (metering, levels, render, Full, the luma
// grid) is shared, and this file only opens the chain, streams it and sets the sensor's exposure.
//
// The chain is found by name in sysfs: the sensor subdevice "ov13855 <bus>-0036", the seninf
// "<addr>.seninf", the CAMSV subdevice "<addr>.camsv" and its video node "<addr>.camsv video stream".
// The links are fixed in the device tree; only the formats are set, the same size all along.

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

const (
	v4l2BufCaptureMplane = 9 // V4L2_BUF_TYPE_VIDEO_CAPTURE_MPLANE
	v4l2MemoryMmap       = 1
	v4l2FieldNone        = 1
	v4l2FormatActive     = 1

	v4l2MemoryFlagNonCoherent = 1 // V4L2_MEMORY_FLAG_NON_COHERENT, in v4l2_requestbuffers.flags

	mbusSBGGR10 = 0x3007     // MEDIA_BUS_FMT_SBGGR10_1X10
	pixSBGGR10P = 0x41414270 // 'pBAA': what CAMSV advertises for its packed 10-bit output
	mbusSRGGB10 = 0x300f     // MEDIA_BUS_FMT_SRGGB10_1X10: the OV02B10 with its HV mirror
	pixSRGGB10P = 0x41415270 // 'pRAA': the MT8163 IMGO's packed 10-bit (its PAK, the Show 5's layout)

	cidExposure   = 0x00980911 // V4L2_CID_EXPOSURE, in lines
	cidAnalogGain = 0x009e0903 // V4L2_CID_ANALOGUE_GAIN, 128 = 1x on the OV13855
	cidVblank     = 0x009e0901 // V4L2_CID_VBLANK, in lines

	v4l2Bufs = 4
)

// v4l2Sysfs is where the nodes are looked up; a test points it elsewhere.
var v4l2Sysfs = "/sys/class/video4linux"

// v4l2Spec is what one board's plain V4L2 chain is called and how it is driven: the sensor subdevice's
// name prefix, the capture block's name suffix (its video node is that name + " video stream"), the bus
// and pixel codes, how the Show 5's 1/64 gain steps map onto the sensor's, and whether a shutter past
// the frame needs the frame stretched first (VBLANK) because the driver caps the exposure at it.
type v4l2Spec struct {
	sensor, capture string
	what            string // the sensor, for the error when it did not answer
	mbus, pix       uint32
	gain            func(int) int32
	vblank          bool
	// With vblank: margin is how many lines short of the frame the driver stops the shutter, and extra
	// how many lines the sensor's own frame has past sensorSpec.frameLines.
	margin, extra int
	hint          string // what the kernel needs when the video node takes another format
}

// athenaV4L2: the 2nd gen Show 8 (OV13855 -> seninf -> CAMSV). 128 is 1x, so the 1/64 steps double.
var athenaV4L2 = v4l2Spec{sensor: "ov13855 ", capture: ".camsv", what: "OV13855", mbus: mbusSBGGR10,
	pix: pixSBGGR10P, gain: func(g int) int32 { return int32(g * 2) }, hint: " (the kernel needs mtk_camsv.out_mode=1)"}

// cronosV4L2: the 2nd gen Show 5 on its mainline kernel (OV02B10 -> seninf -> the MT8163's Pass-1
// TG1/PAK/IMGO, patches 0019-0022). The OV02B10's analog gain is 16 for 1x up to 0xf8; its driver caps
// the exposure at the frame's lines less 7, so a longer shutter stretches the frame first (VBLANK).
var cronosV4L2 = v4l2Spec{sensor: "ov02b10 ", capture: ".cam", what: "OV02B10", mbus: mbusSRGGB10,
	pix: pixSRGGB10P, gain: func(g int) int32 { return int32(min(max(g/4, 0x10), 0xf8)) }, vblank: true,
	margin: ov02b10Margin, extra: 36}

// ov02b10Margin is the OV02B10 driver's exposure margin: the shutter runs to the frame's lines less it.
const ov02b10Margin = 7

// checkersV4L2: the 1st gen Show 5, and the 1st gen Show 8 with the same sensor, on their mainline kernel (OV9734 -> the same seninf and Pass-1 as
// cronos, patches 0019-0022 and 0057). The driver's 1280x720 mode is BGGR, as Amazon's 4.9 driver
// declares the sensor (SENSOR_OUTPUT_FORMAT_RAW_B). Analog gain is 0x10 for 1x up to 0xf8, the 1/64
// steps over four, as Amazon's gain2reg. The frame is 802 lines and the shutter stops 4 short of it.
// Not yet run on a unit.
var checkersV4L2 = v4l2Spec{sensor: "ov9734 ", capture: ".cam", what: "OV9734", mbus: mbusSBGGR10,
	pix: pixSBGGR10P, gain: func(g int) int32 { return int32(min(max(g/4, 0x10), 0xf8)) }, vblank: true,
	margin: 4, extra: 4}

// v4l2SpecFor is this board's chain; a variable so a test can stand in the other board.
var v4l2SpecFor = func() v4l2Spec {
	if layout.CronosMainline() {
		return cronosV4L2
	}
	if layout.CheckersMainline() || layout.CrownMainline() {
		return checkersV4L2
	}
	return athenaV4L2
}

func vioc(dir, nr, size uintptr) uintptr { return dir<<30 | size<<16 | 'V'<<8 | nr }

var wordSize = unsafe.Sizeof(uintptr(0))

// v4l2_buffer and v4l2_plane are the only structures here whose layout depends on the ABI. 32-bit
// (the daemon on the unit, through the kernel's compat layer, with the time32 layout): the m union
// at 52, 68 bytes; a plane 60. 64-bit (tests on the build host): the timeval is 16 bytes, m at 64,
// 88 bytes; a plane 64.
type bufLayout struct{ size, seq, mOff, length, planeSize uintptr }

func v4l2Layout() bufLayout {
	if wordSize == 8 {
		return bufLayout{size: 88, seq: 56, mOff: 64, length: 72, planeSize: 64}
	}
	return bufLayout{size: 68, seq: 44, mOff: 52, length: 56, planeSize: 60}
}

func le32(b []byte, off uintptr) uint32 {
	return uint32(b[off]) | uint32(b[off+1])<<8 | uint32(b[off+2])<<16 | uint32(b[off+3])<<24
}

func put32(b []byte, off uintptr, v uint32) {
	b[off], b[off+1], b[off+2], b[off+3] = byte(v), byte(v>>8), byte(v>>16), byte(v>>24)
}

// v4l2Node is the /dev path of the video4linux node whose name matches.
func v4l2Node(match func(string) bool) (string, string) {
	dirs, _ := filepath.Glob(v4l2Sysfs + "/*")
	for _, d := range dirs {
		n, err := os.ReadFile(d + "/name")
		if err != nil {
			continue
		}
		if name := strings.TrimSpace(string(n)); match(name) {
			return "/dev/" + filepath.Base(d), name
		}
	}
	return "", ""
}

type v4l2Chain struct{ sensor, seninf, camsv, video string }

func findChain() (v4l2Chain, error) {
	var c v4l2Chain
	var camsvName string
	spec := v4l2SpecFor()
	c.sensor, _ = v4l2Node(func(s string) bool { return strings.HasPrefix(s, spec.sensor) })
	c.seninf, _ = v4l2Node(func(s string) bool { return strings.HasSuffix(s, ".seninf") })
	c.camsv, camsvName = v4l2Node(func(s string) bool { return strings.HasSuffix(s, spec.capture) })
	if camsvName != "" {
		c.video, _ = v4l2Node(func(s string) bool { return s == camsvName+" video stream" })
	}
	switch {
	case c.sensor == "":
		return c, fmt.Errorf("no %s (the sensor did not answer when the kernel started: was the camera muted?)", spec.what)
	case c.seninf == "" || c.camsv == "" || c.video == "":
		return c, errors.New("the camera's receive chain is missing")
	}
	return c, nil
}

// v4l2Available is whether the whole chain is there.
func v4l2Available() bool {
	availMu.Lock()
	defer availMu.Unlock()
	if now := time.Now(); availAt.IsZero() || now.Sub(availAt) >= availFor {
		availAt, availWas = now, v4l2Look()
	}
	return availWas
}

// availFor is how long the last look for the chain's nodes is taken as it found them. The screen
// asks on every frame it draws, and each look reads the name of every V4L2 node in sysfs, dozens of
// them on a CAMSS board: several milliseconds of each frame of a scroll, for an answer that changes
// only when the sensor comes or goes.
const availFor = 2 * time.Second

var (
	availMu  sync.Mutex
	availAt  time.Time
	availWas bool
)

// v4l2Look is whether the chain's nodes are all there now.
func v4l2Look() bool {
	if camssBoard() {
		_, err := findCAMSS()
		return err == nil
	}
	_, err := findChain()
	return err == nil
}

// v4l2Cam is one run of the chain: its nodes open, the buffers mapped and queued.
type v4l2Cam struct {
	sensor, seninf, camsv, video int
	maps                         [][]byte
	lay                          bufLayout
	buf                          *[88]byte // one v4l2_buffer, reused; the larger layout fits both
	plane                        *[64]byte

	// What another board's chain differs in (camera_camss.go); zero on athena. more are the rest of its
	// nodes, closed with the others. gain turns the Show 5's 1/64 gain steps into the sensor's own,
	// where that is not the OV13855's. rawBytes is the size of a frame as the driver hands it over, and
	// repack what makes the packed frame everything downstream reads out of it, where the two differ.
	more     []int
	gain     func(int) int32
	rawBytes int
	repack   func(raw []byte) []byte
	// vblank: the sensor's exposure is capped at its frame, which stretch sets to fit the shutter.
	vblank        bool
	margin, extra int   // v4l2Spec's
	vblankSet     int32 // the VBLANK last written, so an unchanged frame is not written again
}

func subdevFormat(fd int, pad, w, h, code uint32) error {
	var b [88]byte // v4l2_subdev_format: no pointers, the same on every ABI
	put32(b[:], 0, v4l2FormatActive)
	put32(b[:], 4, pad)
	put32(b[:], 8, w)
	put32(b[:], 12, h)
	put32(b[:], 16, code)
	put32(b[:], 20, v4l2FieldNone)
	if err := ioctl(fd, vioc(3, 5, 88), unsafe.Pointer(&b[0])); err != nil {
		return err
	}
	if le32(b[:], 8) != w || le32(b[:], 12) != h || le32(b[:], 16) != code {
		return fmt.Errorf("pad %d took %dx%d %#x", pad, le32(b[:], 8), le32(b[:], 12), le32(b[:], 16))
	}
	return nil
}

func setCtrl(fd int, id uint32, v int32) error {
	var b [8]byte
	put32(b[:], 0, id)
	put32(b[:], 4, uint32(v))
	return ioctl(fd, vioc(3, 28, 8), unsafe.Pointer(&b[0]))
}

func openV4L2() (*v4l2Cam, error) {
	if camssBoard() {
		return openCAMSS()
	}
	chain, err := findChain()
	if err != nil {
		return nil, err
	}
	spec := v4l2SpecFor()
	v := &v4l2Cam{sensor: -1, seninf: -1, camsv: -1, video: -1, lay: v4l2Layout(),
		buf: heapNew[[88]byte](), plane: heapNew[[64]byte](), gain: spec.gain, vblank: spec.vblank,
		margin: spec.margin, extra: spec.extra}
	for _, o := range []struct {
		fd   *int
		path string
	}{{&v.sensor, chain.sensor}, {&v.seninf, chain.seninf}, {&v.camsv, chain.camsv}, {&v.video, chain.video}} {
		if *o.fd, err = syscall.Open(o.path, syscall.O_RDWR|syscall.O_CLOEXEC, 0); err != nil {
			v.close()
			return nil, fmt.Errorf("open %s: %w", o.path, err)
		}
	}
	w, h := uint32(sensorW), uint32(sensorH)
	for _, s := range []struct {
		fd   int
		pad  uint32
		what string
	}{{v.sensor, 0, "sensor"}, {v.seninf, 0, "seninf"}, {v.camsv, 0, "camsv"}} {
		if err := subdevFormat(s.fd, s.pad, w, h, spec.mbus); err != nil {
			v.close()
			return nil, fmt.Errorf("camera %s format: %w", s.what, err)
		}
	}

	f := make([]byte, wordSize+200) // v4l2_format: the union follows the type, aligned to a word
	u := wordSize
	put32(f, 0, v4l2BufCaptureMplane)
	put32(f, u, w)
	put32(f, u+4, h)
	put32(f, u+8, spec.pix)
	put32(f, u+12, v4l2FieldNone)
	if err := ioctl(v.video, vioc(3, 5, wordSize+200), unsafe.Pointer(&f[0])); err != nil {
		v.close()
		return nil, fmt.Errorf("camera video format: %w", err)
	}
	if pix, bpl := le32(f, u+8), le32(f, u+24); pix != spec.pix || int(bpl) != bytesPerLine {
		v.close()
		return nil, fmt.Errorf("camera video format: %#x with %d bytes a line, want packed 10-bit at %d%s",
			pix, bpl, bytesPerLine, spec.hint)
	}

	if err := v.buffers(); err != nil {
		v.close()
		return nil, err
	}
	return v, nil
}

// buffers asks the video node for its buffers, maps them and queues them all.
func (v *v4l2Cam) buffers() error {
	var req [20]byte
	put32(req[:], 0, v4l2Bufs)
	put32(req[:], 4, v4l2BufCaptureMplane)
	put32(req[:], 8, v4l2MemoryMmap)
	// Cached buffers: the MT8183 is not DMA-coherent, and reading a frame out of the default
	// uncached mapping cost 10-45 ms (4 MB). The kernel then syncs the cache at each dequeue.
	// A kernel without the hint for this queue ignores the flag and maps it uncached as before.
	req[16] = v4l2MemoryFlagNonCoherent
	if err := ioctl(v.video, vioc(3, 8, 20), unsafe.Pointer(&req[0])); err != nil {
		return fmt.Errorf("camera buffers: %w", err)
	}
	v.maps = make([][]byte, le32(req[:], 0))
	for i := range v.maps {
		v.setBuf(uint32(i))
		if err := ioctl(v.video, vioc(3, 9, v.lay.size), unsafe.Pointer(&v.buf[0])); err != nil {
			return fmt.Errorf("camera buffer %d: %w", i, err)
		}
		length, offset := le32(v.plane[:], 4), le32(v.plane[:], 8)
		m, err := unix.Mmap(v.video, int64(offset), int(length), unix.PROT_READ, unix.MAP_SHARED)
		if err != nil {
			return fmt.Errorf("camera buffer %d map: %w", i, err)
		}
		v.maps[i] = m
		if err := v.queue(); err != nil {
			return fmt.Errorf("camera buffer %d queue: %w", i, err)
		}
	}
	return nil
}

// setBuf readies v.buf for buffer i, its one plane at v.plane.
func (v *v4l2Cam) setBuf(i uint32) {
	*v.buf, *v.plane = [88]byte{}, [64]byte{}
	b := v.buf[:]
	put32(b, 0, i)
	put32(b, 4, v4l2BufCaptureMplane)
	put32(b, v.lay.seq+4, v4l2MemoryMmap) // memory follows sequence
	p := uint64(uintptr(unsafe.Pointer(&v.plane[0])))
	put32(b, v.lay.mOff, uint32(p))
	if wordSize == 8 {
		put32(b, v.lay.mOff+4, uint32(p>>32))
	}
	put32(b, v.lay.length, 1) // planes
}

func (v *v4l2Cam) queue() error {
	return ioctl(v.video, vioc(3, 15, v.lay.size), unsafe.Pointer(&v.buf[0]))
}

// exposure sets the shutter in lines and the gain in the Show 5's 1/64 steps.
func (v *v4l2Cam) exposure(shutter, gain int) {
	if v.vblank {
		v.stretch(shutter, true)
	}
	if err := setCtrl(v.sensor, cidExposure, int32(shutter)); err != nil {
		slog.Warn("camera: exposure", "lines", shutter, "err", err)
	}
	if v.vblank {
		v.stretch(shutter, false)
	}
	g := int32(gain * 2)
	if v.gain != nil {
		g = v.gain(gain)
	}
	if err := setCtrl(v.sensor, cidAnalogGain, g); err != nil {
		slog.Warn("camera: gain", "gain", gain, "err", err)
	}
}

// stretch sets the frame to fit shutter: never shorter than the sensor's own frame (frameLines), and long
// enough that shutter plus the driver's margin fits. It is called before the exposure (a longer frame
// first, so the driver accepts the longer shutter) and after it (a shorter frame only once the shutter
// is already short), and writes only when the frame changes. growOnly is the call before the exposure.
func (v *v4l2Cam) stretch(shutter int, growOnly bool) {
	want, write := nextVblank(v.vblankSet, shutter, v.margin, v.extra, growOnly)
	if !write {
		return
	}
	if err := setCtrl(v.sensor, cidVblank, want); err != nil {
		slog.Warn("camera: frame length", "vblank", want, "err", err)
		return
	}
	v.vblankSet = want
}

// nextVblank is the VBLANK that fits shutter and the driver's margin (the sensor's default frame,
// frameLines+extra, at the least), and whether to write it over cur: not when it is cur, nor when
// growOnly and it would shorten the frame.
func nextVblank(cur int32, shutter, margin, extra int, growOnly bool) (int32, bool) {
	vts := max(shutter+margin, sensor.frameLines+extra)
	vts += vts & 1 // the driver rounds the frame down to even lines: round up first, keeping the margin
	want := int32(vts - sensorH)
	if want == cur || (growOnly && want < cur) {
		return cur, false
	}
	return want, true
}

// stream runs until stop closes, calling frame with each frame as it comes off the DMA. The buffer
// goes back to the driver as soon as frame returns, so frame must copy what it keeps.
func (v *v4l2Cam) stream(stop chan struct{}, frame func(bayer []byte)) {
	typ := int32(v4l2BufCaptureMplane)
	// Starting can fail where opening did not: the sensor is only identified when it first streams
	// if it was silent at boot. Keep trying rather than sit as a running camera with no frames;
	// the buffers stay queued through a failed start.
	for tries := 0; ; tries++ {
		err := ioctl(v.video, vioc(1, 18, 4), unsafe.Pointer(&typ))
		if err == nil {
			break
		}
		if tries%15 == 0 {
			slog.Error("camera: stream on", "err", err, "tries", tries+1)
		}
		select {
		case <-stop:
			return
		case <-time.After(2 * time.Second):
		}
	}
	defer ioctl(v.video, vioc(1, 19, 4), unsafe.Pointer(&typ))
	quiet, failed := time.Now(), time.Time{}
	var lost []uint32 // buffers whose requeue failed
	for {
		select {
		case <-stop:
			return
		default:
		}
		// A buffer that would not go back is tried again each round, rather than lost to the
		// stream for good (with all four lost no frame would come).
		for len(lost) > 0 {
			v.setBuf(lost[0])
			if v.queue() != nil {
				break
			}
			lost = lost[1:]
		}
		pfd := []unix.PollFd{{Fd: int32(v.video), Events: unix.POLLIN}}
		if n, err := unix.Poll(pfd, 200); err != nil || n == 0 {
			if err != nil && !errors.Is(err, unix.EINTR) {
				slog.Warn("camera: poll", "err", err)
			}
			if time.Since(quiet) > 2*time.Second {
				slog.Warn("camera: no frames for 2s")
				quiet = time.Now()
			}
			continue
		}
		v.setBuf(0)
		if err := ioctl(v.video, vioc(3, 17, v.lay.size), unsafe.Pointer(&v.buf[0])); err != nil {
			if errors.Is(err, unix.EINTR) || errors.Is(err, unix.EAGAIN) {
				continue
			}
			// A queue in error (POLLERR) answers every poll at once: wait a little each time
			// rather than spin, and say so every couple of seconds, not every pass.
			if time.Since(failed) > 2*time.Second {
				slog.Warn("camera: dequeue", "err", err)
				failed = time.Now()
			}
			time.Sleep(100 * time.Millisecond)
			continue
		}
		quiet = time.Now()
		i, used := le32(v.buf[:], 0), le32(v.plane[:], 0)
		if int(i) < len(v.maps) {
			dumpRaw(v.maps[i], int(used))
		}
		if v.repack != nil {
			if int(i) < len(v.maps) && int(used) >= v.rawBytes && len(v.maps[i]) >= v.rawBytes {
				frame(v.repack(v.maps[i][:v.rawBytes]))
			}
		} else if int(i) < len(v.maps) && int(used) >= frameBytes && len(v.maps[i]) >= frameBytes {
			frame(v.maps[i][:frameBytes])
		}
		if err := v.queue(); err != nil {
			slog.Warn("camera: requeue", "err", err)
			lost = append(lost, i)
		}
	}
}

func (v *v4l2Cam) close() {
	for _, m := range v.maps {
		if m != nil {
			unix.Munmap(m)
		}
	}
	v.maps = nil
	if v.video >= 0 {
		var req [20]byte // free the buffers before the node closes
		put32(req[:], 4, v4l2BufCaptureMplane)
		put32(req[:], 8, v4l2MemoryMmap)
		ioctl(v.video, vioc(3, 8, 20), unsafe.Pointer(&req[0]))
	}
	for _, fd := range []*int{&v.video, &v.camsv, &v.seninf, &v.sensor} {
		if *fd >= 0 {
			syscall.Close(*fd)
			*fd = -1
		}
	}
	for _, fd := range v.more {
		syscall.Close(fd)
	}
	v.more = nil
}
