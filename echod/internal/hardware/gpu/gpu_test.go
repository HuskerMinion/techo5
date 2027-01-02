//go:build linux

package gpu_test

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/gpu"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/gpu/gputest"
)

func TestMain(m *testing.M) {
	gputest.Main()
	os.Exit(m.Run())
}

// pid is the helper process a log line came from.
func pid(t *testing.T, line string) int {
	t.Helper()
	n, err := strconv.Atoi(strings.Fields(line)[0])
	if err != nil {
		t.Fatalf("log line %q", line)
	}
	return n
}

func noRetryWait(t *testing.T) {
	old := gpu.RetryAfter
	gpu.RetryAfter = 0
	t.Cleanup(func() { gpu.RetryAfter = old })
}

// The helper's own refusal is an answer: it keeps running, and the next request goes to it.
func TestRefusalKeepsTheHelper(t *testing.T) {
	log := gputest.Use(t, gputest.Config{Panel: "4x8", Refuse: syscall.EIO})
	d, _, err := gpu.OpenDisplay(8, 4, true)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	for range 2 {
		err := d.Present(nil)
		var st *gpu.StatusError
		if !errors.As(err, &st) || !errors.Is(err, syscall.EIO) {
			t.Fatalf("present: %v, want the helper's EIO", err)
		}
	}
	if n := len(log.Ops("hello")); n != 1 {
		t.Errorf("%d helpers started, want 1", n)
	}
}

// A helper that dies between calls is dropped: the next call reports the transport, not a status; the
// calls after it say there is no helper, and Open starts a new one.
func TestDeadHelperIsDropped(t *testing.T) {
	noRetryWait(t)
	log := gputest.Use(t, gputest.Config{Panel: "4x8", DieAt: 2})
	d, _, err := gpu.OpenDisplay(8, 4, true)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := d.Present(nil); err != nil {
		t.Fatal(err)
	}
	err = d.Present(nil)
	var st *gpu.StatusError
	if err == nil || errors.As(err, &st) {
		t.Fatalf("present on a dead helper: %v, want a transport error", err)
	}
	if err := d.Present(nil); !errors.Is(err, gpu.ErrNoHelper) {
		t.Fatalf("present after the helper was dropped: %v, want ErrNoHelper", err)
	}
	if err := d.Open(); err != nil {
		t.Fatal(err)
	}
	if err := d.Present(nil); err != nil {
		t.Fatalf("present after a restart: %v", err)
	}
	hellos := log.Ops("hello")
	if len(hellos) != 2 || pid(t, hellos[0]) == pid(t, hellos[1]) {
		t.Errorf("helpers: %q, want two", hellos)
	}
	if opens := log.Ops("open"); len(opens) != 2 || !strings.Contains(opens[1], "fd=true") {
		t.Errorf("opens: %q, want the canvas given to the new helper too", opens)
	}
}

// Release stops the helper, which gives the panel back to the kernel; Open takes it again with the
// same canvas.
func TestReleaseStopsTheHelper(t *testing.T) {
	noRetryWait(t)
	log := gputest.Use(t, gputest.Config{Panel: "4x8"})
	d, canvas, err := gpu.OpenDisplay(8, 4, true)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	first := pid(t, log.Ops("hello")[0])
	d.Release(errors.New("test"))
	if !gputest.Gone(first) {
		t.Fatalf("helper %d still running after Release", first)
	}
	canvas.Pix[0] = 77
	if err := d.Open(); err != nil {
		t.Fatal(err)
	}
	if err := d.Present(nil); err != nil {
		t.Fatal(err)
	}
	p := log.Ops("present")
	if len(p) != 1 || !strings.Contains(p[0], "first=77,") || pid(t, p[0]) == first {
		t.Errorf("presents: %q, want the same canvas on a new helper", p)
	}
}

// logged gives the test the log as text, for what a stop of the helper leaves in it.
func logged(t *testing.T) *bytes.Buffer {
	t.Helper()
	var out bytes.Buffer
	was := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, nil)))
	t.Cleanup(func() { slog.SetDefault(was) })
	return &out
}

