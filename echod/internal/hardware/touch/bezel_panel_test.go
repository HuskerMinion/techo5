//go:build panel

package touch

import (
	"context"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/panelscreen"
	"github.com/HuskerMinion/techo5/echod/internal/lib/panelscreen/panelfake"
)

type pt = panelscreen.Touch

const (
	dn = panelscreen.Down
	mv = panelscreen.Move
	up = panelscreen.Up
)

// Touches on the band of a tablet stood on end arrive in the canvas's pixels and are reported in the
// band's: the band's first row is the page's row 0, for every size of tablet.
func TestTouchesAreMovedIntoThePagesFrame(t *testing.T) {
	for _, c := range []struct{ w, h, top, bh int }{
		{800, 1280, 390, 500}, {768, 1280, 410, 460}, {600, 1024, 336, 351}, {480, 800, 256, 288},
	} {
		var b bezel
		fr := pageFrame{c.top, c.bh}
		got, tap := b.take(pt{Action: dn, X: 17, Y: c.top}, fr)
		if want := []pt{{Action: dn, X: 17, Y: 0}}; !reflect.DeepEqual(got, want) || tap {
			t.Errorf("%dx%d: a finger on the band's first row: %v", c.w, c.h, got)
		}
		got, _ = b.take(pt{Action: mv, X: 20, Y: c.top + c.bh - 1}, fr)
		if want := []pt{{Action: mv, X: 20, Y: c.bh - 1}}; !reflect.DeepEqual(got, want) {
			t.Errorf("%dx%d: moved to the band's last row: %v", c.w, c.h, got)
		}
		// Off the page into the band below: it stays at the page's edge.
		got, _ = b.take(pt{Action: mv, X: 20, Y: c.h - 1}, fr)
		if want := []pt{{Action: mv, X: 20, Y: c.bh - 1}}; !reflect.DeepEqual(got, want) {
			t.Errorf("%dx%d: moved off the page: %v", c.w, c.h, got)
		}
		got, tap = b.take(pt{Action: up, X: 20, Y: c.h - 1}, fr)
		if want := []pt{{Action: up, X: 20, Y: c.bh - 1}}; !reflect.DeepEqual(got, want) || tap {
			t.Errorf("%dx%d: lifted off the page: %v, band tap %v", c.w, c.h, got, tap)
		}
	}
}

// The whole canvas (a tablet on its side, a tall page, or nothing said yet) passes touches as they come.
func TestTheWholeCanvasPassesTouchesThrough(t *testing.T) {
	for _, fr := range []pageFrame{{0, 0}, {0, 1280}} {
		var b bezel
		for _, in := range []pt{{Action: dn, X: 5, Y: 0}, {Action: mv, X: 6, Y: 1279}, {Action: up, X: 6, Y: 1279}} {
			got, tap := b.take(in, fr)
			if !reflect.DeepEqual(got, []pt{in}) || tap {
				t.Errorf("frame %+v: %+v came out as %v (band tap %v)", fr, in, got, tap)
			}
		}
	}
}

