//go:build !dot && !panel

package screen

import (
	"errors"
	"image"
	"os"
	"path/filepath"
	"testing"
)

func TestRestorePageHeight(t *testing.T) {
	want := varInfo{Xres: 480, Yres: 960, XresVirtual: 480, YresVirtual: 2880, BitsPerPixel: 32, Yoffset: 1920}
	for _, tc := range []struct {
		name          string
		pages         int
		height, bpp   uint32
		reads, writes int
	}{
		{"checkers after Xorg", 3, 960, 32, 1, 1},
		{"unchanged", 3, 2880, 32, 1, 0},
		{"larger virtual surface", 3, 3840, 32, 1, 0},
		{"only two pages mapped", 2, 1920, 32, 1, 0},
		{"single page", 1, 960, 32, 0, 0},
		{"different mode", 3, 960, 16, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reads, writes := 0, 0
			err := restorePageHeight(want, tc.pages, func(req uintptr, v *varInfo) error {
				switch req {
				case fbioGetVScreenInfo:
					reads++
					*v = want
					v.YresVirtual, v.BitsPerPixel, v.Pixclock, v.Activate = tc.height, tc.bpp, 123, 16
				case fbioPutVScreenInfo:
					writes++
					if v.YresVirtual != 2880 || v.Yoffset != 0 || v.Activate != 0 || v.Pixclock != 123 {
						t.Fatalf("unexpected mode: %+v", *v)
					}
				default:
					t.Fatalf("unexpected ioctl: %#x", req)
				}
				return nil
			})
			if err != nil || reads != tc.reads || writes != tc.writes {
				t.Fatalf("reads=%d writes=%d err=%v", reads, writes, err)
			}
		})
	}
	for _, fail := range []uintptr{fbioGetVScreenInfo, fbioPutVScreenInfo} {
		failure := errors.New("mode unavailable")
		err := restorePageHeight(want, 3, func(req uintptr, v *varInfo) error {
			if req == fail {
				return failure
			}
			*v = want
			v.YresVirtual = 960
			return nil
		})
		if !errors.Is(err, failure) {
			t.Errorf("ioctl %#x: got %v", fail, err)
		}
	}
}

func TestYieldAndReclaimDRMAndFBDev(t *testing.T) {
	sysDir := t.TempDir()
	devDir := t.TempDir()
	oldSys, oldDev, oldGrant, oldRestore := panelSysRoot, panelDevRoot, grantNode, restoreNode
	t.Cleanup(func() {
		panelSysRoot, panelDevRoot, grantNode, restoreNode = oldSys, oldDev, oldGrant, oldRestore
	})
	panelSysRoot, panelDevRoot = sysDir, devDir

	var granted []string
	var restored []string
	grantNode = func(path string, uid uint32) (savedNode, bool) {
		if _, err := os.Stat(path); err != nil {
			return savedNode{}, false
		}
		granted = append(granted, filepath.Base(path))
		return savedNode{path: path, uid: 0, gid: 0, mode: 0o600}, true
	}
	restoreNode = func(s savedNode) {
		restored = append(restored, filepath.Base(s.path))
	}

	// Without DRM connectors, Yield reports fbdev with Show 5 portrait->landscape 90° rotation.
	fb0 := filepath.Join(devDir, "fb0")
	if err := os.WriteFile(fb0, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	d := &Device{
		panelW:    480,
		panelH:    960,
		line:      480 * 4,
		pageBytes: 480 * 960 * 4,
		pages:     2,
		mem:       make([]byte, 2*480*960*4),
		canvas:    image.NewRGBA(image.Rect(0, 0, 960, 480)),
	}
	if _, err := d.Yield(0); err == nil {
		t.Fatal("Yield(0) succeeded; must reject non-add-on UID")
	}
	if _, err := d.Yield(1000); err == nil {
		t.Fatal("Yield(1000) succeeded; must reject non-add-on UID")
	}
	info, err := d.Yield(30001)
	if err != nil {
		t.Fatalf("Yield fbdev: %v", err)
	}
	if info.Kind != "fbdev" || info.Width != 480 || info.Height != 960 || info.Rotation != 90 {
		t.Fatalf("fbdev info = %+v", info)
	}
	if !d.Yielded() || !d.yieldedFB {
		t.Fatal("Yielded() = false")
	}

	// While yielded, Present does not write to the framebuffer memory.
	d.canvas.Pix[0] = 0xff
	if err := d.Present(); err != nil {
		t.Fatalf("Present while yielded: %v", err)
	}
	for i, b := range d.mem {
		if b != 0 {
			t.Fatalf("Present wrote byte %d=%#x while yielded", i, b)
		}
	}

	// Revoke restores device node permissions immediately while keeping Yielded() true until Reclaim.
	d.Revoke()
	if !d.Yielded() {
		t.Fatal("Yielded() went false on Revoke before Reclaim")
	}
	if len(restored) != len(granted) || len(restored) == 0 {
		t.Fatalf("after Revoke: granted=%v restored=%v", granted, restored)
	}

	d.Reclaim()
	if d.Yielded() || d.yieldedFB {
		t.Fatal("Yielded() stayed true after Reclaim")
	}
	if len(restored) != len(granted) {
		t.Fatalf("after Reclaim: granted=%v restored=%v", granted, restored)
	}
	for i, st := range d.stale {
		if !st {
			t.Fatalf("page %d not marked stale after Reclaim", i)
		}
	}

	// With a connected DRM DSI-1 800x1280 or 480x960 connector, Yield reports DRM with 270° wl_output
	// transform and render node.
	if err := os.MkdirAll(filepath.Join(devDir, "dri"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"card0", "renderD128"} {
		if err := os.WriteFile(filepath.Join(devDir, "dri", n), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	connDir := filepath.Join(sysDir, "class", "drm", "card0-DSI-1")
	if err := os.MkdirAll(connDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(connDir, "status"), []byte("connected\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"800x1280\n", "480x960\n"} {
		if err := os.WriteFile(filepath.Join(connDir, "modes"), []byte(mode), 0o644); err != nil {
			t.Fatal(err)
		}
		drmInfo, err := d.Yield(30001)
		if err != nil {
			t.Fatalf("Yield drm (%q): %v", mode, err)
		}
		if d.yieldedFB || drmInfo.Kind != "drm" || drmInfo.Connector != "DSI-1" || drmInfo.Rotation != 270 ||
			filepath.Base(drmInfo.RenderNode) != "renderD128" {
			t.Fatalf("drm info (%q) = %+v", mode, drmInfo)
		}
		d.Revoke()
		d.Reclaim()
	}
}
