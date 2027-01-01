//go:build !dot && !panel

package screen

import (
	"errors"
	"image"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/gpu"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/input"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// PanelInfo describes the display hardware handed over to an add-on by Yield.
type PanelInfo struct {
	Kind       string
	Device     string
	RenderNode string
	Connector  string
	Width      int
	Height     int
	Rotation   int
	Inputs     []addonapi.PanelInput
}

// AllowInputAddress filters which Bluetooth peer MACs may have their /dev/input/event* nodes lent to
// an add-on owning the panel; set by feature/display from btaudio.IsAllowedInputAddress.
var AllowInputAddress = func(string) bool { return false }

type savedNode struct {
	path  string
	uid   int
	gid   int
	mode  os.FileMode
	input bool
}

const (
	firstAddonUID = 30000
	lastAddonUID  = 30999
)

func isAddonUID(uid uint32) bool { return uid >= firstAddonUID && uid <= lastAddonUID }

var (
	panelSysRoot = "/sys"
	panelDevRoot = "/dev"
)

// grantNode hands path, if it is a character device node, to uid:uid mode 0600, returning what is
// needed to put it back. A variable for tests, which do not run as root.
var grantNode = func(path string, uid uint32) (savedNode, bool) {
	if !isAddonUID(uid) {
		return savedNode{}, false
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return savedNode{}, false
	}
	fi, err := os.Stat(real)
	if err != nil || fi.Mode()&(os.ModeDevice|os.ModeCharDevice) != os.ModeDevice|os.ModeCharDevice {
		return savedNode{}, false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return savedNode{}, false
	}
	prev := savedNode{path: real, uid: int(st.Uid), gid: int(st.Gid), mode: fi.Mode().Perm()}
	if err := os.Chown(real, int(uid), int(uid)); err != nil {
		slog.Warn("screen: could not hand a panel node to the add-on", "path", real, "err", err)
		return savedNode{}, false
	}
	if err := os.Chmod(real, 0o600); err != nil {
		_ = os.Chown(real, prev.uid, prev.gid)
		slog.Warn("screen: could not set mode on a panel node", "path", real, "err", err)
		return savedNode{}, false
	}
	return prev, true
}

var restoreNode = func(s savedNode) {
	_ = os.Chown(s.path, s.uid, s.gid)
	_ = os.Chmod(s.path, s.mode)
}

// Yield stops painting the panel, releases DRM master (techo5-gpu) when active, hands the DRM or
// framebuffer nodes to uid, and returns the panel's geometry and rotation.
func (d *Device) Yield(uid uint32) (PanelInfo, error) {
	if !isAddonUID(uid) {
		return PanelInfo{}, errors.New("screen: panel handoff requires an add-on user id")
	}
	d.yieldMu.Lock()
	defer d.yieldMu.Unlock()

	_ = d.settle()
	// A frame given the GPU ahead is waited for, as Close does: stopping the helper while its job still
	// runs ends the job's GPU context under it, which can crash kbase on the vendor kernel (gpu.go).
	_ = d.settleGPU()
	d.revoked = false
	d.videoSuspended = false
	if !d.yielded {
		gpu.SetYielded(true)
		if d.gpu != nil {
			d.gpuPath.disp.Release(gpu.OnPurpose("screen: yielded to add-on"))
			if err := gpu.ResetColor(); err != nil {
				slog.Warn("screen: could not reset panel color before handoff", "err", err)
			}
			d.gpu = nil
			// No frame is ahead by now: settleGPU above waited for it before the helper was stopped.
			// Cleared all the same, since nothing can be pending on a helper that is gone.
			d.gpuPath.ahead = false
			useLift(nil)
			d.tintTable = tintTable(d.tint)
		}
		d.yielded = true
	} else {
		for _, g := range d.granted {
			restoreNode(g)
		}
		d.granted = nil
	}

	info := d.detectPanel(panelSysRoot, panelDevRoot)
	d.yieldedFB = info.Kind == "fbdev"
	d.yields++
	d.waitShown = false

	seen := map[string]bool{}
	var candidates []string
	cards, _ := filepath.Glob(filepath.Join(panelDevRoot, "dri", "card*"))
	renders, _ := filepath.Glob(filepath.Join(panelDevRoot, "dri", "renderD*"))
	candidates = append(candidates, cards...)
	candidates = append(candidates, renders...)
	candidates = append(candidates, filepath.Join(panelDevRoot, "fb0"), filepath.Join(panelDevRoot, "graphics", "fb0"))
	for _, c := range candidates {
		if real, err := filepath.EvalSymlinks(c); err == nil {
			if seen[real] {
				continue
			}
			seen[real] = true
		}
		if saved, ok := grantNode(c, uid); ok {
			d.granted = append(d.granted, saved)
		}
	}
	info.Inputs = d.grantInputsLocked(uid, seen)
	slog.Info("screen: yielded panel to add-on", "kind", info.Kind, "device", info.Device,
		"size", [2]int{info.Width, info.Height}, "rotation", info.Rotation, "inputs", len(info.Inputs), "uid", uid)
	return info, nil
}

// ErrPanelTaken is Waiting's answer once there is nothing left to wait for: the add-on draws on the
// panel, or TECHO5 has it back.
var ErrPanelTaken = errors.New("screen: the panel is taken")

// Waiting is for a picture while the add-on Yield gave the panel to starts up. Where the panel is a DRM
// one the kernel shows the framebuffer until the add-on takes it, seconds later for a browser. The
// function puts one frame there, of the canvas's size, and is refused from the moment the add-on has the
// panel: the kernel does not pan a framebuffer while somebody else is the card's master. Nil where the
// framebuffer is the panel: the clock stays on it until the add-on draws.
func (d *Device) Waiting() func(*image.RGBA) error {
	d.yieldMu.Lock()
	defer d.yieldMu.Unlock()
	if !d.yielded || d.yieldedFB || d.out != nil || d.mem == nil {
		return nil
	}
	turn := d.yields
	return func(img *image.RGBA) error {
		d.yieldMu.Lock()
		defer d.yieldMu.Unlock()
		if !d.yielded || d.revoked || d.videoSuspended || d.closing || d.yields != turn {
			return ErrPanelTaken
		}
		if !d.waitShown {
			// The helper drew the panel until now: what the pages hold is not known, nor which is on show.
			d.waitShown = true
			d.shadow = nil
			d.stale = make([]bool, max(d.pages, 1))
			for i := range d.stale {
				d.stale[i] = true
			}
			d.pageOnShow()
		}
		err := d.present(img)
		if err == nil && d.pages <= 1 && d.f != nil {
			// Some boards' present does not pan a single page, and only a pan is refused.
			v := d.v
			v.Xoffset, v.Yoffset = 0, 0
			err = ioctl(d.f.Fd(), fbioPanDisplay, unsafe.Pointer(&v))
		}
		if err != nil {
			d.shadow = nil // the pages' copies are megabytes the add-on can use; Reclaim starts afresh
			return errors.Join(ErrPanelTaken, err)
		}
		return nil
	}
}

func (d *Device) grantInputsLocked(uid uint32, seen map[string]bool) []addonapi.PanelInput {
	nodes := input.BluetoothHID(panelSysRoot, panelDevRoot, AllowInputAddress)
	active := map[string]bool{}
	var out []addonapi.PanelInput
	for _, n := range nodes {
		real, err := filepath.EvalSymlinks(n.Path)
		if err != nil {
			real = n.Path
		}
		if seen[real] {
			continue
		}
		inGranted := false
		for _, g := range d.granted {
			if g.path == real || g.path == n.Path {
				inGranted = true
				break
			}
		}
		if !inGranted {
			saved, ok := grantNode(n.Path, uid)
			if !ok {
				continue
			}
			saved.input = true
			d.granted = append(d.granted, saved)
			active[saved.path] = true
		} else if fi, err := os.Stat(real); err == nil && fi.Mode()&(os.ModeDevice|os.ModeCharDevice) == os.ModeDevice|os.ModeCharDevice {
			if st, ok := fi.Sys().(*syscall.Stat_t); ok && (st.Uid != uid || fi.Mode().Perm() != 0o600) {
				if _, ok := grantNode(n.Path, uid); !ok {
					continue
				}
			}
		}
		seen[real] = true
		active[real] = true
		active[n.Path] = true
		out = append(out, addonapi.PanelInput{Path: n.Path, Name: n.Name, Kind: n.Kind})
	}
	kept := d.granted[:0]
	for _, g := range d.granted {
		if g.input && !active[g.path] {
			restoreNode(g)
			continue
		}
		kept = append(kept, g)
	}
	d.granted = kept
	return out
}

// SyncInputs checks connected Bluetooth HID event nodes while uid holds the panel, lending any newly
// connected controller or keyboard node to uid and returning the current list.
func (d *Device) SyncInputs(uid uint32) []addonapi.PanelInput {
	if !isAddonUID(uid) {
		return nil
	}
	d.yieldMu.Lock()
	defer d.yieldMu.Unlock()
	if !d.yielded || d.revoked {
		return nil
	}
	return d.grantInputsLocked(uid, map[string]bool{})
}

// Revoke restores root ownership and mode on every panel node Yield handed out so an add-on cannot
// reopen /dev/dri/card* or /dev/fb* while its remaining descriptors are being closed.
func (d *Device) Revoke() {
	d.yieldMu.Lock()
	defer d.yieldMu.Unlock()
	d.revoked = true
	for _, g := range d.granted {
		restoreNode(g)
	}
	d.granted = nil
}

// Xorg's fbdev driver can leave just one visible page in the virtual mode (480x960
// instead of 480x2880 on checkers). We still have the original pages mapped and
// pan between them. Repair only that loss of rows, never a different display mode.
func restorePageHeight(want varInfo, pages int, mode func(uintptr, *varInfo) error) error {
	if pages <= 1 || want.Yres == 0 || uint64(want.YresVirtual) < uint64(want.Yres)*uint64(pages) {
		return nil
	}
	var now varInfo
	if err := mode(fbioGetVScreenInfo, &now); err != nil {
		return err
	}
	if now.Xres != want.Xres || now.Yres != want.Yres || now.XresVirtual != want.XresVirtual ||
		now.BitsPerPixel != want.BitsPerPixel || uint64(now.YresVirtual) >= uint64(want.Yres)*uint64(pages) {
		return nil
	}
	now.YresVirtual = want.YresVirtual
	now.Xoffset, now.Yoffset, now.Activate = 0, 0, 0 // FB_ACTIVATE_NOW; pageOnShow reads the new offset
	if err := mode(fbioPutVScreenInfo, &now); err != nil {
		return err
	}
	if now.YresVirtual < want.YresVirtual {
		return errors.New("framebuffer driver clamped the virtual height")
	}
	return nil
}

// Reclaim restores ownership of every panel node, marks every framebuffer page stale so the next
// frame writes all rows afresh, unblanks DRM fbdev emulation where needed, and starts techo5-gpu
// again on boards that use it.
func (d *Device) Reclaim() {
	d.yieldMu.Lock()
	defer d.yieldMu.Unlock()
	d.revoked = false
	if !d.yielded {
		d.videoSuspended = false
		return
	}
	wasVideo := d.videoSuspended
	d.videoSuspended = false
	for _, g := range d.granted {
		restoreNode(g)
	}
	d.granted = nil

	if d.yieldedFB && d.f != nil && d.out == nil && !wasVideo {
		if err := restorePageHeight(d.v, d.pages, func(req uintptr, v *varInfo) error {
			return ioctl(d.f.Fd(), req, unsafe.Pointer(v))
		}); err != nil {
			slog.Warn("screen: could not restore framebuffer pages after handoff", "err", err)
		}
	}
	d.yieldedFB = false
	d.shadow = nil
	d.stale = make([]bool, max(d.pages, 1))
	for i := range d.stale {
		d.stale[i] = true
	}
	if d.f != nil && !wasVideo {
		d.v.Xoffset, d.v.Yoffset = 0, 0
		if layout.AthenaMainline() || layout.ShowMainline() || layout.Skylight() || layout.ThinkSmartKernel() || unblankOnOpen {
			_ = ioctl(d.f.Fd(), fbioBlank, nil)
		}
	}
	// The add-on may have left another of the framebuffer's pages on show: the cores' first frame, if
	// the GPU is not back at once, goes to one not in view.
	d.pageOnShow()
	gpu.SetYielded(false)
	if d.gpu == nil && d.gpuPath.disp != nil && !d.closing {
		d.gpuPath.wait = 0
		d.gpuPath.retryAt = time.Time{}
		if err := d.enterGPU(); err != nil && !errors.Is(err, errPanelMode) {
			// Should DRM master take a moment longer to clear, paint on the framebuffer now and
			// retry the GPU in a second rather than waiting a full minute.
			d.gpuPath.wait = time.Second
			d.gpuPath.retryAt = time.Now().Add(time.Second)
			slog.Warn("screen: GPU not ready right after panel reclaim; retrying shortly", "err", err)
		}
	}
	d.yielded = false
	slog.Info("screen: reclaimed panel from add-on")
}

// SuspendForVideo reclaims DRM master for techo5-gpu while keeping the add-on's panel lease and
// granted render/input nodes intact (videostream1). Caller must have already disabled the add-on's
// compositor and dropped DRM master on its card fd via seat.sock.
func (d *Device) SuspendForVideo() error {
	d.yieldMu.Lock()
	defer d.yieldMu.Unlock()
	if !d.yielded || d.revoked {
		return errors.New("screen: panel is not yielded to an add-on")
	}
	if d.videoSuspended {
		return nil
	}
	if d.gpuPath.disp == nil || d.closing {
		return ErrNoGPU
	}
	gpu.SetYielded(false)
	d.gpuPath.wait = 0
	d.gpuPath.retryAt = time.Time{}
	if err := d.enterGPU(); err != nil {
		gpu.SetYielded(true)
		return err
	}
	d.videoSuspended = true
	d.yields++ // no frame of Waiting's after this, however soon the add-on is back
	slog.Info("screen: suspended add-on panel for hardware video")
	return nil
}

// ResumeFromVideo stops techo5-gpu (releasing DRM master) so DRM master can be restored to the
// add-on's compositor via seat.sock while the add-on keeps its panel lease.
func (d *Device) ResumeFromVideo() {
	d.yieldMu.Lock()
	defer d.yieldMu.Unlock()
	if !d.videoSuspended {
		return
	}
	_ = d.settle()
	_ = d.settleGPU()
	gpu.SetYielded(true)
	if d.gpu != nil {
		d.gpuPath.disp.Release(gpu.OnPurpose("screen: resumed add-on panel from video"))
		if err := gpu.ResetColor(); err != nil {
			slog.Warn("screen: could not reset panel color after video", "err", err)
		}
		d.gpu = nil
		d.gpuPath.ahead = false
		useLift(nil)
		d.tintTable = tintTable(d.tint)
	}
	d.videoSuspended = false
	slog.Info("screen: resumed add-on panel from hardware video")
}

// Yielded reports whether an add-on currently holds the panel.
func (d *Device) Yielded() bool {
	d.yieldMu.Lock()
	defer d.yieldMu.Unlock()
	return d.yielded
}

func (d *Device) detectPanel(sysRoot, devRoot string) PanelInfo {
	if info, ok := detectDRMPanel(sysRoot, devRoot); ok {
		return info
	}
	dev := filepath.Join(devRoot, "fb0")
	if _, err := os.Stat(dev); err != nil {
		dev = devPath
	}
	w, h := d.panelW, d.panelH
	rot := 0
	if (w == 800 && h == 1280) || (w == 480 && h == 960) {
		rot = 90
	}
	return PanelInfo{Kind: "fbdev", Device: dev, Width: w, Height: h, Rotation: rot}
}

func detectDRMPanel(sysRoot, devRoot string) (PanelInfo, bool) {
	cards, _ := filepath.Glob(filepath.Join(devRoot, "dri", "card*"))
	if len(cards) == 0 {
		return PanelInfo{}, false
	}
	conns, _ := filepath.Glob(filepath.Join(sysRoot, "class", "drm", "card*-*"))
	sort.Strings(conns)
	var renderNode string
	if renders, _ := filepath.Glob(filepath.Join(devRoot, "dri", "renderD*")); len(renders) > 0 {
		sort.Strings(renders)
		renderNode = renders[0]
	}
	for _, c := range conns {
		cardName, conn, ok := strings.Cut(filepath.Base(c), "-")
		if !ok {
			continue
		}
		b, err := os.ReadFile(filepath.Join(c, "status"))
		if err != nil || strings.TrimSpace(string(b)) != "connected" {
			continue
		}
		w, h, ok := firstDRMMode(filepath.Join(c, "modes"))
		if !ok {
			continue
		}
		dev := filepath.Join(devRoot, "dri", cardName)
		if _, err := os.Stat(dev); err != nil {
			continue
		}
		// A portrait panel in a landscape device is turned with the wl_output transform 270, the
		// ThinkSmart View's too: its kernel turns the picture half a turn for the fbdev the core draws
		// on, not for a compositor on the card, so 90 showed an add-on's picture upside down
		// (techo5-browser#1, checked on a unit with wlr-randr).
		rot := 0
		if (w == 800 && h == 1280) || (w == 480 && h == 960) {
			rot = 270
		}
		return PanelInfo{
			Kind:       "drm",
			Device:     dev,
			RenderNode: renderNode,
			Connector:  conn,
			Width:      w,
			Height:     h,
			Rotation:   rot,
		}, true
	}
	return PanelInfo{}, false
}

func firstDRMMode(path string) (w, h int, ok bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, 0, false
	}
	line, _, _ := strings.Cut(string(b), "\n")
	line = strings.TrimRight(strings.TrimSpace(line), "ip")
	ws, hs, found := strings.Cut(line, "x")
	w, err1 := strconv.Atoi(ws)
	h, err2 := strconv.Atoi(hs)
	if !found || err1 != nil || err2 != nil || w <= 0 || h <= 0 {
		return 0, 0, false
	}
	return w, h, true
}
