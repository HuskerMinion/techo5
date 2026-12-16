//go:build spot

package camera

// The Echo Spot on TECHO5's 6.18 kernel: the GC0312 behind mainline V4L2 (the sensor subdevice
// "gc0312 <bus>-0021", the parallel seninf "<addr>.seninf", the Pass-1 block "<addr>.cam" and its
// video node "<addr>.cam video stream"). The links are fixed in the device tree; only the formats are
// set, 640x480 8-bit RGGB all the way, which is the frame the vendor path hands out too, so the
// metering, levels, render and luma grid in camera_spot.go work on it unchanged.
//
// Shutter and gain keep the vendor path's units: the GC0312 driver's analogue gain control is in
// 1/64 steps (64 is 1x, 1024 is 16x), the same as featGain, and its exposure is in lines. Its
// exposure is capped at the frame (480 active lines plus VBLANK), so a longer shutter stretches VBLANK first.

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

const (
	sv4BufCaptureMplane = 9 // V4L2_BUF_TYPE_VIDEO_CAPTURE_MPLANE
	sv4MemoryMmap       = 1
	sv4FieldNone        = 1
	sv4FormatActive     = 1

	sv4MbusSRGGB8 = 0x3014     // MEDIA_BUS_FMT_SRGGB8_1X8
	sv4PixRGGB    = 0x42474752 // V4L2_PIX_FMT_SRGGB8 'RGGB'

	sv4SeninfSinkPad = 1 // the parallel DVP sink; the driver carries it to the source pad

	sv4CidExposure   = 0x00980911 // V4L2_CID_EXPOSURE, in lines
	sv4CidAnalogGain = 0x009e0903 // V4L2_CID_ANALOGUE_GAIN, 1/64 steps on the GC0312
	sv4CidVblank     = 0x009e0901 // V4L2_CID_VBLANK, in lines

	sv4ActiveLines = 480 // the GC0312 driver's ACTIVE_HEIGHT: the exposure range is this plus VBLANK
	sv4VblankMin   = 16
	sv4VblankDef   = 24
	sv4VblankMax   = 4095 - sv4ActiveLines

	sv4Bufs = 4

	sv4BufFlagError          = 0x40 // V4L2_BUF_FLAG_ERROR, in v4l2_buffer.flags (offset 12)
	sv4MemoryFlagNonCoherent = 1    // V4L2_MEMORY_FLAG_NON_COHERENT, in v4l2_requestbuffers.flags
)

// spotSysfs is where the nodes are looked up; a test points it elsewhere.
var spotSysfs = "/sys/class/video4linux"

func sv4ioc(dir, nr, size uintptr) uintptr { return dir<<30 | size<<16 | 'V'<<8 | nr }

// sv4Layout is the v4l2_buffer layout of an ABI whose words are word bytes. 32-bit (the daemon on the
// unit, through the kernel's compat layer with the time32 layout): 68 bytes, the sequence at 44, the m
// union at 52, the length at 56, a plane 60. 64-bit (tests on the build host): 88, 56, 64, 72, 64.
type sv4Layout struct{ size, seq, mOff, length, planeSize uintptr }

func spotLayoutFor(word uintptr) sv4Layout {
	if word == 8 {
		return sv4Layout{size: 88, seq: 56, mOff: 64, length: 72, planeSize: 64}
	}
	return sv4Layout{size: 68, seq: 44, mOff: 52, length: 56, planeSize: 60}
}

func sv4le32(b []byte, off uintptr) uint32 {
	return uint32(b[off]) | uint32(b[off+1])<<8 | uint32(b[off+2])<<16 | uint32(b[off+3])<<24
}

func sv4put32(b []byte, off uintptr, v uint32) {
	b[off], b[off+1], b[off+2], b[off+3] = byte(v), byte(v>>8), byte(v>>16), byte(v>>24)
}

