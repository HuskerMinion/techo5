package home

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
)

// waitingSound puts a view up and starts its sound, as ShowCamera does, and answers the calls the sound
// makes of Home Assistant.
func waitingSound(t *testing.T, fake *fakeOver) (f *Feature, gen uint64, asked chan struct{}) {
	t.Helper()
	prev := soundSources
	soundSources = func(string) []func(context.Context) (io.ReadCloser, error) { return nil }
	t.Cleanup(func() { soundSources = prev })
	asked = make(chan struct{}, 4)
	env := fake.env()
	env.call = func(string, string) error { asked <- struct{}{}; return nil }
	f = newFeature(t)
	f.mu.Lock()
	f.cam = CameraView{Entity: "camera.door", Until: time.Now().Add(time.Minute)}
	ctx := f.newCameraFetch()
	settled := f.camSettled
	gen = f.cam.gen
	f.mu.Unlock()
	t.Cleanup(func() { endView(f) })
	f.startCameraSound(ctx, "camera.door", settled, env)
	return f, gen, asked
}

func none(t *testing.T, asked chan struct{}, when string) {
	t.Helper()
	select {
	case <-asked:
		t.Fatalf("the sound was asked for %s", when)
	case <-time.After(50 * time.Millisecond):
	}
}

func comes(t *testing.T, asked chan struct{}, when string) {
	t.Helper()
	select {
	case <-asked:
	case <-time.After(5 * time.Second):
		t.Fatalf("the sound was never asked for %s", when)
	}
}

// A camera's sound starts once its picture has come (#1228), and nothing is asked of the
// media player before that, where an ask would catch somebody else's url. The view has its sound all
// along, to be silenced, and one silenced meanwhile starts silent.
func TestTheSoundWaitsForThePicture(t *testing.T) {
	fake := fakeOverFor(t)
	f, gen, asked := waitingSound(t, fake)
	if !f.CameraSoundOn() || !f.CameraSoundLive() {
		t.Fatal("the view has no sound while it waits")
	}
	none(t, asked, "before the picture")
	f.pictureSettled(gen + 1)
	none(t, asked, "at another view's picture")
	f.ToggleCameraSound()
	if f.CameraSoundLive() {
		t.Error("silenced, and the control still says it is heard")
	}
	if n, _, _ := fake.counts(); n != 0 {
		t.Errorf("%d asks while the sound waits, want none", n)
	}
	f.pictureSettled(gen)
	comes(t, asked, "after the picture")
	f.pictureSettled(gen) // every later one is nothing new
	now := soundToken(f)
	if n, _, _ := fake.counts(); n != 1 || fake.state(now) != media.OverMuted {
		t.Errorf("%d asks, the view's is %v; want one, silenced", n, fake.state(now))
	}
}

// A camera that brings no picture is heard all the same.
func TestTheSoundDoesNotWaitForever(t *testing.T) {
	prev := soundAfter
	soundAfter = 20 * time.Millisecond
	t.Cleanup(func() { soundAfter = prev })
	_, _, asked := waitingSound(t, fakeOverFor(t))
	comes(t, asked, "with no picture")
}

// A view closed while its sound waits starts none.
func TestAClosedViewsSoundIsNotStarted(t *testing.T) {
	fake := fakeOverFor(t)
	f, _, asked := waitingSound(t, fake)
	f.HideCamera()
	f.loops.Wait()
	none(t, asked, "after the view was closed")
	if f.CameraSoundOn() {
		t.Error("the view closed still has a sound")
	}
	if n, _, _ := fake.counts(); n != 0 {
		t.Errorf("%d asks for a sound never started, want none", n)
	}
}

// A view shown from snapshots has its sound at once: nothing of the camera's stream is waited for.
func TestSnapshotsHoldNoSoundBack(t *testing.T) {
	f, gen, asked := waitingSound(t, fakeOverFor(t))
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // no snapshot is fetched for it
	f.fetchFrames(ctx, "camera.door", gen, false)
	comes(t, asked, "with snapshots")
}

// The sound of a view that is over by the time it is started leaves the one up now alone, and so does one
// whose wait ends after the next view's began.
func TestAnOldViewsSoundLeavesTheNewOneAlone(t *testing.T) {
	fake := fakeOverFor(t)
	f, _, asked := waitingSound(t, fake)
	show := func(entity string) (context.Context, chan struct{}, uint64) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.cam = CameraView{Entity: entity, Until: time.Now().Add(time.Minute)}
		return f.newCameraFetch(), f.camSettled, f.cam.gen
	}
	env := fake.env()
	env.call = func(string, string) error { asked <- struct{}{}; return nil }
	late, lateSettled, _ := show("camera.late")
	ctx, settled, gen := show("camera.yard")
	f.startCameraSound(ctx, "camera.yard", settled, env)
	f.startCameraSound(late, "camera.late", lateSettled, env)
	none(t, asked, "before any picture")
	f.mu.Lock()
	sound := f.camSound
	f.mu.Unlock()
	if sound != "camera.yard" {
		t.Errorf("the view's sound is %q, want camera.yard's", sound)
	}
	f.pictureSettled(gen)
	comes(t, asked, "after the picture")
	none(t, asked, "a second time")
	if n, _, _ := fake.counts(); n != 1 {
		t.Errorf("%d asks, want one", n)
	}
}

// The same camera put up anew stops the sound of the view before, which nobody would watch any more.
func TestAFreshViewStopsTheSoundBefore(t *testing.T) {
	fake := fakeOverFor(t)
	f, gen, asked := waitingSound(t, fake)
	f.pictureSettled(gen)
	comes(t, asked, "after the picture")
	first := soundToken(f)
	f.mu.Lock()
	ctx := f.newCameraFetch()
	settled := f.camSettled
	f.mu.Unlock()
	f.startCameraSound(ctx, "camera.door", settled, fake.env())
	if !fake.wasStopped(first) {
		t.Error("the sound before goes on")
	}
}