// A helper let go on purpose (the screen closing as the daemon stops) is stopped like any other, and is
// no warning: the log says it was stopped and why, and nothing of a helper dropped.
func TestAHelperLetGoOnPurposeIsNoWarning(t *testing.T) {
	noRetryWait(t)
	log := gputest.Use(t, gputest.Config{Panel: "4x8"})
	d, _, err := gpu.OpenDisplay(8, 4, true)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	out := logged(t)
	first := pid(t, log.Ops("hello")[0])
	d.Release(gpu.OnPurpose("screen: closed"))
	if !gputest.Gone(first) {
		t.Fatalf("helper %d still running after Release", first)
	}
	if got := out.String(); strings.Contains(got, "level=WARN") || strings.Contains(got, "dropped") ||
		!strings.Contains(got, `msg="gpu: helper stopped" why="screen: closed"`) {
		t.Errorf("log after a release on purpose:\n%s", got)
	}
	// Wrapped by a caller, it is still on purpose.
	if err := d.Open(); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	d.Release(fmt.Errorf("closing: %w", gpu.OnPurpose("gpu: display closed")))
	if got := out.String(); strings.Contains(got, "level=WARN") {
		t.Errorf("log after a wrapped release on purpose:\n%s", got)
	}
	// A display closed for good says so the same way.
	if err := d.Open(); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	d.Close()
	if got := out.String(); strings.Contains(got, "level=WARN") || !strings.Contains(got, `why="gpu: display closed"`) {
		t.Errorf("log after Close:\n%s", got)
	}
}

// A helper that failed is still a warning, with what failed: a call that found it dead, and a release
// for a reason that is an error.
func TestAHelperThatFailedIsStillAWarning(t *testing.T) {
	noRetryWait(t)
	gputest.Use(t, gputest.Config{Panel: "4x8", DieAt: 2})
	d, _, err := gpu.OpenDisplay(8, 4, true)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	out := logged(t)
	if err := d.Present(nil); err != nil {
		t.Fatal(err)
	}
	if err := d.Present(nil); err == nil {
		t.Fatal("present on a dead helper worked")
	}
	if got := out.String(); !strings.Contains(got, `level=WARN msg="gpu: helper dropped, back to the cores"`) {
		t.Errorf("log after the helper died:\n%s", got)
	}
	if err := d.Open(); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	d.Release(errors.New("a present failed"))
	if got := out.String(); !strings.Contains(got, `level=WARN msg="gpu: helper dropped, back to the cores" err="a present failed"`) {
		t.Errorf("log after a release for a failure:\n%s", got)
	}
}

// A picture of the canvas's size other than the canvas goes through the staging buffer: the helper is
// given it as its canvas, and back to the canvas after.
func TestPresentStaging(t *testing.T) {
	log := gputest.Use(t, gputest.Config{Panel: "4x8"})
	d, canvas, err := gpu.OpenDisplay(8, 4, true)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	canvas.Pix[0] = 10
	st, err := d.Staging()
	if err != nil {
		t.Fatal(err)
	}
	st.Pix[0] = 200
	if err := d.Present(st); err != nil {
		t.Fatal(err)
	}
	other := image.NewRGBA(canvas.Rect)
	other.Pix[0] = 150
	if err := d.Present(other); err != nil {
		t.Fatal(err)
	}
	if err := d.Present(canvas); err != nil {
		t.Fatal(err)
	}
	p := log.Ops("present")
	want := []string{"first=200,", "first=150,", "first=10,"}
	for i, w := range want {
		if i >= len(p) || !strings.Contains(p[i], w) {
			t.Fatalf("presents: %q, want %v", p, want)
		}
	}
	if err := d.Present(image.NewRGBA(image.Rect(0, 0, 3, 3))); err == nil {
		t.Error("a picture of another size was taken")
	}
}

