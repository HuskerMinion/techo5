package serve

import (
	"bytes"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// fakeCameraSink is a viewer with two cameras that records what was asked of it, and refuses as the
// device does where nobody asked and no view is up.
type fakeCameraSink struct {
	mu     sync.Mutex
	up     string
	opened []time.Duration
	closed int
	still  []byte
}

func (f *fakeCameraSink) CameraList(string) []addonapi.CameraInfo {
	return []addonapi.CameraInfo{{ID: "cam-a", Name: "Front door"}, {ID: "cam-b", Name: "Garden"}}
}

func (f *fakeCameraSink) CameraOpen(_, camera string, d time.Duration, askedAt time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.up == "" && askedAt.IsZero() {
		return addonapi.Errorf(addonapi.CodeBusy, "nobody asked")
	}
	f.up, f.opened = camera, append(f.opened, d)
	return nil
}

func (f *fakeCameraSink) CameraStill(string) (addonapi.CameraStill, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return addonapi.CameraStill{Camera: f.up, Width: 4, Height: 2, JPEG: f.still}, nil
}

func (f *fakeCameraSink) CameraClose(string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.up, f.closed = "", f.closed+1
}

func (f *fakeCameraSink) closes() int { f.mu.Lock(); defer f.mu.Unlock(); return f.closed }

// Without camera.view every op is denied, and without a viewer (a Dot) every one is unavailable.
func TestCameraNeedsCapabilityAndViewer(t *testing.T) {
	for _, c := range []struct {
		caps []string
		sink Camera
		want string
	}{
		{[]string{addonapi.CapScreen}, &fakeCameraSink{}, addonapi.CodeDenied},
		{[]string{addonapi.CapCameraView}, nil, addonapi.CodeUnavailable},
	} {
		r := newRig(t, func(dir string) Grant { g := everything(dir); g.Caps = c.caps; return g })
		if c.sink != nil {
			r.s.SetCamera(c.sink)
		}
		cl := r.dial()
		_, list := cl.CameraList(ctx(t))
		_, still := cl.CameraStill(ctx(t))
		for op, err := range map[string]error{"list": list, "open": cl.CameraOpen(ctx(t), "cam-a", 0), "still": still, "close": cl.CameraClose(ctx(t))} {
			if code(err) != c.want {
				t.Errorf("camera.%s with %v: %v, want %s", op, c.caps, err, c.want)
			}
		}
	}
}

// A view goes up only in answer to a person, once for each time one asks: a view somebody closes is not
// brought back. Switching while it is up needs nobody. With no seconds it has no limit.
func TestCameraOpenIsInAnswerToAPerson(t *testing.T) {
	r := newRig(t, everything)
	sink := &fakeCameraSink{}
	r.s.SetCamera(sink)
	r.freeze()
	c := r.dial()
	if err := c.CameraOpen(ctx(t), "cam-a", 0); code(err) != addonapi.CodeBusy {
		t.Fatalf("with nobody asking: %v", err)
	}
	r.s.Asked("meals")
	if err := c.CameraOpen(ctx(t), "cam-a", 0); err != nil {
		t.Fatalf("after a tap: %v", err)
	}
	if err := c.CameraOpen(ctx(t), "cam-b", 90*time.Second); err != nil {
		t.Fatalf("switching the add-on's own view: %v", err)
	}
	sink.CameraClose("meals") // somebody taps it closed, still within the window of their first tap
	if err := c.CameraOpen(ctx(t), "cam-a", 0); code(err) != addonapi.CodeBusy {
		t.Fatalf("a view just closed was brought back: %v", err)
	}
	if !slices.Equal(sink.opened, []time.Duration{0, 90 * time.Second}) {
		t.Errorf("opened for %v", sink.opened)
	}
	r.advance(time.Minute)
	r.s.assistantAsked("meals")
	r.advance(addonapi.ScreenOpenWindow + time.Second)
	if err := c.CameraOpen(ctx(t), "cam-a", 0); code(err) != addonapi.CodeBusy {
		t.Errorf("long after the assistant called a command: %v", err)
	}
	r.s.assistantAsked("meals")
	if err := c.CameraOpen(ctx(t), "cam-a", 0); err != nil {
		t.Errorf("after the assistant called a command: %v", err)
	}
	for _, s := range []time.Duration{time.Second, 25 * time.Hour} {
		if err := c.CameraOpen(ctx(t), "cam-a", s); code(err) != addonapi.CodeBadRequest {
			t.Errorf("for %v: %v", s, err)
		}
	}
}

// A still larger than any other message reaches the add-on whole, one a second.
func TestCameraStill(t *testing.T) {
	r := newRig(t, everything)
	sink := &fakeCameraSink{up: "cam-a", still: bytes.Repeat([]byte{0xa5}, addonapi.MaxImage)}
	r.s.SetCamera(sink)
	r.freeze()
	c := r.dial()
	s, err := c.CameraStill(ctx(t))
	if err != nil || s.Camera != "cam-a" || !bytes.Equal(s.JPEG, sink.still) {
		t.Fatalf("a still of %d bytes of %q: %v", len(s.JPEG), s.Camera, err)
	}
	if _, err := c.CameraStill(ctx(t)); code(err) != addonapi.CodeRateLimited {
		t.Errorf("a second in the same second: %v", err)
	}
	r.advance(time.Second)
	if _, err := c.CameraStill(ctx(t)); err != nil {
		t.Errorf("a second later: %v", err)
	}
}

// Nothing goes up, and no still is taken, while an add-on holds the screen: the view could not be seen.
func TestCameraNotWhileTheScreenIsHeld(t *testing.T) {
	r := newRig(t, everything)
	sink := &fakeCameraSink{up: "cam-a"}
	r.s.SetCamera(sink)
	c := r.dial()
	r.s.mu.Lock()
	r.s.addons["meals"].screen.held, r.s.addons["meals"].screen.page = true, &Scene{}
	r.s.mu.Unlock()
	if err := c.CameraOpen(ctx(t), "cam-b", 0); code(err) != addonapi.CodeBusy {
		t.Errorf("open: %v", err)
	}
	if _, err := c.CameraStill(ctx(t)); code(err) != addonapi.CodeBusy {
		t.Errorf("still: %v", err)
	}
}

// The view goes with the add-on's last connection, and camera.state reaches the add-on.
func TestCameraGoesWithTheAddon(t *testing.T) {
	r := newRig(t, everything)
	sink := &fakeCameraSink{up: "cam-a"}
	r.s.SetCamera(sink)
	c := r.dial()
	r.s.CameraChanged("meals", addonapi.CameraState{Camera: "cam-a", Why: addonapi.CameraWhyClosed})
	select {
	case ev := <-c.Events():
		var st addonapi.CameraState
		if err := ev.Decode(&st); err != nil || ev.Event != addonapi.EventCameraState || st.Open || st.Why != addonapi.CameraWhyClosed {
			t.Errorf("%s: %+v, %v", ev.Event, st, err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no camera.state")
	}
	c.Close()
	for end := time.Now().Add(5 * time.Second); sink.closes() == 0; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the view stayed up after the add-on's last connection")
		}
	}
}

// openingSink is a viewer that lets the test act while a view is going up.
type openingSink struct {
	fakeCameraSink
	during func()
	err    error
}

func (f *openingSink) CameraOpen(id, camera string, d time.Duration, askedAt time.Time) error {
	if f.during != nil {
		f.during()
	}
	if f.err != nil {
		return f.err
	}
	return f.fakeCameraSink.CameraOpen(id, camera, d, askedAt)
}

// What allowed a view is used up as it is asked for: a voice turn ending while the view goes up does not
// make it last, and a second open meanwhile has nobody asking. A view that did not go up uses up nothing.
func TestCameraAskIsUsedUpFirst(t *testing.T) {
	r := newRig(t, everything)
	r.freeze()
	sink := &openingSink{err: addonapi.Errorf(addonapi.CodeUnavailable, "muted")}
	r.s.SetCamera(sink)
	c := r.dial()
	asked := func() bool {
		r.s.mu.Lock()
		defer r.s.mu.Unlock()
		return !r.s.addons["meals"].screen.cameraAskedAt.IsZero()
	}
	r.s.mu.Lock()
	r.s.addons["meals"].screen.cameraAsked(r.now(), true)
	r.s.mu.Unlock()
	if err := c.CameraOpen(ctx(t), "cam-a", 0); code(err) != addonapi.CodeUnavailable || !asked() {
		t.Fatalf("a view that did not go up: %v, still allowed %v", err, asked())
	}
	r.s.mu.Lock()
	held := r.s.addons["meals"].screen.cameraAskedInVoice
	r.s.mu.Unlock()
	if held {
		t.Error("given back as asked during a voice turn, with the turn over")
	}
	during := true
	sink.err, sink.during = nil, func() { r.s.finishVoiceAsks(); during = asked() }
	if err := c.CameraOpen(ctx(t), "cam-a", 0); err != nil {
		t.Fatal(err)
	}
	if during || asked() {
		t.Errorf("still allowed while it went up %v, after %v", during, asked())
	}
}

// A view somebody closed takes an ask made earlier in the same voice turn with it: the turn's end would
// make it count as newer than the closing. One the add-on closed itself does not.
func TestCameraClosedTakesTheTurnsAsk(t *testing.T) {
	r := newRig(t, everything)
	for why, kept := range map[string]bool{
		addonapi.CameraWhyClosed: false, addonapi.CameraWhyReplaced: false, addonapi.CameraWhyAddon: true, addonapi.CameraWhyTime: true,
	} {
		r.s.mu.Lock()
		r.s.addons["meals"].screen.cameraAsked(time.Now(), true)
		r.s.mu.Unlock()
		r.s.CameraChanged("meals", addonapi.CameraState{Camera: "cam-a", Why: why})
		r.s.mu.Lock()
		has := !r.s.addons["meals"].screen.cameraAskedAt.IsZero()
		r.s.mu.Unlock()
		if has != kept {
			t.Errorf("ended as %q: the turn's ask kept %v, want %v", why, has, kept)
		}
	}
}
