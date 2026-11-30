//go:build spot

package display

import (
	"image"
	"image/color"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/portal"
)

// Each page's answers are where the face draws them, and a tap between them answers nothing.
func TestPortalTapSpot(t *testing.T) {
	type got struct{ start, put, cancel, dismiss bool }
	for _, c := range []struct {
		name    string
		page    portalPage
		capable bool
		y       int
		want    got
	}{
		{"notice sign in", portalNotice, true, askYesY, got{start: true, put: true}},
		{"notice not now", portalNotice, true, askNoY, got{put: true}},
		{"notice words", portalNotice, true, 170, got{}},
		{"no hotspot OK", portalNotice, false, askYesY, got{put: true}},
		{"no hotspot, no Not now", portalNotice, false, askNoY, got{}},
		{"starting cancel", portalStarting, true, askYesY, got{put: true, cancel: true}},
		{"running cancel", portalRunning, true, portalCancelY, got{put: true, cancel: true}},
		{"running password", portalRunning, true, 300, got{}},
		{"running code", portalRunning, true, 120, got{}},
		{"online OK", portalOnline, true, askYesY, got{dismiss: true}},
		{"failed OK", portalFailed, false, askYesY, got{dismiss: true}},
	} {
		s, p, cn, d := portalTapSpot(c.page, c.capable, c.y)
		if (got{s, p, cn, d}) != c.want {
			t.Errorf("%s: got %+v, want %+v", c.name, got{s, p, cn, d}, c.want)
		}
	}
}

// A tap of the clock brings the notice back only while the network wants a sign-in, the notice was
// put away for this finding, and no hotspot is up.
func TestPortalNoticeAgainSpot(t *testing.T) {
	saved, put := portalState, noticePut.Load()
	t.Cleanup(func() { portalState = saved; noticePut.Store(put) })
	st := portal.State{Detected: true, Episode: 3}
	portalState = func() portal.State { return st }

	noticePut.Store(0)
	if portalNoticeAgain() {
		t.Error("brought back a notice that was not put away")
	}
	noticePut.Store(3)
	if !portalNoticeAgain() || noticePut.Load() != 0 {
		t.Error("the put-away notice was not brought back")
	}
	noticePut.Store(3)
	st.Hotspot.Phase = portal.Running
	if portalNoticeAgain() {
		t.Error("brought the notice over a running hotspot")
	}
	st.Hotspot.Phase, st.Detected = portal.Off, false
	if portalNoticeAgain() {
		t.Error("brought the notice back for a network that no longer wants a sign-in")
	}
}

// A screenshot of the hotspot's face has neither the password nor the code on it.
func TestPortalSecretsSpot(t *testing.T) {
	previewFont(t)
	img := image.NewRGBA(image.Rect(0, 0, side, side))
	r := newRoundRenderer(img)
	r.draw(roundScene{now: time.Date(2026, 9, 16, 14, 7, 0, 0, time.Local), phase: "idle", portal: &portalView{page: portalRunning,
		episode: 1, capable: true, name: "TECHO5-AB12", password: "k7mq3vtx9cwe", code: "WIFI:T:WPA;S:TECHO5-AB12;P:k7mq3vtx9cwe;;",
		left: 9 * time.Minute}})
	shot := image.NewRGBA(img.Rect)
	copy(shot.Pix, img.Pix)
	r.hideSecretsSpot(shot)
	if len(r.secrets) != 2 {
		t.Fatalf("%d secrets marked, want the code and the password", len(r.secrets))
	}
	bg := color.RGBAModel.Convert(colBackground).(color.RGBA)
	for _, b := range r.secrets {
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				if shot.RGBAAt(x, y) != bg {
					t.Fatalf("secret %v shows at %d,%d", b, x, y)
				}
			}
		}
	}
	// The frame itself still has them, for whoever stands at the screen.
	code := r.secrets[0]
	if img.RGBAAt(code.Min.X+2, code.Min.Y+2) == bg {
		t.Error("the code is missing from the frame")
	}
	// The next frame without the page forgets them.
	r.draw(roundScene{now: time.Date(2026, 9, 16, 14, 8, 0, 0, time.Local), phase: "idle"})
	if len(r.secrets) != 0 {
		t.Errorf("%d secrets kept after the page went", len(r.secrets))
	}
}
