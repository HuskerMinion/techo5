//go:build !dot && !panel

package screen

import (
	"errors"
	"image"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"golang.org/x/sys/unix"
)

// yieldTo gives a fresh in-memory panel to an add-on, with a DRM panel or a framebuffer alone.
func yieldTo(t *testing.T, drm bool) *Device {
	t.Helper()
	oldSys, oldDev, oldGrant, oldRestore := panelSysRoot, panelDevRoot, grantNode, restoreNode
	t.Cleanup(func() { panelSysRoot, panelDevRoot, grantNode, restoreNode = oldSys, oldDev, oldGrant, oldRestore })
	panelSysRoot, panelDevRoot = t.TempDir(), t.TempDir()
	grantNode = func(string, uint32) (savedNode, bool) { return savedNode{}, false }
	restoreNode = func(savedNode) {}
	if drm {
		conn := filepath.Join(panelSysRoot, "class", "drm", "card0-DSI-1")
		for _, dir := range []string{conn, filepath.Join(panelDevRoot, "dri")} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		for f, s := range map[string]string{filepath.Join(conn, "status"): "connected\n",
			filepath.Join(conn, "modes"): "480x960\n", filepath.Join(panelDevRoot, "dri", "card0"): ""} {
			if err := os.WriteFile(f, []byte(s), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	w, h := 960, 480
	if !rotated {
		w, h = 480, 960
	}
	d := &Device{panelW: 480, panelH: 960, line: 480 * 4, pageBytes: 480 * 960 * 4, pages: 2,
		mem: make([]byte, 2*480*960*4), canvas: image.NewRGBA(image.Rect(0, 0, w, h)), shift: [4]uint{16, 8, 0, 24}}
	if _, err := d.Yield(30001); err != nil {
		t.Fatal(err)
	}
	return d
}

func gray(size image.Point) *image.RGBA {
	img := image.NewRGBA(image.Rectangle{Max: size})
	for i := range img.Pix {
		img.Pix[i] = 0x55
	}
	return img
}

func written(d *Device) bool {
	for _, b := range d.mem {
		if b != 0 {
			return true
		}
	}
	return false
}

// While an add-on starts up the framebuffer takes a picture on a DRM panel, and none once TECHO5 has the
// panel back or another add-on was given it. Where the framebuffer is the panel there is none to give.
func TestWaiting(t *testing.T) {
	if yieldTo(t, false).Waiting() != nil {
		t.Error("a waiting picture over the clock on a framebuffer panel")
	}

	d := yieldTo(t, true)
	show, img := d.Waiting(), gray(d.canvas.Rect.Size())
	if show == nil {
		t.Fatal("no waiting picture on a DRM panel")
	}
	if err := show(img); err != nil || !written(d) {
		t.Fatalf("the first frame: %v, written %v", err, written(d))
	}
	if _, err := d.Yield(30002); err != nil {
		t.Fatal(err)
	}
	clear(d.mem)
	if err := show(img); !errors.Is(err, ErrPanelTaken) || written(d) {
		t.Errorf("a frame for the add-on before: %v, written %v", err, written(d))
	}
	show = d.Waiting()
	d.Reclaim()
	clear(d.mem)
	if err := show(img); !errors.Is(err, ErrPanelTaken) || written(d) {
		t.Errorf("a frame after Reclaim: %v, written %v", err, written(d))
	}
	if d.Waiting() != nil {
		t.Error("a waiting picture with no add-on on the panel")
	}
}

// TECHO5 can go away while an add-on is starting up: Close waits for the frame under way, and none after it
// touches the memory it let go of.
func TestWaitingWhileClosing(t *testing.T) {
	for range 20 {
		d := yieldTo(t, true)
		mem, err := unix.Mmap(-1, 0, len(d.mem), unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED|unix.MAP_ANON)
		if err != nil {
			t.Fatal(err)
		}
		d.mem = mem
		show, img := d.Waiting(), gray(d.canvas.Rect.Size())
		started := make(chan struct{})
		var wg sync.WaitGroup
		wg.Go(func() {
			first := sync.OnceFunc(func() { close(started) })
			for show(img) == nil {
				first()
			}
			first()
		})
		<-started
		if err := d.Close(); err != nil {
			t.Error(err)
		}
		wg.Wait()
		if err := show(img); !errors.Is(err, ErrPanelTaken) {
			t.Errorf("a frame after Close: %v", err)
		}
	}
}
