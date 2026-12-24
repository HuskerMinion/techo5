//go:build !dot && !spot && !panel

package screen

import (
	"errors"
	"fmt"
	"image"
	"log/slog"
	"os"
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// The Lenovo Smart Clock's panel through MediaTek's display manager (/dev/mtk_disp_mgr), the way
// Android's hardware composer reaches it, because its framebuffer cannot be drawn on.
//
// Lenovo's kernel is built for a bootloader that leaves the display to it (MTK_ONLY_KERNEL_DISP): mtkfb
// takes its buffer from the display's own allocator, gets back an address in the display's IOMMU
// (0xff800000), and then ioremaps that address as though it were physical memory. /dev/fb0's smem_start
// and screen_base both point at nothing, so mmap and write() on it are lost, while the overlay keeps
// scanning out the real buffer, which nothing fills: a pale panel (the clock's docs/28, 2026-12-11).
//
// So the pages are buffers of our own from the multimedia ION heap, mapped into the overlay's IOMMU port
// (M4U_PORT_DISP_OVL0), and a page is shown by handing its address to the primary session as layer 0
// (DISP_IOCTL_SET_INPUT_BUFFER) and triggering it. The session is first put in direct link: in Lenovo's
// default decouple mode the overlay's output goes through a write-back buffer this kernel never shows.
// Direct link is refused to the composer's user and granted to "GUI extension", the vendor's own.
//
// The daemon is 32-bit on a 64-bit kernel, so every struct here is the kernel's compat layout.

const (
	sparrowPanelW, sparrowPanelH = 480, 800
	sparrowPages                 = 3

	ionDev  = "/dev/ion"
	dispDev = "/dev/mtk_disp_mgr"

	ionHeapMultimediaMask = 1 << 10 // ION_HEAP_TYPE_MULTIMEDIA
	ionCmdSystem          = 0
	ionCmdMultimedia      = 1
	ionMMConfigBuffer     = 0
	ionSysGetPhys         = 1
	m4uPortDispOVL0       = 0

	primarySession   = 0x10000 // MAKE_DISP_SESSION(DISP_SESSION_PRIMARY, 0)
	directLinkMode   = 1
	userHWC          = 0
	userGUIExt       = 1
	bufferMVA        = 2        // DISP_BUFFER_MVA
	formatRGBA8888   = 6<<8 | 4 // DISP_FORMAT_RGBA8888: bytes R, G, B, A
	sessionTypePrime = 1
)

func iowr(t byte, nr, size uintptr) uintptr { return 3<<30 | size<<16 | uintptr(t)<<8 | nr }
func iow(t byte, nr, size uintptr) uintptr  { return 1<<30 | size<<16 | uintptr(t)<<8 | nr }

type ionAlloc struct {
	Len, Align, HeapMask, Flags uint32
	Handle                      int32
}
type ionFD struct{ Handle, FD int32 }
type ionCustom struct{ Cmd, Arg uint32 }
type ionMM struct {
	Cmd                                          uint32
	Handle                                       int32
	Module, Security, Coherent, ResStart, ResEnd uint32
	_                                            [11]uint32 // the union's other member is 68 bytes
}
type ionSys struct {
	Cmd    uint32
	Handle int32
	Phys   uint32
	Len    uint32
	_      [9]uint32 // the union's largest member is 48 bytes
}

type dispSession struct {
	Type, DeviceID, Mode, SessionID, User, PresentFenceIdx, DCType uint32
	NeedMerge, TriggerMode                                         int32
}

type dispInput struct {
	SrcBase, SrcPhys                                    uint32
	BufferSource, Security, SrcFmt, SrcAlpha, DstAlpha  uint32
	YUVRange, LayerRotation, LayerType, VideoRotation   uint32
	NextBuffIdx                                         uint32
	SrcFenceFD                                          int32
	SrcFenceStruct, SrcColorKey, FrmSequence, DirtyROI  uint32
	DirtyROINum, SrcPitch, SrcX, SrcY, SrcW, SrcH       uint16
	TgtX, TgtY, TgtW, TgtH                              uint16
	AlphaEnable, Alpha, SurAEN, SrcUseColorKey, LayerID uint8
	LayerEnable, SrcDirectLink, IsTdshp, Identity       uint8
	ConnectedType                                       uint8
	ExtSelLayer                                         int8
	_                                                   uint8
}

type dispSessionInput struct {
	Setter, SessionID, LayerNum uint32
	Config                      [12]dispInput
	CcorrDirty, CcorrMode       int32
	CcorrMatrix                 [16]int32
}

var (
	ionIocAlloc     = iowr('I', 0, unsafe.Sizeof(ionAlloc{}))
	ionIocShare     = iowr('I', 4, unsafe.Sizeof(ionFD{}))
	ionIocCustom    = iowr('I', 6, unsafe.Sizeof(ionCustom{}))
	dispTrigger     = iow('O', 203, unsafe.Sizeof(dispSession{}))
	dispSetInput    = iow('O', 206, unsafe.Sizeof(dispSessionInput{}))
	dispSessionMode = iow('O', 209, unsafe.Sizeof(dispSession{}))
)

type sparrowPage struct {
	mem []byte
	mva uint32
	fd  int
}

type sparrowOut struct {
	ion, disp *os.File
	pages     []sparrowPage
	w, h      uint16 // panel size, so one driver serves the Smart Clock and the Smart Display 7 both
	pitch     uint16 // source buffer stride in pixels: the panel width aligned up for the overlay
}

func init() {
	if layout.Sparrow() {
		registerOutput(outputOpener{name: "mtk-disp-mgr", open: openSparrow})
	}
}

func openSparrow() (*Device, error) { return openMTKDispMgr(sparrowPanelW, sparrowPanelH) }

// openMTKDispMgr opens the MT8167's display manager for a panelW by panelH panel. The Smart Clock
// (480 by 800, sparrow) and the Smart Display 7 (600 by 1024, ivy.go) reach their panels the same way:
// the whole path below is theirs in common, only the size differs.
func openMTKDispMgr(panelW, panelH int) (*Device, error) {
	// The kernel takes these through its 32-bit compat layer, and ION's custom calls carry the address
	// of their argument in a 32-bit field: only a 32-bit build can make them. The structs are all fixed
	// width, so their sizes alone would not tell an arm64 build apart.
	if unsafe.Sizeof(uintptr(0)) != 4 {
		return nil, errors.Join(errNoOutput, fmt.Errorf("screen: this MediaTek display needs a 32-bit build"))
	}
	if unsafe.Sizeof(dispInput{}) != 100 || unsafe.Sizeof(dispSessionInput{}) != 1284 {
		return nil, fmt.Errorf("screen: display structs are %d/%d bytes, not the kernel's 100/1284",
			unsafe.Sizeof(dispInput{}), unsafe.Sizeof(dispSessionInput{}))
	}
	ion, err := os.OpenFile(ionDev, os.O_RDWR, 0)
	if err != nil {
		return nil, errors.Join(errNoOutput, err)
	}
	disp, err := os.OpenFile(dispDev, os.O_RDWR, 0)
	if err != nil {
		ion.Close()
		return nil, errors.Join(errNoOutput, err)
	}
	// The MT8167 overlay needs the source buffer's line stride aligned up to 32 pixels (128 bytes):
	// the Smart Clock's 480 already is, but the Smart Display 7's 600 must be padded to 608 (2432
	// bytes/line, which is also what the kernel's own framebuffer uses). An unaligned pitch makes the
	// overlay silently drop the layer, so the panel keeps showing the bootloader's image.
	pitchPx := (panelW + 31) &^ 31
	o := &sparrowOut{ion: ion, disp: disp, w: uint16(panelW), h: uint16(panelH), pitch: uint16(pitchPx)}
	line := pitchPx * 4
	size := line * panelH
	for range sparrowPages {
		p, err := o.alloc(size)
		if err != nil {
			o.close()
			return nil, err
		}
		o.pages = append(o.pages, p)
	}
	mode := dispSession{Type: sessionTypePrime, Mode: directLinkMode, SessionID: primarySession, User: userGUIExt}
	if err := ioctl(disp.Fd(), dispSessionMode, unsafe.Pointer(&mode)); err != nil {
		slog.Warn("screen: the display stayed in decouple mode; nothing may show", "err", err)
	}
	d := &Device{
		out:       o,
		panelW:    panelW,
		panelH:    panelH,
		line:      line,
		pageBytes: size,
		pages:     sparrowPages,
		page:      0,
		shift:     [4]uint{0, 8, 16, 24},
	}
	d.v.Xres, d.v.Yres = uint32(panelW), uint32(panelH)
	if rotated {
		d.canvas = image.NewRGBA(image.Rect(0, 0, d.panelH, d.panelW))
	} else {
		d.canvas = image.NewRGBA(image.Rect(0, 0, d.panelW, d.panelH))
	}
	return d, nil
}

// custom is one of ION's custom calls. Its argument travels as an address in a 32-bit field the kernel
// reads during the call, so the argument is pinned for it: a Go value's address is otherwise free to
// change (a goroutine's stack can move), and an integer holding it would not follow.
func (o *sparrowOut) custom(cmd uint32, arg unsafe.Pointer) error {
	var pin runtime.Pinner
	pin.Pin(arg)
	defer pin.Unpin()
	c := ionCustom{Cmd: cmd, Arg: uint32(uintptr(arg))}
	return ioctl(o.ion.Fd(), ionIocCustom, unsafe.Pointer(&c))
}

// alloc is one page: an ION buffer, its address in the overlay's IOMMU port, and its memory mapped.
func (o *sparrowOut) alloc(size int) (sparrowPage, error) {
	a := ionAlloc{Len: uint32(size), Align: 0x1000, HeapMask: ionHeapMultimediaMask}
	if err := ioctl(o.ion.Fd(), ionIocAlloc, unsafe.Pointer(&a)); err != nil {
		return sparrowPage{}, fmt.Errorf("screen: ION alloc: %w", err)
	}
	mm := ionMM{Cmd: ionMMConfigBuffer, Handle: a.Handle, Module: m4uPortDispOVL0, Coherent: 1}
	if err := o.custom(ionCmdMultimedia, unsafe.Pointer(&mm)); err != nil {
		return sparrowPage{}, fmt.Errorf("screen: ION config buffer: %w", err)
	}
	sys := ionSys{Cmd: ionSysGetPhys, Handle: a.Handle}
	if err := o.custom(ionCmdSystem, unsafe.Pointer(&sys)); err != nil {
		return sparrowPage{}, fmt.Errorf("screen: ION get address: %w", err)
	}
	if sys.Phys == 0 {
		return sparrowPage{}, errors.New("screen: ION get address: the kernel gave address 0")
	}
	s := ionFD{Handle: a.Handle, FD: -1}
	if err := ioctl(o.ion.Fd(), ionIocShare, unsafe.Pointer(&s)); err != nil {
		return sparrowPage{}, fmt.Errorf("screen: ION share: %w", err)
	}
	mem, err := unix.Mmap(int(s.FD), 0, size, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED)
	if err != nil {
		unix.Close(int(s.FD))
		return sparrowPage{}, fmt.Errorf("screen: mmap ION buffer: %w", err)
	}
	return sparrowPage{mem: mem, mva: sys.Phys, fd: int(s.FD)}, nil
}

func (o *sparrowOut) page(i int) ([]byte, error) { return o.pages[i].mem, nil }

// show hands page i to the primary session as its one layer and triggers it.
func (o *sparrowOut) show(i int) error { return o.setLayer(&o.pages[i], true) }

func (o *sparrowOut) setLayer(p *sparrowPage, on bool) error {
	var in dispSessionInput
	in.Setter, in.SessionID, in.LayerNum = userHWC, primarySession, 1
	l := &in.Config[0]
	l.SrcFenceFD = -1
	l.LayerEnable = 0
	if on {
		l.SrcPhys, l.BufferSource, l.SrcFmt = p.mva, bufferMVA, formatRGBA8888
		l.SrcPitch, l.SrcW, l.TgtW = o.pitch, o.w, o.w
		l.SrcH, l.TgtH = o.h, o.h
		l.Alpha, l.LayerEnable = 0xff, 1
	}
	if err := ioctl(o.disp.Fd(), dispSetInput, unsafe.Pointer(&in)); err != nil {
		return fmt.Errorf("screen: DISP_IOCTL_SET_INPUT_BUFFER: %w", err)
	}
	t := dispSession{Type: sessionTypePrime, SessionID: primarySession}
	if err := ioctl(o.disp.Fd(), dispTrigger, unsafe.Pointer(&t)); err != nil {
		return fmt.Errorf("screen: DISP_IOCTL_TRIGGER_SESSION: %w", err)
	}
	return nil
}

func (o *sparrowOut) present(*Device, *image.RGBA, []byte, int) bool { return false }

func (o *sparrowOut) drawing() {}

// leave takes the layer down before the buffers go, so the overlay is never left reading freed memory:
// the panel shows the overlay's black background.
func (o *sparrowOut) leave(*Device) {
	if err := o.setLayer(nil, false); err != nil {
		slog.Warn("screen: taking the layer down", "err", err)
	}
	o.close()
}

func (o *sparrowOut) close() {
	for _, p := range o.pages {
		_ = unix.Munmap(p.mem)
		_ = unix.Close(p.fd)
	}
	o.pages = nil
	o.disp.Close()
	o.ion.Close() // frees the handles
}

func (o *sparrowOut) String() string { return "mtk_disp_mgr (ION pages, direct link)" }
