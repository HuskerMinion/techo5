//go:build !dot && !spot

package display

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/portal"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/touch"
)

// The sign-in pages draw on every panel; with SHOW_PREVIEW set each is written there to look at. The
// names, the password and the address are made up.
func TestPortalPagesDraw(t *testing.T) {
	previewFont(t)
	at := time.Date(2026, 9, 16, 14, 7, 0, 0, time.Local)
	sky := home.Weather{Condition: "partlycloudy", Temp: "72°"}
	mac := "02:00:00:00:ab:12"
	running := &portalView{page: portalRunning, episode: 1, capable: true, mac: mac, name: "TECHO5-AB12",
		password: "k7mq3vtx9cwe", code: "WIFI:T:WPA;S:TECHO5-AB12;P:k7mq3vtx9cwe;;", left: 9*time.Minute + 41*time.Second, phones: 1}
	scenes := map[string]scene{
		"clock-portal-pill":        {now: at, phase: "idle", weather: sky, linkDown: linkPortal},
		"portal-notice":            {now: at, phase: "idle", linkDown: linkPortal, portal: &portalView{page: portalNotice, episode: 1, capable: true, mac: mac}},
		"portal-notice-no-hotspot": {now: at, phase: "idle", linkDown: linkPortal, portal: &portalView{page: portalNotice, episode: 1, mac: mac}},
		"portal-starting":          {now: at, phase: "idle", linkDown: linkPortal, portal: &portalView{page: portalStarting, episode: 1, capable: true}},
		"portal-hotspot":           {now: at, phase: "idle", linkDown: linkPortal, portal: running},
		"portal-online":            {now: at, phase: "idle", portal: &portalView{page: portalOnline, episode: 1, capable: true}},
		"portal-failed":            {now: at, phase: "idle", linkDown: linkPortal, portal: &portalView{page: portalFailed, episode: 1, mac: mac}},
	}
	dir := os.Getenv("SHOW_PREVIEW")
	for _, panel := range []struct {
		name       string
		wide, high int
	}{
		{"-show5", showWide, showHigh},
		{"-show8", show8Wide, show8High},
		{"-skylight", skylightWide, skylightHigh},
	} {
		for name, s := range scenes {
			img := image.NewRGBA(image.Rect(0, 0, panel.wide, panel.high))
			r := newRenderer(img)
			r.draw(s)
			if name == "clock-portal-pill" && r.portalPillAt().Empty() {
				t.Errorf("%s%s: the pill's place was not kept for its tap", name, panel.name)
			}
			if dir == "" {
				continue
			}
			f, err := os.Create(filepath.Join(dir, name+panel.name+".png"))
			if err != nil {
				t.Fatal(err)
			}
			if err := png.Encode(f, img); err != nil {
				t.Fatal(err)
			}
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// The notice is up for a finding until it is put away, and comes back for the next one; a hotspot's
// pages are up whatever was put away.
func TestPortalNoticeOncePerFinding(t *testing.T) {
	st := portal.State{Detected: true, Episode: 3, Capable: true}
	saved := portalState
	portalState = func() portal.State { return st }
	t.Cleanup(func() { portalState = saved })
	t.Cleanup(func() { noticePut.Store(0) })
	d := &Display{}
	now := time.Now()
	if v := d.portalViewAt(now); v == nil || v.page != portalNotice {
		t.Fatalf("a finding: %+v", v)
	}
	noticePut.Store(3)
	if v := d.portalViewAt(now); v != nil {
		t.Errorf("put away, still %+v", v)
	}
	st.Hotspot = portal.Hotspot{Phase: portal.Running, Name: "TECHO5-AB12", Until: now.Add(time.Minute)}
	if v := d.portalViewAt(now); v == nil || v.page != portalRunning || v.left != time.Minute {
		t.Errorf("a hotspot: %+v", v)
	}
	st.Hotspot = portal.Hotspot{}
	st.Episode = 4
	if v := d.portalViewAt(now); v == nil || v.page != portalNotice {
		t.Errorf("the next finding: %+v", v)
	}
	st.Detected = false
	if v := d.portalViewAt(now); v != nil {
		t.Errorf("no finding: %+v", v)
	}
}

// The longest languages' words fit the pages: German and Turkish, and Japanese, which has no spaces to
// wrap at.
func TestPortalPagesInOtherLanguages(t *testing.T) {
	previewFont(t)
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	t.Cleanup(func() { _ = config.Set().Screen().Language("") })
	at := time.Date(2026, 9, 16, 14, 7, 0, 0, time.Local)
	scenes := map[string]scene{
		"portal-notice": {now: at, phase: "idle", portal: &portalView{page: portalNotice, episode: 1, capable: true, mac: "02:00:00:00:ab:12"}},
		"portal-hotspot": {now: at, phase: "idle", portal: &portalView{page: portalRunning, episode: 1, capable: true, name: "TECHO5-AB12",
			password: "k7mq3vtx9cwe", code: "WIFI:T:WPA;S:TECHO5-AB12;P:k7mq3vtx9cwe;;", left: 9 * time.Minute, phones: 2}},
	}
	dir := os.Getenv("SHOW_PREVIEW")
	for _, lang := range []string{"de", "tr", "ja"} {
		if err := config.Set().Screen().Language(lang); err != nil {
			t.Fatal(err)
		}
		for name, s := range scenes {
			img := image.NewRGBA(image.Rect(0, 0, showWide, showHigh))
			newRenderer(img).draw(s)
			if dir == "" {
				continue
			}
			f, err := os.Create(filepath.Join(dir, name+"-"+lang+"-show5.png"))
			if err != nil {
				t.Fatal(err)
			}
			if err := png.Encode(f, img); err != nil {
				t.Fatal(err)
			}
			_ = f.Close()
		}
	}
}

// A tap on the pill that says the network wants a sign-in brings the notice back; a tap anywhere while
// no such pill is drawn is left to the page.
func TestPortalPillBringsTheNoticeBack(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, showWide, showHigh))
	t.Cleanup(func() { noticePut.Store(0) })
	noticePut.Store(3)
	d := &Display{r: newRenderer(img)}
	tap := func(x, y int) bool { return d.portalPillGesture(touch.Gesture{Kind: touch.Tap, X: x, Y: y}) }
	if tap(5, 5) || noticePut.Load() != 3 {
		t.Fatal("a tap in the corner, with no pill, was taken for one")
	}
	d.r.setPortalPill(image.Rect(300, 4, 660, 32))
	if !tap(480, 18) || noticePut.Load() != 0 {
		t.Error("a tap on the pill did not bring the notice back")
	}
	if tap(480, 200) {
		t.Error("a tap under the pill was taken for one")
	}
}

// A screenshot of the hotspot's page leaves the device without the password and the code: covered in
// the copy handed out, while the panel keeps them.
func TestScreenshotHidesThePassword(t *testing.T) {
	previewFont(t)
	img := image.NewRGBA(image.Rect(0, 0, showWide, showHigh))
	r := newRenderer(img)
	pw := "k7mq3vtx9cwe"
	r.draw(scene{now: time.Now(), phase: "idle", portal: &portalView{page: portalRunning, episode: 1, capable: true,
		name: "TECHO5-AB12", password: pw, code: "WIFI:T:WPA;S:TECHO5-AB12;P:" + pw + ";;", left: time.Minute}})
	r.portalPillMu.Lock()
	secrets := append([]image.Rectangle(nil), r.secrets...)
	r.portalPillMu.Unlock()
	if len(secrets) != 2 {
		t.Fatalf("%d places marked, want the code and the password", len(secrets))
	}
	d := &Display{r: r, shots: make(chan chan *image.RGBA, 1)}
	reply := make(chan *image.RGBA, 1)
	d.shots <- reply
	d.answerShots()
	shot := <-reply
	for _, b := range secrets {
		one := shot.RGBAAt(b.Min.X+b.Dx()/2, b.Min.Y+b.Dy()/2)
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				if shot.RGBAAt(x, y) != one {
					t.Fatalf("something left at %d,%d in %v", x, y, b)
				}
			}
		}
		if img.RGBAAt(b.Min.X+b.Dx()/2, b.Min.Y+b.Dy()/2) == one && b == secrets[0] {
			t.Error("the panel's own frame was covered too")
		}
	}
	// The next frame without the page has nothing to cover.
	r.draw(scene{now: time.Now(), phase: "idle"})
	r.portalPillMu.Lock()
	n := len(r.secrets)
	r.portalPillMu.Unlock()
	if n != 0 {
		t.Errorf("%d places still marked with no hotspot drawn", n)
	}
}

// Only a hotspot's page keeps the screen lit over the night; the notice keeps to the night's rules, and
// the red clock stays over it.
func TestOnlyTheHotspotLightsTheNight(t *testing.T) {
	st := portal.State{Detected: true, Episode: 1, Capable: true}
	saved := portalState
	portalState = func() portal.State { return st }
	t.Cleanup(func() { portalState = saved })
	if signInUp() {
		t.Error("the notice alone counted as asked at the device")
	}
	for _, ph := range []portal.Phase{portal.Starting, portal.Running, portal.Online, portal.Failed} {
		st.Hotspot.Phase = ph
		if !signInUp() {
			t.Errorf("phase %d did not count", ph)
		}
	}
	notice := scene{redClock: true, phase: "idle", portal: &portalView{page: portalNotice, episode: 1}}
	if !notice.redClockFace() {
		t.Error("the notice took the red clock's place")
	}
	running := scene{redClock: true, phase: "idle", portal: &portalView{page: portalRunning, episode: 1}}
	if running.redClockFace() {
		t.Error("the hotspot's page was under the red clock")
	}
}