// The bands are the page's bezel: a tap that stays in one is reported as a band tap and nothing else;
// a finger that comes down in one and moves onto the page came down at the page's edge on that side.
func TestTheBandsAreABezel(t *testing.T) {
	fr := pageFrame{390, 500}
	var b bezel
	// A tap in the band above, wandering a little inside it.
	for _, in := range []pt{{Action: dn, X: 400, Y: 100}, {Action: mv, X: 404, Y: 110}} {
		if got, tap := b.take(in, fr); len(got) != 0 || tap {
			t.Fatalf("a finger in the band reported %v (band tap %v)", got, tap)
		}
	}
	if got, tap := b.take(pt{Action: up, X: 404, Y: 110}, fr); len(got) != 0 || !tap {
		t.Fatalf("a tap in the band: reported %v, band tap %v", got, tap)
	}

	// Down from the band above onto the page: down at the top edge, then where it is.
	b.take(pt{Action: dn, X: 400, Y: 300}, fr)
	got, _ := b.take(pt{Action: mv, X: 402, Y: 420}, fr)
	if want := []pt{{Action: dn, X: 402, Y: 0}, {Action: mv, X: 402, Y: 30}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("a finger moving onto the page from above: %v, want %v", got, want)
	}
	got, tap := b.take(pt{Action: up, X: 402, Y: 600}, fr)
	if want := []pt{{Action: up, X: 402, Y: 210}}; !reflect.DeepEqual(got, want) || tap {
		t.Fatalf("its lift: %v (band tap %v)", got, tap)
	}

	// Up from the band below: down at the foot.
	b.take(pt{Action: dn, X: 100, Y: 1200}, fr)
	got, _ = b.take(pt{Action: mv, X: 100, Y: 880}, fr)
	if want := []pt{{Action: dn, X: 100, Y: 499}, {Action: mv, X: 100, Y: 490}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("a finger moving onto the page from below: %v, want %v", got, want)
	}
	b.take(pt{Action: up, X: 100, Y: 880}, fr)

	// Two fingers, one on the page and one in a band: only the page's is reported, each by its pointer.
	if got, _ := b.take(pt{Action: dn, Pointer: 0, X: 10, Y: 500}, fr); len(got) != 1 || got[0].Y != 110 {
		t.Fatalf("first finger: %v", got)
	}
	if got, _ := b.take(pt{Action: dn, Pointer: 1, X: 10, Y: 50}, fr); len(got) != 0 {
		t.Fatalf("a second finger in the band was reported: %v", got)
	}
	if got, tap := b.take(pt{Action: up, Pointer: 1, X: 10, Y: 50}, fr); len(got) != 0 || !tap {
		t.Fatalf("the second finger's lift: %v, band tap %v", got, tap)
	}
	if got, _ := b.take(pt{Action: up, Pointer: 0, X: 10, Y: 500}, fr); len(got) != 1 || got[0].Action != up {
		t.Fatalf("the first finger's lift: %v", got)
	}
}

// A page that changes shape under a finger does not move the touch: the frame is the one the first
// finger came down on until the last is up.
func TestAFingerKeepsTheFrameItCameDownOn(t *testing.T) {
	band, tall := pageFrame{390, 500}, pageFrame{0, 1280}
	var b bezel
	b.take(pt{Action: dn, X: 300, Y: 600}, band)
	// The streamed dashboard comes up tall under the finger.
	got, _ := b.take(pt{Action: mv, X: 300, Y: 640}, tall)
	if want := []pt{{Action: mv, X: 300, Y: 250}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("a move after the page changed: %v, want %v", got, want)
	}
	// A second finger while the first is down is on the same frame.
	got, _ = b.take(pt{Action: dn, Pointer: 1, X: 50, Y: 400}, tall)
	if want := []pt{{Action: dn, Pointer: 1, X: 50, Y: 10}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("a second finger after the page changed: %v, want %v", got, want)
	}
	b.take(pt{Action: up, Pointer: 1, X: 50, Y: 400}, tall)
	b.take(pt{Action: up, X: 300, Y: 640}, tall)
	// All up: the next finger is on the new frame.
	got, _ = b.take(pt{Action: dn, X: 300, Y: 100}, tall)
	if want := []pt{{Action: dn, X: 300, Y: 100}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("the next finger: %v, want %v", got, want)
	}
}

