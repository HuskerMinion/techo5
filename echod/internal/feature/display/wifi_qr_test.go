//go:build !dot && !spot

package display

import (
	"cmp"
	"context"
	"errors"
	"image"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wifi"
)

func setWifiQRCamera(t *testing.T, available bool) {
	t.Helper()
	prev := wifiQRCamera
	wifiQRCamera = func() bool { return available }
	t.Cleanup(func() { wifiQRCamera = prev })
}

// The "Scan a Wi-Fi QR code" button appears on the Wi-Fi page and the first-run Wi-Fi step only when
// this build has the QR scan page and a camera is present.
func TestWifiQRButtonVisibility(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	t.Cleanup(func() { _ = config.Set().Screen().Language("") })

	r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	barY := r.h - r.wifiDoneBar()/2

	setWifiQRCamera(t, false)
	if wifiQROffered() {
		t.Fatal("wifiQROffered() = true with no camera")
	}
	if h := r.wifiListHit(r.w/2, barY); h.scanQR {
		t.Fatal("Wi-Fi bar hit scanQR with no camera")
	}
	for _, connected := range []bool{false, true} {
		v := firstRunView{step: frWifi, wifi: wifi.Status{Connected: connected}, wifiQR: wifiQROffered()}
		for _, b := range firstRunButtons(v) {
			if b.act == "wifiqr" {
				t.Fatalf("first-run wifi buttons (connected=%v) offered wifiqr with no camera", connected)
			}
		}
	}

	setWifiQRCamera(t, true)
	if !wifiQROffered() {
		t.Fatal("wifiQROffered() = false with camera present")
	}
	if h := r.wifiListHit(r.w/8, barY); !h.rescan || h.scanQR || h.done {
		t.Fatalf("left quarter hit = %+v, want rescan", h)
	}
	if h := r.wifiListHit(r.w/2, barY); !h.scanQR || h.rescan || h.done {
		t.Fatalf("middle half hit = %+v, want scanQR", h)
	}
	if h := r.wifiListHit(r.w*7/8, barY); !h.done || h.rescan || h.scanQR {
		t.Fatalf("right quarter hit = %+v, want done", h)
	}

	for _, connected := range []bool{false, true} {
		v := firstRunView{step: frWifi, wifi: wifi.Status{Connected: connected}, wifiQR: wifiQROffered()}
		buttons := firstRunButtons(v)
		found := false
		for _, b := range buttons {
			if b.act == "wifiqr" && b.label == tr("ui_wifi_qr_scan") {
				found = true
			}
		}
		if !found {
			t.Fatalf("first-run wifi buttons (connected=%v) missing wifiqr: %+v", connected, buttons)
		}
		// All three buttons must stay inside the first-run card's margins.
		left := r.margin + r.s(40)
		right := r.w - r.margin - r.s(40)
		rects := r.frButtonRects(buttons)
		if len(rects) != len(buttons) {
			t.Fatalf("frButtonRects len = %d, want %d", len(rects), len(buttons))
		}
		for i, b := range rects {
			if b.Min.X < left || b.Max.X > right {
				t.Errorf("button %d (%q) rect %v outside card [%d..%d]", i, buttons[i].label, b, left, right)
			}
		}
		// Drawing both pages with the button visible must not panic.
		r.draw(scene{now: time.Now(), phase: "idle", showWifi: true})
		r.firstRun(scene{now: time.Now(), phase: "idle"}, v)
	}
}

// Reading a valid Wi-Fi QR code from the Wi-Fi page closes the scan, releases the camera, and hands
// the parsed SSID and passphrase to the same join path keyboard entry uses.
func TestWifiQRScanJoinsNetwork(t *testing.T) {
	tests := []struct {
		name     string
		qr       string
		wantSSID string
		wantPass string
		joinErr  error
		wantErr  string // shown for joinErr; its own text when empty
	}{
		{
			name:     "WPA with escapes and hidden",
			qr:       `WIFI:T:WPA;S:My\;Home;P:sec\:ret\"123;H:true;;`,
			wantSSID: "My;Home",
			wantPass: `sec:ret"123`,
		},
		{
			name:     "open network",
			qr:       "WIFI:T:nopass;S:GuestCafe;;",
			wantSSID: "GuestCafe",
			wantPass: "",
		},
		{
			name:     "join error shown on Wi-Fi page",
			qr:       "WIFI:T:WPA;S:WrongPass;P:not-the-pass;;",
			wantSSID: "WrongPass",
			wantPass: "not-the-pass",
			joinErr:  errors.New("wrong passphrase"),
		},
		{
			name:     "code marked WPA3 joined as WPA2",
			qr:       "WIFI:T:SAE;S:MixedNet;P:passphrase;;",
			wantSSID: "MixedNet",
			wantPass: "passphrase",
		},
		{
			name:     "code marked WPA3 that fails says it may be WPA3-only",
			qr:       "WIFI:T:SAE;S:ModernOnly;P:passphrase;;",
			wantSSID: "ModernOnly",
			wantPass: "passphrase",
			joinErr:  errors.New("no answer"),
			wantErr:  tr("ui_wifi_qr_wpa3"),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			setWifiQRCamera(t, true)
			pic := qrPictureOf(t, tc.qr)
			released := standInScanCamera(t, func() *image.RGBA { return pic })

			type joinCall struct {
				ssid, pass string
			}
			joined := make(chan joinCall, 1)
			prevJoin := wifiJoinFunc
			wifiJoinFunc = func(_ context.Context, ssid, passphrase string) error {
				joined <- joinCall{ssid: ssid, pass: passphrase}
				return tc.joinErr
			}
			t.Cleanup(func() { wifiJoinFunc = prevJoin })

			d := scanDisplay()
			d.mu.Lock()
			d.wifiOpen = true
			d.mu.Unlock()

			// Tap the middle of the Wi-Fi page's bottom bar ("Scan a Wi-Fi QR code").
			d.wifiTap(d.r.w/2, d.r.h-d.r.wifiDoneBar()/2)

			select {
			case got := <-joined:
				if got.ssid != tc.wantSSID || got.pass != tc.wantPass {
					t.Fatalf("join(%q, %q), want (%q, %q)", got.ssid, got.pass, tc.wantSSID, tc.wantPass)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("QR scan did not hand off to wifiJoinFunc")
			}

			waitUntil(t, "scan page did not close", func() bool { return !d.qrScanUp() })
			waitUntil(t, "camera was not released", released)

			if tc.joinErr != nil {
				waitUntil(t, "join error was not shown on Wi-Fi page", func() bool {
					d.mu.Lock()
					defer d.mu.Unlock()
					return d.wifi.busy == "" && d.wifi.err == cmp.Or(tc.wantErr, tc.joinErr.Error())
				})
			}
		})
	}
}

