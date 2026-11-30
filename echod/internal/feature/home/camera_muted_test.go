package home

import (
	"sync"
	"testing"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// The sound argument reads "muted" as a word of its own, in any case and with spaces around, and
// everything else exactly as ParseOnOff does, the device's own setting answering what it does not know.
func TestParseCameraSound(t *testing.T) {
	cases := []struct {
		arg     string
		setting bool
		want    cameraAudio
	}{
		{"muted", false, audioMuted},
		{"muted", true, audioMuted},
		{" Muted ", false, audioMuted},
		{"MUTED", true, audioMuted},
		{"on", false, audioOn},
		{"off", true, audioOff},
		{"False", true, audioOff},
		{"", true, audioOn},
		{"", false, audioOff},
		{"mute", false, audioOff}, // not the word: the setting answers
		{"mute", true, audioOn},
	}
	for _, c := range cases {
		if got := parseCameraSound(c.arg, c.setting); got != c.want {
			t.Errorf("parseCameraSound(%q, setting=%v) = %v, want %v", c.arg, c.setting, got, c.want)
		}
	}
}

// callsAt records each call to Home Assistant for a camera's stream, and whether the request it was made
// for was already silenced when it went out: a sound asked for muted must not be heard for a moment.
type callsAt struct {
	mu    sync.Mutex
	muted []bool
}

func (c *callsAt) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.muted)
}

// recordCalls swaps the call fakeOverFor put in for one that also records what it was made for.
func recordCalls(t *testing.T, fake *fakeOver) *callsAt {
	t.Helper()
	calls := &callsAt{}
	prev := playStream
	playStream = func(entity, player string) error {
		fake.mu.Lock()
		token := fake.next
		fake.mu.Unlock()
		calls.mu.Lock()
		calls.muted = append(calls.muted, fake.mutedNow(token))
		calls.mu.Unlock()
		return fake.call(entity, player)
	}
	t.Cleanup(func() { playStream = prev })
	return calls
}

// runShowCameraSound calls the home_show_camera_sound action the way Home Assistant does.
func runShowCameraSound(t *testing.T, f *Feature, entity, sound string) {
	t.Helper()
	call, err := esphome.NewCall(map[string]any{"entity": entity, "seconds": 60, "sound": sound})
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range f.cameraActions() {
		if a.Name == "home_show_camera_sound" {
			if _, err := a.Run(call); err != nil {
				t.Fatal(err)
			}
			return
		}
	}
	t.Fatal("no home_show_camera_sound action")
}

// mutedThenUnmuted is what a view asked for muted does: its sound is asked for once, silenced before the
// call goes out, and the control reads Unmute; the stream arriving changes none of that; one tap brings
// in that same request, with no second ask and no second call.
func mutedThenUnmuted(t *testing.T, f *Feature, fake *fakeOver, calls *callsAt) {
	t.Helper()
	eventually(t, "the call for the sound", func() bool { return calls.count() == 1 })
	token := soundToken(f)
	if token == 0 {
		t.Fatal("a view asked for muted has no request for its sound")
	}
	calls.mu.Lock()
	early := !calls.muted[0]
	calls.mu.Unlock()
	if early {
		t.Error("the call for a sound asked for muted went out before its request was silenced")
	}
	if !fake.mutedNow(token) {
		t.Error("a sound asked for muted is not silenced")
	}
	if !f.CameraSoundOn() {
		t.Fatal("a view asked for muted draws no sound control")
	}
	if f.CameraSoundLive() {
		t.Error("a view asked for muted reads Mute, want Unmute")
	}

	fake.playing(token) // the stream arrives, and is read silenced
	if f.CameraSoundLive() {
		t.Error("a muted sound whose stream arrived reads Mute, want Unmute")
	}

	f.ToggleCameraSound()
	if fake.mutedNow(token) {
		t.Error("a tap on Unmute left the sound silenced")
	}
	if !f.CameraSoundLive() {
		t.Error("after a tap on Unmute the control does not read Mute")
	}
	if got := soundToken(f); got != token {
		t.Errorf("a tap on Unmute put request %d in place of %d", got, token)
	}
	time.Sleep(20 * cameraSoundPoll) // long enough for a second request to be made, were there one
	if asked, _, _ := fake.counts(); asked != 1 {
		t.Errorf("asked for the sound %d times, want once", asked)
	}
	if n := calls.count(); n != 1 {
		t.Errorf("called Home Assistant for the stream %d times, want once", n)
	}
}

// home_show_camera_sound with "muted": the door comes up silent with Unmute on it, whatever the device's
// own setting says, and one tap brings its sound in from the request already made (#816).
func TestAViewAskedForMutedStartsSilencedAndOneTapUnmutesIt(t *testing.T) {
	for _, setting := range []bool{false, true} {
		fakePictures(t)
		fake := fakeOverFor(t)
		calls := recordCalls(t, fake)
		if err := config.Set().Home().CameraSound(setting); err != nil {
			t.Fatal(err)
		}
		f := newFeature(t)
		runShowCameraSound(t, f, "camera.front_door", "muted")
		mutedThenUnmuted(t, f, fake, calls)
	}
}

// A notification's camera picture with "muted" does the same as the action.
func TestAPictureCameraAskedForMutedStartsSilencedAndOneTapUnmutesIt(t *testing.T) {
	fakePictures(t)
	fake := fakeOverFor(t)
	calls := recordCalls(t, fake)
	f := newFeature(t)
	if err := f.ShowPicture("camera.front_door", Caption{ID: "1", Message: "Someone is at the door"}, time.Minute, "muted"); err != nil {
		t.Fatal(err)
	}
	mutedThenUnmuted(t, f, fake, calls)
}

// "on", "off" and the device's own setting are as they were: on is heard at once with Mute on the view,
// off asks for nothing and draws no control, and anything else follows the setting.
func TestOnOffAndTheSettingAreUnchangedByMuted(t *testing.T) {
	cases := []struct {
		sound   string
		setting bool
		heard   bool
	}{
		{"on", false, true},
		{"off", true, false},
		{"", true, true},
		{"", false, false},
	}
	for _, c := range cases {
		fakePictures(t)
		fake := fakeOverFor(t)
		calls := recordCalls(t, fake)
		if err := config.Set().Home().CameraSound(c.setting); err != nil {
			t.Fatal(err)
		}
		f := newFeature(t)
		runShowCameraSound(t, f, "camera.front_door", c.sound)
		if !c.heard {
			time.Sleep(100 * time.Millisecond) // long enough for a request to be made, were there one
			if n := soundsAsked(fake); n != 0 {
				t.Errorf("sound %q, setting %v: asked for the sound %d times, want none", c.sound, c.setting, n)
			}
			if f.CameraSoundOn() {
				t.Errorf("sound %q, setting %v: a view with no sound draws a sound control", c.sound, c.setting)
			}
			continue
		}
		eventually(t, "the call for the sound", func() bool { return calls.count() == 1 })
		token := soundToken(f)
		if fake.mutedNow(token) {
			t.Errorf("sound %q, setting %v: a sound asked for heard was silenced", c.sound, c.setting)
		}
		if !f.CameraSoundOn() || !f.CameraSoundLive() {
			t.Errorf("sound %q, setting %v: the control does not read Mute", c.sound, c.setting)
		}
	}
}