// spotNode is the /dev path of the video4linux node whose name matches, and that name.
func spotNode(match func(string) bool) (string, string) {
	dirs, _ := filepath.Glob(spotSysfs + "/*")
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

type spotChain struct{ sensor, seninf, cam, video string }

func findSpotChain() (spotChain, error) {
	var c spotChain
	var camName string
	c.sensor, _ = spotNode(func(s string) bool { return strings.HasPrefix(s, "gc0312 ") })
	c.seninf, _ = spotNode(func(s string) bool { return strings.HasSuffix(s, ".seninf") })
	c.cam, camName = spotNode(func(s string) bool { return strings.HasSuffix(s, ".cam") })
	if camName != "" {
		c.video, _ = spotNode(func(s string) bool { return s == camName+" video stream" })
	}
	switch {
	case c.sensor == "":
		return c, errors.New("no GC0312 (the sensor did not answer when the kernel started)")
	case c.seninf == "" || c.cam == "" || c.video == "":
		return c, errors.New("the camera's receive chain is missing")
	}
	return c, nil
}

// spotV4L2Available is whether the whole chain is there.
func spotV4L2Available() bool {
	_, err := findSpotChain()
	return err == nil
}

// encodeSubdevFormat is a v4l2_subdev_format (no pointers: the same on every ABI), VIDIOC_SUBDEV_S_FMT.
func encodeSubdevFormat(pad, w, h, code uint32) [88]byte {
	var b [88]byte
	sv4put32(b[:], 0, sv4FormatActive)
	sv4put32(b[:], 4, pad)
	sv4put32(b[:], 8, w)
	sv4put32(b[:], 12, h)
	sv4put32(b[:], 16, code)
	sv4put32(b[:], 20, sv4FieldNone)
	return b
}

func spotSubdevFormat(fd int, pad, w, h, code uint32) error {
	b := encodeSubdevFormat(pad, w, h, code)
	if err := ioctl(fd, sv4ioc(3, 5, 88), unsafe.Pointer(&b[0])); err != nil {
		return err
	}
	if sv4le32(b[:], 8) != w || sv4le32(b[:], 12) != h || sv4le32(b[:], 16) != code {
		return fmt.Errorf("pad %d took %dx%d %#x", pad, sv4le32(b[:], 8), sv4le32(b[:], 12), sv4le32(b[:], 16))
	}
	return nil
}

// encodeVideoFormat is a v4l2_format for the multiplanar capture queue: the type, then the union (at a
// word's alignment) holding width, height, pixel format and field.
func encodeVideoFormat(word uintptr, w, h, pix uint32) []byte {
	f := make([]byte, word+200)
	sv4put32(f, 0, sv4BufCaptureMplane)
	sv4put32(f, word, w)
	sv4put32(f, word+4, h)
	sv4put32(f, word+8, pix)
	sv4put32(f, word+12, sv4FieldNone)
	return f
}

// encodeReqbufs is a v4l2_requestbuffers (count, type, memory); free asks for zero.
func encodeReqbufs(count uint32) [20]byte {
	var req [20]byte
	sv4put32(req[:], 0, count)
	sv4put32(req[:], 4, sv4BufCaptureMplane)
	sv4put32(req[:], 8, sv4MemoryMmap)
	return req
}

// encodeCtrl is a v4l2_control (VIDIOC_S_CTRL).
func encodeCtrl(id uint32, v int32) [8]byte {
	var b [8]byte
	sv4put32(b[:], 0, id)
	sv4put32(b[:], 4, uint32(v))
	return b
}

func spotSetCtrl(fd int, id uint32, v int32) error {
	b := encodeCtrl(id, v)
	return ioctl(fd, sv4ioc(3, 28, 8), unsafe.Pointer(&b[0]))
}

// spotV4L2 is one run of the chain: its nodes open, the buffers mapped and queued.
type spotV4L2 struct {
	sensor, seninf, cam, video int
	maps                       [][]byte
	lay                        sv4Layout
	buf                        *[88]byte // one v4l2_buffer, reused; the larger layout fits both
	plane                      *[64]byte
	vblank                     int32 // the VBLANK last written; -1 until one is, since the driver keeps the last run's
}

// openSpotV4L2 opens the chain, sets the formats and queues the buffers, and returns the device the
// shared run loop drives (open, stream, autoExpose, skip, close).
func openSpotV4L2() (*device, error) {
	chain, err := findSpotChain()
	if err != nil {
		return nil, err
	}
	v := &spotV4L2{sensor: -1, seninf: -1, cam: -1, video: -1, lay: spotLayoutFor(wordSize),
		buf: heapNew[[88]byte](), plane: heapNew[[64]byte](), vblank: -1}
	for _, o := range []struct {
		fd   *int
		path string
	}{{&v.sensor, chain.sensor}, {&v.seninf, chain.seninf}, {&v.cam, chain.cam}, {&v.video, chain.video}} {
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
	}{{v.sensor, 0, "sensor"}, {v.seninf, sv4SeninfSinkPad, "seninf"}, {v.cam, 0, "cam"}} {
		if err := spotSubdevFormat(s.fd, s.pad, w, h, sv4MbusSRGGB8); err != nil {
			v.close()
			return nil, fmt.Errorf("camera %s format: %w", s.what, err)
		}
	}
	f := encodeVideoFormat(wordSize, w, h, sv4PixRGGB)
	if err := ioctl(v.video, sv4ioc(3, 5, wordSize+200), unsafe.Pointer(&f[0])); err != nil {
		v.close()
		return nil, fmt.Errorf("camera video format: %w", err)
	}
	u := wordSize
	if pix, size, bpl := sv4le32(f, u+8), sv4le32(f, u+20), sv4le32(f, u+24); pix != sv4PixRGGB || int(bpl) != sensorW || int(size) < frameBytes {
		v.close()
		return nil, fmt.Errorf("camera video format: %#x with %d bytes a line and %d a frame, want 8-bit RGGB at %d and %d",
			pix, bpl, size, sensorW, frameBytes)
	}
	if err := v.buffers(); err != nil {
		v.close()
		return nil, err
	}
	d := &device{isp: -1, sens: -1, ion: -1, v4: v}
	d.shutter, d.gain = 400, 96
	d.setFeature(featShutter, uint64(d.shutter))
	d.setFeature(featGain, uint64(d.gain))
	d.settle = aeDelay
	return d, nil
}

// buffers asks the video node for its buffers, maps them and queues them all.
func (v *spotV4L2) buffers() error {
	req := encodeReqbufs(sv4Bufs)
	req[16] = sv4MemoryFlagNonCoherent // cached buffers; a kernel without the hint ignores it
	if err := ioctl(v.video, sv4ioc(3, 8, 20), unsafe.Pointer(&req[0])); err != nil {
		return fmt.Errorf("camera buffers: %w", err)
	}
	v.maps = make([][]byte, sv4le32(req[:], 0))
	for i := range v.maps {
		v.setBuf(uint32(i))
		if err := ioctl(v.video, sv4ioc(3, 9, v.lay.size), unsafe.Pointer(&v.buf[0])); err != nil {
			return fmt.Errorf("camera buffer %d: %w", i, err)
		}
		length, offset := sv4le32(v.plane[:], 4), sv4le32(v.plane[:], 8)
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
func (v *spotV4L2) setBuf(i uint32) {
	fillBuf(v.buf, v.plane, v.lay, wordSize, i, uint64(uintptr(unsafe.Pointer(&v.plane[0]))))
}

// fillBuf writes a v4l2_buffer for buffer i with one plane at planeAddr, in layout lay.
func fillBuf(buf *[88]byte, plane *[64]byte, lay sv4Layout, word uintptr, i uint32, planeAddr uint64) {
	*buf, *plane = [88]byte{}, [64]byte{}
	b := buf[:]
	sv4put32(b, 0, i)
	sv4put32(b, 4, sv4BufCaptureMplane)
	sv4put32(b, lay.seq+4, sv4MemoryMmap) // memory follows sequence
	sv4put32(b, lay.mOff, uint32(planeAddr))
	if word == 8 {
		sv4put32(b, lay.mOff+4, uint32(planeAddr>>32))
	}
	sv4put32(b, lay.length, 1) // planes
}

func (v *spotV4L2) queue() error {
	return ioctl(v.video, sv4ioc(3, 15, v.lay.size), unsafe.Pointer(&v.buf[0]))
}

// vblankFor is the VBLANK a shutter of the given lines needs: the driver's default, or longer so the
// frame holds the shutter (its exposure range is the active lines plus VBLANK).
func vblankFor(shutter int) int32 {
	return int32(min(max(shutter-sv4ActiveLines, sv4VblankDef), sv4VblankMax))
}

// setShutter sets the exposure in lines, stretching the frame first when it is longer than the
// current one and shrinking it after when shorter, so the driver's range always admits the value.
func (v *spotV4L2) setShutter(lines int) {
	want := vblankFor(lines)
	if want > v.vblank {
		v.writeVblank(want)
	}
	if err := spotSetCtrl(v.sensor, sv4CidExposure, int32(lines)); err != nil {
		slog.Warn("camera: exposure", "lines", lines, "err", err)
	}
	if want < v.vblank {
		v.writeVblank(want)
	}
}

func (v *spotV4L2) writeVblank(want int32) {
	if err := spotSetCtrl(v.sensor, sv4CidVblank, want); err != nil {
		slog.Warn("camera: frame length", "vblank", want, "err", err)
		return
	}
	v.vblank = want
}

// setGain sets the analogue gain in 1/64 steps, the unit the driver takes.
func (v *spotV4L2) setGain(g int) {
	if err := spotSetCtrl(v.sensor, sv4CidAnalogGain, int32(g)); err != nil {
		slog.Warn("camera: gain", "gain", g, "err", err)
	}
}

// stream runs until stop closes, calling frame with each frame as it comes off the DMA. The buffer
// goes back to the driver as soon as frame returns, so frame must copy what it keeps.
func (v *spotV4L2) stream(stop chan struct{}, frame func(bayer []byte)) {
	typ := int32(sv4BufCaptureMplane)
	for tries := 0; ; tries++ {
		err := ioctl(v.video, sv4ioc(1, 18, 4), unsafe.Pointer(&typ))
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
	defer ioctl(v.video, sv4ioc(1, 19, 4), unsafe.Pointer(&typ))
	quiet, failed := time.Now(), time.Time{}
	var lost []uint32 // buffers whose requeue failed
	for {
		select {
		case <-stop:
			return
		default:
		}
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
		if err := ioctl(v.video, sv4ioc(3, 17, v.lay.size), unsafe.Pointer(&v.buf[0])); err != nil {
			if errors.Is(err, unix.EINTR) || errors.Is(err, unix.EAGAIN) {
				continue
			}
			if time.Since(failed) > 2*time.Second {
				slog.Warn("camera: dequeue", "err", err)
				failed = time.Now()
			}
			time.Sleep(100 * time.Millisecond)
			continue
		}
		quiet = time.Now()
		i, used := sv4le32(v.buf[:], 0), sv4le32(v.plane[:], 0)
		if int(i) < len(v.maps) && usableBuf(sv4le32(v.buf[:], 12), used, len(v.maps[i])) {
			frame(v.maps[i][:frameBytes])
		}
		if err := v.queue(); err != nil {
			slog.Warn("camera: requeue", "err", err)
			lost = append(lost, i)
		}
	}
}

// usableBuf is whether a dequeued buffer holds a whole good frame: the driver returns a missed or torn
// one flagged as an error, with its size still preset, and that must neither be metered nor published.
func usableBuf(flags, used uint32, mapped int) bool {
	return flags&sv4BufFlagError == 0 && int(used) >= frameBytes && mapped >= frameBytes
}

func (v *spotV4L2) close() {
	for _, m := range v.maps {
		if m != nil {
			unix.Munmap(m)
		}
	}
	v.maps = nil
	if v.video >= 0 {
		req := encodeReqbufs(0) // free the buffers before the node closes
		ioctl(v.video, sv4ioc(3, 8, 20), unsafe.Pointer(&req[0]))
	}
	for _, fd := range []*int{&v.video, &v.cam, &v.seninf, &v.sensor} {
		if *fd >= 0 {
			syscall.Close(*fd)
			*fd = -1
		}
	}
}

var wordSize = unsafe.Sizeof(uintptr(0))

// spotMainline is layout.SpotMainline; a variable so a test can stand in either kernel.
var spotMainline = layout.SpotMainline