// Non-Wi-Fi codes, malformed Wi-Fi codes, WEP and enterprise networks are refused
// without calling wifi.Join, and their reason is shown on the Wi-Fi page.
func TestWifiQRScanRefusalsAndErrors(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	t.Cleanup(func() { _ = config.Set().Screen().Language("") })

	tests := []struct {
		name    string
		qr      string
		wantErr string
	}{
		{
			name:    "not a Wi-Fi code",
			qr:      "https://example.com/hello",
			wantErr: tr("ui_wifi_qr_not_wifi"),
		},
		{
			name:    "malformed Wi-Fi code",
			qr:      "WIFI:T:WPA;S:NoPass;;",
			wantErr: tr("ui_wifi_qr_invalid"),
		},
		{
			name:    "WEP refused",
			qr:      "WIFI:T:WEP;S:OldRouter;P:1234567890;;",
			wantErr: tr("ui_wifi_qr_wep"),
		},
		{
			name:    "enterprise refused",
			qr:      "WIFI:T:WPA2-EAP;S:Campus;E:PEAP;P:passphrase;;",
			wantErr: tr("ui_wifi_qr_enterprise"),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			setWifiQRCamera(t, true)
			pic := qrPictureOf(t, tc.qr)
			released := standInScanCamera(t, func() *image.RGBA { return pic })

			var joinCalls atomic.Int32
			prevJoin := wifiJoinFunc
			wifiJoinFunc = func(_ context.Context, _, _ string) error {
				joinCalls.Add(1)
				return nil
			}
			t.Cleanup(func() { wifiJoinFunc = prevJoin })

			d := scanDisplay()
			d.mu.Lock()
			d.wifiOpen = true
			d.mu.Unlock()

			d.wifiTap(d.r.w/2, d.r.h-d.r.wifiDoneBar()/2)

			waitUntil(t, "Wi-Fi page did not show QR error", func() bool {
				d.mu.Lock()
				defer d.mu.Unlock()
				return d.qrscan == nil && d.wifi.err == tc.wantErr
			})
			waitUntil(t, "camera was not released", released)
			if joinCalls.Load() != 0 {
				t.Fatalf("wifiJoinFunc called %d times on refused QR, want 0", joinCalls.Load())
			}
		})
	}
}

// A Wi-Fi QR scan keeps the raw read text out of the scan page's view so passphrases are never drawn.
func TestWifiQRHidesCodeFromScanView(t *testing.T) {
	q := &qrScan{
		until:    time.Now().Add(time.Minute),
		hideCode: true,
		code:     "WIFI:T:WPA;S:Home;P:super-secret;;",
	}
	if v := q.view(time.Now()); v.code != "" {
		t.Fatalf("qrScan.view().code = %q with hideCode=true, want empty", v.code)
	}
}

// Canceling a QR scan opened from first run closes the Wi-Fi page underneath and returns to first run.
func TestFirstRunWifiQRCancelReturnsToFirstRun(t *testing.T) {
	setWifiQRCamera(t, true)
	blank := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	released := standInScanCamera(t, func() *image.RGBA { return blank })

	d := scanDisplay()
	d.firstRunDo(frWifi, "wifiqr")
	if !d.qrScanUp() {
		t.Fatal("firstRunDo(wifiqr) did not open QR scan page")
	}
	d.mu.Lock()
	open := d.wifiOpen
	d.mu.Unlock()
	if !open {
		t.Fatal("firstRunDo(wifiqr) did not open Wi-Fi page underneath")
	}

	c := d.r.qrCancelRect()
	d.qrScanTap(c.Min.X+c.Dx()/2, c.Min.Y+c.Dy()/2)

	waitUntil(t, "Cancel did not close scan and return to first run", func() bool {
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.qrscan == nil && !d.wifiOpen
	})
	waitUntil(t, "camera was not released", released)
}