// A frame says its byte order, so the GPU draws a frame made for the framebuffer as it is.
func TestFrameLayout(t *testing.T) {
	log := gputest.Use(t, gputest.Config{Panel: "4x8"})
	d, _, err := gpu.OpenDisplay(8, 4, true)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := d.PresentFrame(make([]byte, 4*8*4), 4, 8, gpu.FrameBGRA, image.Rectangle{}); err != nil {
		t.Fatal(err)
	}
	if f := log.Ops("frame"); len(f) != 1 || !strings.Contains(f[0], "layout=1") {
		t.Errorf("frames: %q, want layout 1", f)
	}
	if err := d.PresentFrame(make([]byte, 10), 4, 8, gpu.FrameBGRA, image.Rectangle{}); err == nil {
		t.Error("a short frame was taken")
	}
}

// A lift the old helper drew with is not given to the next one: the screen puts its lift back to none
// when it falls back, and a gain sent again would draw the panel too bright at the backlight asked.
func TestReleaseForgetsTheLift(t *testing.T) {
	noRetryWait(t)
	log := gputest.Use(t, gputest.Config{Panel: "4x8"})
	d, _, err := gpu.OpenDisplay(8, 4, true)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := d.SetLift(1.3, false); err != nil {
		t.Fatal(err)
	}
	d.Release(errors.New("test"))
	if err := d.Open(); err != nil {
		t.Fatal(err)
	}
	if l := log.Ops("lift"); len(l) != 1 {
		t.Errorf("lifts %q: the old gain was given to the new helper", l)
	}
}

// Only Open starts a helper: with none running, a lift, a present or a frame says so at once, so a
// caller holding its own lock (the lift's) never waits for a helper to start and compile its shaders.
func TestOnlyOpenStartsTheHelper(t *testing.T) {
	noRetryWait(t)
	log := gputest.Use(t, gputest.Config{Panel: "4x8"})
	d, _, err := gpu.OpenDisplay(8, 4, true)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	d.Release(errors.New("test"))
	if err := d.SetLift(1.2, true); !errors.Is(err, gpu.ErrNoHelper) {
		t.Errorf("lift with no helper: %v", err)
	}
	if err := d.Present(nil); !errors.Is(err, gpu.ErrNoHelper) {
		t.Errorf("present with no helper: %v", err)
	}
	if err := d.PresentFrame(make([]byte, 4*8*4), 4, 8, gpu.FrameRGBA, image.Rectangle{}); !errors.Is(err, gpu.ErrNoHelper) {
		t.Errorf("frame with no helper: %v", err)
	}
	if _, err := d.SetColor(gpu.Color{}); !errors.Is(err, gpu.ErrNoHelper) {
		t.Errorf("color with no helper: %v", err)
	}
	if n := len(log.Ops("hello")); n != 1 {
		t.Fatalf("%d helpers started, want only the first", n)
	}
	if err := d.Open(); err != nil {
		t.Fatal(err)
	}
	if err := d.Present(nil); err != nil {
		t.Fatal(err)
	}
	if n := len(log.Ops("hello")); n != 2 {
		t.Errorf("%d helpers started, want Open's second", n)
	}
}