// From the app to the gestures: on a tablet stood on end, a finger pulled down out of the band above
// is a swipe down from the page's top edge (the settings), a tap on the band's page lands where it is
// drawn, and a tap in a band is a band tap and no gesture.
func TestThePortraitBandFromTheAppToTheGestures(t *testing.T) {
	app := panelfake.Start(t, 800, 1280)
	defer func(w, h, tm, n int) { Width, Height, tapMove, notch = w, h, tm, n }(Width, Height, tapMove, notch)
	s := &Screen{}
	ctx, cancel := context.WithCancel(context.Background())
	if err := s.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if Width != 800 || Height != 1280 {
		t.Fatalf("the touchscreen's frame is %dx%d, want the canvas's 800x1280", Width, Height)
	}
	SetFrame(390, 500)
	defer SetFrame(0, 0)

	var mu sync.Mutex
	var got []Gesture
	bandTaps := 0
	s.Gestures.Listen(func(g Gesture) { mu.Lock(); got = append(got, g); mu.Unlock() })
	stop := BandTap.Listen(func(struct{}) { mu.Lock(); bandTaps++; mu.Unlock() })
	defer stop()
	done := make(chan struct{})
	go func() { defer close(done); _ = s.Run(ctx) }()
	defer func() { cancel(); <-done; _ = s.Close() }()

	send := func(action, x, y int) {
		t.Helper()
		if err := app.Touch(action, 0, x, y); err != nil {
			t.Fatal(err)
		}
	}
	wait := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			mu.Lock()
			is := ok()
			mu.Unlock()
			if is {
				return
			}
		}
		mu.Lock()
		defer mu.Unlock()
		t.Fatalf("%s: gestures %v, band taps %d", what, got, bandTaps)
	}

	// A tap in the band above.
	send(dn, 400, 120)
	send(up, 400, 120)
	wait("a tap in the band", func() bool { return bandTaps == 1 })
	mu.Lock()
	if len(got) != 0 {
		t.Fatalf("a tap in the band made gestures: %v", got)
	}
	mu.Unlock()

	// A tap on the page: canvas row 640 is the band's row 250.
	send(dn, 400, 640)
	send(up, 400, 640)
	wait("a tap on the page", func() bool {
		return len(got) == 1 && got[0] == Gesture{Kind: Tap, X: 400, Y: 250}
	})

	// A finger pulled down from the band above, well into the page.
	send(dn, 400, 200)
	for y := 240; y <= 700; y += 20 {
		send(mv, 400, y)
	}
	send(up, 400, 700)
	wait("a swipe down from the band above", func() bool {
		return len(got) >= 2 && got[1].Kind == SwipeDown && got[1].Y == 0
	})
	mu.Lock()
	for _, g := range got[1:] {
		if g.Kind != SwipeDown || g.Y != 0 || g.X != 400 {
			t.Errorf("the swipe from the band gave %v, want swipes down that started at 400,0", g)
		}
	}
	mu.Unlock()
}

// A tablet turned from its side onto its end: the app ends the connection, Run's read fails with an
// error (so the supervisor starts the touchscreen again), the start after it takes the new canvas, and
// a tap low on the tall page, below where the old canvas ended, lands where it is and is not held at
// the old canvas's last row.
func TestATurnRestartsTheTouchscreenAtTheNewSize(t *testing.T) {
	app := panelfake.Start(t, 1280, 800)
	defer func(w, h, tm, n int) { Width, Height, tapMove, notch = w, h, tm, n }(Width, Height, tapMove, notch)
	defer SetFrame(0, 0)
	s := &Screen{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := s.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if Width != 1280 || Height != 800 {
		t.Fatalf("frame %dx%d, want 1280x800", Width, Height)
	}
	SetFrame(0, 800)
	var mu sync.Mutex
	var got []Gesture
	s.Gestures.Listen(func(g Gesture) { mu.Lock(); got = append(got, g); mu.Unlock() })
	ended := make(chan error, 1)
	go func() { ended <- s.Run(ctx) }()

	app.Turn(800, 1280)
	select {
	case err := <-ended:
		if err == nil {
			t.Fatal("Run ended without an error when the app ended the connection: the supervisor would not start it again")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not end when the app ended the connection")
	}
	if panelscreen.Current() != nil {
		t.Fatal("the ended connection was not dropped")
	}

	// The supervisor's restart: close, start, run.
	_ = s.Close()
	if err := s.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if Width != 800 || Height != 1280 {
		t.Fatalf("after the turn the frame is %dx%d, want 800x1280", Width, Height)
	}
	SetFrame(0, 1280) // a tall page
	go func() { ended <- s.Run(ctx) }()
	if err := app.Touch(dn, 0, 400, 1200); err != nil {
		t.Fatal(err)
	}
	if err := app.Touch(up, 0, 400, 1200); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		mu.Lock()
		n := len(got)
		mu.Unlock()
		if n > 0 {
			break
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 || got[0] != (Gesture{Kind: Tap, X: 400, Y: 1200}) {
		t.Fatalf("a tap at 400,1200 on the tall page came as %v", got)
	}
}