// The staging picture made while the helper is being given the display: under -race, the two touch
// the staging buffer under the one lock.
func TestStagingWhileOpening(t *testing.T) {
	gputest.Use(t, gputest.Config{Panel: "4x8"})
	d, _, err := gpu.OpenDisplay(8, 4, true)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	done := make(chan error)
	go func() {
		_, err := d.Staging()
		done <- err
	}()
	for range 20 {
		if err := d.Open(); err != nil {
			t.Fatal(err)
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// The screen releasing the display while the lift's ramp is inside SetLift, past the helper's reply:
// the lift goes back to none with the helper, so the gain the ramp asked of the old helper must not
// outlive it, and the next helper is given none.
func TestReleaseDuringALift(t *testing.T) {
	noRetryWait(t)
	log := gputest.Use(t, gputest.Config{Panel: "4x8"})
	d, _, err := gpu.OpenDisplay(8, 4, true)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	gpu.SetAfterLiftCall(func() {
		done := make(chan struct{})
		go func() { // the screen's goroutine
			d.Release(errors.New("a present failed"))
			close(done)
		}()
		<-done
	})
	defer gpu.SetAfterLiftCall(nil)
	_ = d.SetLift(1.3, false)
	gpu.SetAfterLiftCall(nil)
	if err := d.Open(); err != nil {
		t.Fatal(err)
	}
	if l := log.Ops("lift"); len(l) != 1 {
		t.Errorf("lifts %q: the new helper was given the gain asked of the old one", l)
	}
}

// The same, as it happens: the ramp's lifts against the screen's Release and Open on another
// goroutine, for -race.
func TestLiftWhileReleasing(t *testing.T) {
	noRetryWait(t)
	gputest.Use(t, gputest.Config{Panel: "4x8"})
	d, _, err := gpu.OpenDisplay(8, 4, true)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	stop := make(chan struct{})
	ramp := make(chan struct{})
	go func() {
		defer close(ramp)
		for {
			select {
			case <-stop:
				return
			default:
				_ = d.SetLift(1.3, false)
			}
		}
	}()
	for range 10 {
		d.Release(errors.New("test"))
		_ = d.Open()
	}
	close(stop)
	<-ramp
}

// An MM21 frame goes to the helper with its geometry packed as the helper reads it, the buffer once.
func TestPresentMM21(t *testing.T) {
	noRetryWait(t)
	log := gputest.Use(t, gputest.Config{Panel: "4x8"})
	d, _, err := gpu.OpenDisplay(8, 4, true)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	f := gpu.MM21{BufW: 32, BufH: 32, Crop: image.Rect(2, 3, 30, 29), Dst: image.Rect(0, 1, 8, 4), BT709: true}
	frame := make([]byte, 32*32*3/2)
	over := image.Rect(1, 1, 3, 2)
	if err := d.PresentMM21(frame, f, over); err != nil {
		t.Fatal(err)
	}
	f.FullRange, f.Nearest = true, true
	if err := d.PresentMM21(frame, f, image.Rectangle{}); err != nil {
		t.Fatal(err)
	}
	got := log.Ops("mm21")
	want := []string{
		"mm21 buf=32x32 crop=2,3 28x26 dst=0,1-8,4 over=1,1-3,2 flags=100 fds=1",
		"mm21 buf=32x32 crop=2,3 28x26 dst=0,1-8,4 over=0,0-0,0 flags=111 fds=0",
	}
	if len(got) != len(want) {
		t.Fatalf("mm21 ops %q", got)
	}
	for i := range want {
		if !strings.HasSuffix(got[i], want[i]) {
			t.Errorf("mm21 op %d: %q, want %q", i, got[i], want[i])
		}
	}
}

func TestPresentMM21Refused(t *testing.T) {
	noRetryWait(t)
	gputest.Use(t, gputest.Config{Panel: "4x8"})
	d, _, err := gpu.OpenDisplay(8, 4, true)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	good := gpu.MM21{BufW: 32, BufH: 32, Crop: image.Rect(0, 0, 32, 30), Dst: image.Rect(0, 0, 8, 4)}
	frame := make([]byte, 32*32*3/2)
	for name, c := range map[string]struct {
		f     gpu.MM21
		frame []byte
	}{
		"short frame":   {good, frame[:100]},
		"width not 16":  {gpu.MM21{BufW: 30, BufH: 32, Crop: image.Rect(0, 0, 30, 30), Dst: good.Dst}, frame},
		"height not 32": {gpu.MM21{BufW: 32, BufH: 40, Crop: image.Rect(0, 0, 32, 30), Dst: good.Dst}, frame},
		"crop outside":  {gpu.MM21{BufW: 32, BufH: 32, Crop: image.Rect(0, 0, 33, 30), Dst: good.Dst}, frame},
		"empty crop":    {gpu.MM21{BufW: 32, BufH: 32, Dst: good.Dst}, frame},
		"dst outside":   {gpu.MM21{BufW: 32, BufH: 32, Crop: good.Crop, Dst: image.Rect(0, 0, 9, 4)}, frame},
		"empty dst":     {gpu.MM21{BufW: 32, BufH: 32, Crop: good.Crop}, frame},
	} {
		if err := d.PresentMM21(c.frame, c.f, image.Rectangle{}); err == nil {
			t.Errorf("%s: taken", name)
		}
	}
}

// With no helper running a frame says so at once, as the others do.
func TestPresentMM21NoHelper(t *testing.T) {
	noRetryWait(t)
	gputest.Use(t, gputest.Config{Panel: "4x8"})
	d, _, err := gpu.OpenDisplay(8, 4, true)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	d.Release(errors.New("test"))
	f := gpu.MM21{BufW: 32, BufH: 32, Crop: image.Rect(0, 0, 32, 30), Dst: image.Rect(0, 0, 8, 4)}
	if err := d.PresentMM21(make([]byte, 32*32*3/2), f, image.Rectangle{}); err == nil {
		t.Error("a frame with no helper was taken")
	}
}

func TestMM21Check(t *testing.T) {
	noRetryWait(t)
	log := gputest.Use(t, gputest.Config{Panel: "4x8"})
	f := gpu.MM21{BufW: 32, BufH: 32, Crop: image.Rect(1, 2, 21, 12), BT709: true, FullRange: true, Nearest: true}
	frame := make([]byte, 32*32*3/2)
	out, err := gpu.MM21Check(frame, f)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 20*10*4 || out[0] != 0xAB || out[len(out)-1] != 0xAB {
		t.Errorf("read-back %d bytes, first %#x", len(out), out[0])
	}
	if _, err := gpu.MM21Check(frame, f); err != nil {
		t.Fatal(err)
	}
	got := log.Ops("mm21check")
	if len(got) != 2 || !strings.HasSuffix(got[0], "mm21check buf=32x32 crop=20x10 flags=3 fds=2") ||
		!strings.HasSuffix(got[1], "fds=0") {
		t.Errorf("mm21check ops %q", got)
	}
	if _, err := gpu.MM21Check(frame[:10], f); err == nil {
		t.Error("a short frame was taken")
	}
}

// A linear NV12 frame takes its own ops, with the same arguments and a buffer of any even size.
func TestPresentAndCheckNV12(t *testing.T) {
	noRetryWait(t)
	log := gputest.Use(t, gputest.Config{Panel: "4x8"})
	d, _, err := gpu.OpenDisplay(8, 4, true)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	f := gpu.MM21{BufW: 30, BufH: 20, Crop: image.Rect(0, 0, 30, 20), Dst: image.Rect(0, 0, 8, 4), Linear: true, Nearest: true}
	frame := make([]byte, 30*20*3/2)
	if err := d.PresentMM21(frame, f, image.Rectangle{}); err != nil {
		t.Fatal(err)
	}
	if got := log.Ops("nv12"); len(got) != 1 || !strings.HasSuffix(got[0], "nv12 buf=30x20 crop=0,0 30x20 dst=0,0-8,4 over=0,0-0,0 flags=001 fds=1") {
		t.Errorf("nv12 ops %q", got)
	}
	out, err := gpu.MM21Check(frame, f)
	if err != nil || len(out) != 30*20*4 {
		t.Fatalf("check: %d bytes, %v", len(out), err)
	}
	if got := log.Ops("nv12check"); len(got) != 1 {
		t.Errorf("nv12check ops %q", got)
	}
	f.BufW = 31
	if err := d.PresentMM21(frame, f, image.Rectangle{}); err == nil {
		t.Error("an odd NV12 width was taken")
	}
}

func TestShouldHalve(t *testing.T) {
	hd := image.Rect(0, 0, 1920, 1080)
	for _, c := range []struct {
		dst  image.Rectangle
		want bool
	}{
		{image.Rect(0, 0, 960, 540), true},
		{image.Rect(0, 0, 853, 480), true},
		{image.Rect(0, 0, 961, 480), false},
		{image.Rect(0, 0, 800, 541), false},
		{image.Rectangle{}, false},
	} {
		if got := gpu.ShouldHalve(hd, c.dst); got != c.want {
			t.Errorf("dst %v: %v, want %v", c.dst, got, c.want)
		}
	}
	if gpu.ShouldHalve(image.Rect(0, 0, 2, 2), image.Rect(0, 0, 1, 1)) || gpu.ShouldHalve(image.Rect(0, 0, 1366, 770), image.Rect(0, 0, 683, 385)) ||
		!gpu.ShouldHalve(image.Rect(0, 0, 1366, 770), image.Rect(0, 0, 682, 384)) {
		t.Error("half rounding: a halved frame would be scaled up")
	}
	if gpu.ShouldHalve(image.Rect(0, 0, 1280, 720), image.Rect(0, 0, 960, 480)) {
		t.Error("720p halved for a 960 wide destination")
	}
	if w, h := gpu.HalfSize(1920, 1080); w != 960 || h != 540 {
		t.Errorf("half of 1080p: %dx%d", w, h)
	}
	if w, h := gpu.HalfSize(1366, 770); w != 682 || h != 384 {
		t.Errorf("half of 1366x770: %dx%d", w, h)
	}
}

// A check has its own buffers on both sides: present, check, present is each asked as the helper's own slots
// need: the frame goes to the helper once for the present and once, with the out buffer, for the check, and the
// second present sends none, the helper still having its own.
func TestPresentCheckPresentSequence(t *testing.T) {
	noRetryWait(t)
	log := gputest.Use(t, gputest.Config{Panel: "4x8"})
	d, _, err := gpu.OpenDisplay(8, 4, true)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	big := gpu.MM21{BufW: 64, BufH: 64, Crop: image.Rect(0, 0, 64, 64), Dst: image.Rect(0, 0, 8, 4)}
	small := gpu.MM21{BufW: 32, BufH: 32, Crop: image.Rect(0, 0, 32, 32)}
	if err := d.PresentMM21(make([]byte, 64*64*3/2), big, image.Rectangle{}); err != nil {
		t.Fatal(err)
	}
	if _, err := gpu.MM21Check(make([]byte, 32*32*3/2), small); err != nil {
		t.Fatal(err)
	}
	if err := d.PresentMM21(make([]byte, 64*64*3/2), big, image.Rectangle{}); err != nil {
		t.Fatal(err)
	}
	p, c := log.Ops("mm21"), log.Ops("mm21check")
	if len(p) != 2 || !strings.HasSuffix(p[0], "fds=1") || !strings.HasSuffix(p[1], "fds=0") {
		t.Errorf("presents %q", p)
	}
	if len(c) != 1 || !strings.HasSuffix(c[0], "fds=2") {
		t.Errorf("checks %q", c)
	}
}

// A rotated panel turned over asks the helper for rotation 3, a quarter turn and half a turn more; a
// panel that is not rotated ignores being turned over.
func TestTurnedOverRotation(t *testing.T) {
	for _, c := range []struct {
		rotated, turned bool
		want            string
	}{
		{false, false, "rot=0"},
		{true, false, "rot=1"},
		{true, true, "rot=3"},
		{false, true, "rot=0"},
	} {
		log := gputest.Use(t, gputest.Config{Panel: "4x8"})
		d, _, err := gpu.NewDisplay(8, 4, c.rotated)
		if err != nil {
			t.Fatal(err)
		}
		d.SetTurnedOver(c.turned)
		if err := d.Open(); err != nil {
			t.Fatal(err)
		}
		opens := log.Ops("open")
		d.Close()
		if len(opens) != 1 || !strings.HasSuffix(opens[0], c.want) {
			t.Errorf("rotated=%v turned=%v: opens %q, want %s", c.rotated, c.turned, opens, c.want)
		}
	}
}
