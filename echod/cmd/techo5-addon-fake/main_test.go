package main

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/display"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// syncBuffer is output read while it is written.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *syncBuffer) String() string { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

// hang is how long the tests here wait for what should come: only for a fake that is stuck, as drawing a
// screen can take a busy machine many seconds.
const hang = time.Minute

func waitFor(t *testing.T, out *syncBuffer, what string) {
	t.Helper()
	for end := time.Now().Add(hang); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if strings.Contains(out.String(), what) {
			return
		}
	}
	t.Fatalf("waited for %q in:\n%s", what, out.String())
}

// An author's add-on, run against the fake: it says hello, answers a command typed at the keyboard,
// has its requests logged, and is refused what its manifest does not use.
func TestTheFakeServesAnAddon(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("the API refuses root")
	}
	dir, err := os.MkdirTemp("", "afake")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	man := filepath.Join(dir, "addon.json")
	if err := os.WriteFile(man, []byte(`{"id":"meals","version":"0.1.0","command":["meals"],"ports":[],"root":false,
	 "memory_mb":10,"api":1,"capabilities":["commands","timers","assistant"],"commands":[{"name":"next"},{"name":"back"}],
	 "assistant":{"commands":[{"name":"next","description":"Reads the next step."}],"sends":"Sends nothing"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	in, keys := io.Pipe()
	out := &syncBuffer{}
	done := make(chan error, 1)
	go func() { done <- run(man, "", filepath.Join(dir, "run"), "show", nil, in, out, drawing{}) }()
	waitFor(t, out, "export TECHO5_ADDON_API=")
	path := regexp.MustCompile(`TECHO5_ADDON_API=(\S+)`).FindStringSubmatch(out.String())[1]

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := addonapi.Dial(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if w := c.Welcome(); w.Addon != "meals" || w.Device.Width != 960 {
		t.Errorf("welcome %+v", w)
	}
	go func() {
		for ev := range c.Events() {
			var ce addonapi.CommandEvent
			if ev.Event == addonapi.EventCommand && ev.Decode(&ce) == nil && ce.Call != 0 {
				_ = c.ReplyCommand(context.Background(), ce.Call, true, "Step two")
			}
		}
	}()
	if _, err := c.StartTimer(ctx, "rice", time.Minute); err != nil {
		t.Fatal(err)
	}
	waitFor(t, out, "request timer.start")
	if _, err := c.Speak(ctx, "hi"); addonapi.CodeOf(err) != addonapi.CodeDenied {
		t.Errorf("speak without the capability: %v", err)
	}
	if _, err := io.WriteString(keys, "command next\n"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, out, `Home Assistant is answered: "Step two"`)
	if _, err := io.WriteString(keys, "assistant next\nassistant back\n"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, out, `the assistant is answered: "Step two"`)
	waitFor(t, out, `does not give the assistant a command "back"`)
	_, _ = io.WriteString(keys, "quit\n")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// A manifest the device would refuse is refused here too.
func TestTheFakeReadsTheManifestAsTheDeviceDoes(t *testing.T) {
	dir := t.TempDir()
	man := filepath.Join(dir, "addon.json")
	_ = os.WriteFile(man, []byte(`{"id":"meals","version":"0.1.0","command":["meals"],"ports":[],"root":false,
	 "memory_mb":10,"api":1,"capabilities":["commands"]}`), 0o644)
	if err := run(man, "", "", "show", nil, strings.NewReader(""), io.Discard, drawing{}); err == nil {
		t.Error("commands without any declared was taken")
	}
}

// The fake plays an add-on's media as a device would tell of it: buffering, then playing, and what the
// keyboard says it does, its end included.
func TestTheFakeSimulatesMediaState(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("the API refuses root")
	}
	old := fakeBuffers
	fakeBuffers = 10 * time.Millisecond
	defer func() { fakeBuffers = old }()
	dir, err := os.MkdirTemp("", "afake")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	man := filepath.Join(dir, "addon.json")
	if err := os.WriteFile(man, []byte(`{"id":"plex","version":"0.1.0","command":["plex"],"ports":[],"root":false,
	 "memory_mb":10,"api":1,"capabilities":["media"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	in, keys := io.Pipe()
	out := &syncBuffer{}
	done := make(chan error, 1)
	go func() { done <- run(man, "", filepath.Join(dir, "run"), "show", nil, in, out, drawing{}) }()
	waitFor(t, out, "export TECHO5_ADDON_API=")
	path := regexp.MustCompile(`TECHO5_ADDON_API=(\S+)`).FindStringSubmatch(out.String())[1]
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := addonapi.Dial(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	states := c.WatchMedia()
	next := func(state, reason string) addonapi.MediaState {
		t.Helper()
		select {
		case st := <-states:
			if st.State != state || st.Reason != reason {
				t.Fatalf("media.state %+v, want %s %q", st, state, reason)
			}
			return st
		case <-time.After(5 * time.Second):
			t.Fatalf("no media.state; want %s", state)
		}
		return addonapi.MediaState{}
	}
	m, err := c.StartMedia(ctx, addonapi.MediaVideo, "http://plex.local/film.mkv", "Film")
	if err != nil {
		t.Fatal(err)
	}
	// Buffering may be gathered into playing, as a device gathers quick changes.
	if st := <-states; st.Media != m || (st.State != addonapi.MediaBuffering && st.State != addonapi.MediaPlaying) {
		t.Fatalf("first %+v", st)
	} else if st.State == addonapi.MediaBuffering {
		next(addonapi.MediaPlaying, "")
	}
	_, _ = io.WriteString(keys, "media paused 42\n")
	if st := next(addonapi.MediaPaused, ""); *st.PositionMs != 42000 {
		t.Errorf("paused at %d", *st.PositionMs)
	}
	_, _ = io.WriteString(keys, "media device\n")
	next(addonapi.MediaStopped, addonapi.MediaStoppedOnDevice)
	if st, err := c.MediaStatus(ctx); err != nil || st.Reason != addonapi.MediaStoppedOnDevice {
		t.Errorf("status %+v %v", st, err)
	}
	_, _ = io.WriteString(keys, "quit\n")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// fakeWith runs the fake for a manifest of these capabilities and family, and connects to it.
func fakeWith(t *testing.T, caps, family string) (*addonapi.Client, *io.PipeWriter, *syncBuffer, chan error) {
	t.Helper()
	return fakeDrawing(t, caps, family, drawing{})
}

// fakeDrawing is fakeWith, drawing the add-on's scenes as draw says.
func fakeDrawing(t *testing.T, caps, family string, draw drawing) (*addonapi.Client, *io.PipeWriter, *syncBuffer, chan error) {
	t.Helper()
	return fakeDrawingManifest(t, caps, "", family, draw)
}

// fakeDrawingManifest is fakeDrawing with extra top-level JSON fields (e.g. `,"looks":true`) in
// addon.json.
func fakeDrawingManifest(t *testing.T, caps, extra, family string, draw drawing) (*addonapi.Client, *io.PipeWriter, *syncBuffer, chan error) {
	t.Helper()
	if os.Getuid() == 0 {
		t.Skip("the API refuses root")
	}
	dir, err := os.MkdirTemp("", "afake")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	man := filepath.Join(dir, "addon.json")
	if err := os.WriteFile(man, []byte(`{"id":"meals","version":"0.1.0","command":["meals"],"ports":[],"root":false,
	 "memory_mb":10,"api":1,"capabilities":[`+caps+`]`+extra+`}`), 0o644); err != nil {
		t.Fatal(err)
	}
	in, keys := io.Pipe()
	out := &syncBuffer{}
	done := make(chan error, 1)
	go func() { done <- run(man, "", filepath.Join(dir, "run"), family, nil, in, out, draw) }()
	waitFor(t, out, "export TECHO5_ADDON_API=")
	path := regexp.MustCompile(`TECHO5_ADDON_API=(\S+)`).FindStringSubmatch(out.String())[1]
	ctx, cancel := context.WithTimeout(context.Background(), hang)
	defer cancel()
	c, err := addonapi.Dial(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c, keys, out, done
}

// The fake takes an add-on's scenes as a device does, says them in its log, brings the page up when
// asked, and sends taps, swipes and the back gesture from the keyboard.
func TestTheFakeTakesScenes(t *testing.T) {
	c, keys, out, done := fakeWith(t, `"screen"`, "show")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ev := c.WatchScreen()
	page := addonapi.Column(addonapi.Title("Stir"), addonapi.Button("next", "Next", "mdi:arrow-right"))
	if err := c.SetScene(ctx, addonapi.OnPage, page); err != nil {
		t.Fatal(err)
	}
	waitFor(t, out, "the page is now 3 blocks")
	if err := c.Call(ctx, addonapi.OpSceneSet, addonapi.SceneSet{On: addonapi.OnPage, Scene: addonapi.Block{Type: "webview"}}, nil); addonapi.CodeOf(err) != addonapi.CodeBadRequest {
		t.Errorf("a scene the device would refuse: %v", err)
	}
	// Nobody asked for it: refused, as a device refuses it.
	if err := c.OpenScreen(ctx); addonapi.CodeOf(err) != addonapi.CodeBusy {
		t.Fatalf("an open nobody asked for: %v", err)
	}
	// A tap on its tile is a person asking.
	_, _ = io.WriteString(keys, "tile\n")
	waitFor(t, out, "a tap on the add-on's tile")
	if err := c.OpenScreen(ctx); err != nil {
		t.Fatal(err)
	}
	waitFor(t, out, "brings the page up")
	want := func(name string) addonapi.ScreenEvent {
		t.Helper()
		select {
		case e := <-ev:
			if e.Event != name {
				t.Fatalf("%+v, not %s", e, name)
			}
			return e
		case <-time.After(5 * time.Second):
			t.Fatalf("no %s", name)
		}
		return addonapi.ScreenEvent{}
	}
	if e := want(addonapi.EventScreenState); !e.State.Shown {
		t.Errorf("%+v", e)
	}
	_, _ = io.WriteString(keys, "touch next\n")
	if e := want(addonapi.EventTouch); e.Touch.ID != "next" {
		t.Errorf("%+v", e)
	}
	_, _ = io.WriteString(keys, "swipe right\n")
	if e := want(addonapi.EventSwipe); e.Swipe.Direction != addonapi.SwipeRight {
		t.Errorf("%+v", e)
	}
	_, _ = io.WriteString(keys, "back\n")
	want(addonapi.EventBack)
	_, _ = io.WriteString(keys, "scene page\n")
	waitFor(t, out, `"label":"Next"`)
	_, _ = io.WriteString(keys, "quit\n")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// The fake's tile opens a page the add-on has not set yet, which is in view the moment it is set, as on a
// device; its card says nothing of being shown, only of being swiped away; and its way out puts the page
// away.
func TestTheFakePageWaitedFor(t *testing.T) {
	c, keys, out, done := fakeWith(t, `"screen"`, "show")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ev := c.WatchScreen()
	_, _ = io.WriteString(keys, "tile\n")
	waitFor(t, out, "brings the page up")
	if err := c.SetScene(ctx, addonapi.OnCard, addonapi.Row(addonapi.Text("Stir"), addonapi.Chip("timer", "4:00", ""))); err != nil {
		t.Fatal(err)
	}
	if err := c.SetScene(ctx, addonapi.OnPage, addonapi.Column(addonapi.Button("next", "Next", ""))); err != nil {
		t.Fatal(err)
	}
	next := func() addonapi.ScreenEvent {
		t.Helper()
		select {
		case e := <-ev:
			return e
		case <-time.After(5 * time.Second):
			t.Fatal("no screen event")
		}
		return addonapi.ScreenEvent{}
	}
	if e := next(); e.State != (addonapi.ScreenStateEvent{On: addonapi.OnPage, Shown: true}) {
		t.Errorf("the first event is %+v, not the page in view", e)
	}
	_, _ = io.WriteString(keys, "dismiss\n")
	if e := next(); e.State != (addonapi.ScreenStateEvent{On: addonapi.OnCard, Dismissed: true}) {
		t.Errorf("then %+v, not the card swiped away", e)
	}
	_, _ = io.WriteString(keys, "close\n")
	waitFor(t, out, "puts the page away")
	if e := next(); e.State != (addonapi.ScreenStateEvent{On: addonapi.OnPage, Shown: false}) {
		t.Errorf("then %+v, not the page put away", e)
	}
	_, _ = io.WriteString(keys, "quit\n")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// The fake's change is a tap on a stepper or a toggle: the add-on is told what it made it.
func TestTheFakeChanges(t *testing.T) {
	c, keys, out, done := fakeWith(t, `"screen"`, "show")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ev := c.WatchScreen()
	if err := c.SetScene(ctx, addonapi.OnPage, addonapi.Column(addonapi.Stepper("servings", "Servings", 4, 1, 12, 1, ""),
		addonapi.Toggle("warm", "Keep warm", false))); err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(keys, "tile\n")
	waitFor(t, out, "brings the page up")
	next := func() addonapi.ScreenEvent {
		t.Helper()
		for {
			select {
			case e := <-ev:
				if e.Event == addonapi.EventChange {
					return e
				}
			case <-time.After(5 * time.Second):
				t.Fatal("no change")
			}
		}
	}
	_, _ = io.WriteString(keys, "change servings 5\n")
	if e := next(); e.Change.ID != "servings" || e.Change.Value != 5.0 {
		t.Errorf("%+v", e)
	}
	_, _ = io.WriteString(keys, "change warm on\n")
	if on, ok := next().Change.Bool(); !ok || !on {
		t.Error("the toggle's change")
	}
	_, _ = io.WriteString(keys, "quit\n")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// A dot has no screen, and refuses the screen's ops as a device does.
func TestTheFakeDotHasNoScreen(t *testing.T) {
	c, keys, _, done := fakeWith(t, `"screen"`, "dot")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.SetScene(ctx, addonapi.OnPage, addonapi.Text("x")); addonapi.CodeOf(err) != addonapi.CodeUnavailable {
		t.Errorf("a scene on a dot: %v", err)
	}
	_, _ = io.WriteString(keys, "quit\n")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// With -png, the fake draws the add-on's page and its card with the device's own layout code, at the
// screen -size names, each time they change: what an author looks at without a device.
func TestTheFakeDrawsScenes(t *testing.T) {
	if len(display.AddonScreens) == 0 {
		t.Skip("a Dot's build draws no screen")
	}
	dir := t.TempDir()
	for _, size := range []string{"show5", "show8", "spot"} {
		to := filepath.Join(dir, size+".png")
		c, keys, out, done := fakeDrawing(t, `"screen"`, "show", drawing{to: to, size: size})
		ctx, cancel := context.WithTimeout(context.Background(), hang)
		var b bytes.Buffer
		img := image.NewRGBA(image.Rect(0, 0, 40, 30))
		_ = png.Encode(&b, img)
		if _, err := c.PutImage(ctx, "dish", b.Bytes()); err != nil {
			t.Fatal(err)
		}
		page := addonapi.Column(addonapi.Title("Stir the onions"), addonapi.ImageNamed("dish"), addonapi.Button("next", "Next", "mdi:arrow-right"),
			addonapi.Stepper("servings", "Servings", 4, 1, 12, 1, ""), addonapi.Toggle("warm", "Keep warm", true))
		if err := c.SetScene(ctx, addonapi.OnPage, page); err != nil {
			t.Fatal(err)
		}
		if err := c.SetScene(ctx, addonapi.OnCard, addonapi.Row(addonapi.Text("Stir"), addonapi.Chip("next", "Next", ""))); err != nil {
			t.Fatal(err)
		}
		waitFor(t, out, "drew the page, as a "+size+" draws it")
		waitFor(t, out, "drew the card, as a "+size+" draws it")
		want := map[string][2]int{"show5": {960, 480}, "show8": {1280, 800}, "spot": {480, 480}}[size]
		for _, path := range []string{to, filepath.Join(dir, size+"-card.png")} {
			f, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			got, err := png.Decode(f)
			f.Close()
			if err != nil || got.Bounds().Dx() != want[0] || got.Bounds().Dy() != want[1] {
				t.Errorf("%s: %v %v", path, got.Bounds(), err)
			}
		}
		cancel()
		_, _ = io.WriteString(keys, "quit\n")
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}

// The fake says which entities an answer is about and what state they are in, and refuses what no device
// would tell.
func TestTheFakeAnswers(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("the API refuses root")
	}
	dir := t.TempDir()
	run1, err := os.MkdirTemp("", "afake") // a socket's path is short
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(run1)
	man := filepath.Join(dir, "addon.json")
	if err := os.WriteFile(man, []byte(`{"id":"pause","version":"0.1.0","command":["pause"],"ports":[],"root":false,
	 "memory_mb":10,"api":1,"capabilities":["voice.events","answer.entities"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	in, keys := io.Pipe()
	out := &syncBuffer{}
	go func() { _ = run(man, "", filepath.Join(run1, "run"), "show", nil, in, out, drawing{}) }()
	defer keys.Close()
	waitFor(t, out, "export TECHO5_ADDON_API=")
	path := regexp.MustCompile(`TECHO5_ADDON_API=(\S+)`).FindStringSubmatch(out.String())[1]
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := addonapi.Dial(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_, _ = io.WriteString(keys, "answer camera.door\nanswer light.example sensor.warm\n"+
		"answer state sensor.warm 21.5\nanswer state sensor.warm 21.5 {\"device_class\":\"temperature\",\"secret\":1}\n")
	for _, want := range []string{
		`answer.entities {"ask":1,"entities":["light.example","sensor.warm"],"seconds":20}`,
		`answer.state {"ask":1,"entity":"sensor.warm","state":"21.5","attrs":{"device_class":"temperature"}}`,
	} {
		for got := ""; got != want; {
			select {
			case ev := <-c.Events():
				if !strings.HasPrefix(ev.Event, "answer.") {
					continue
				}
				if got = ev.Event + " " + string(ev.Data); got != want {
					t.Fatalf("got %s, want %s", got, want)
				}
			case <-ctx.Done():
				t.Fatalf("no event; want %s", want)
			}
		}
	}
	waitFor(t, out, "nothing of camera.door")
	waitFor(t, out, "needs its device_class")
}

// The fake tells an add-on of somebody talking to the device as the keyboard says it, the words only
// to one granted transcripts.
func TestTheFakeTalks(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("the API refuses root")
	}
	for _, transcripts := range []bool{false, true} {
		dir, err := os.MkdirTemp("", "afake")
		if err != nil {
			t.Fatal(err)
		}
		defer os.RemoveAll(dir)
		caps := `"voice.events"`
		if transcripts {
			caps += `,"voice.transcripts"`
		}
		man := filepath.Join(dir, "addon.json")
		if err := os.WriteFile(man, []byte(`{"id":"pause","version":"0.1.0","command":["pause"],"ports":[],"root":false,
		 "memory_mb":10,"api":1,"capabilities":[`+caps+`]}`), 0o644); err != nil {
			t.Fatal(err)
		}
		in, keys := io.Pipe()
		out := &syncBuffer{}
		done := make(chan error, 1)
		go func() { done <- run(man, "", filepath.Join(dir, "run"), "dot", nil, in, out, drawing{}) }()
		waitFor(t, out, "export TECHO5_ADDON_API=")
		path := regexp.MustCompile(`TECHO5_ADDON_API=(\S+)`).FindStringSubmatch(out.String())[1]
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		c, err := addonapi.Dial(ctx, path)
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		voice := c.WatchVoice()
		_, _ = io.WriteString(keys, "voice turn what's the weather\n")
		words := func(s string) string {
			if transcripts {
				return s
			}
			return ""
		}
		for _, want := range []addonapi.VoiceEvent{
			{State: addonapi.VoiceListening},
			{State: addonapi.VoiceThinking, Heard: words("what's the weather")},
			{State: addonapi.VoiceReplying, Heard: words("what's the weather"), Reply: words("Done.")},
			{State: addonapi.VoiceReplying, Heard: words("what's the weather"), Reply: words("Done."), Audio: true},
			{State: addonapi.VoiceIdle},
		} {
			select {
			case v := <-voice:
				if v != want {
					t.Errorf("transcripts %v: %+v, want %+v", transcripts, v, want)
				}
			case <-time.After(5 * time.Second):
				t.Fatalf("transcripts %v: no voice event; want %+v", transcripts, want)
			}
		}
		_, _ = io.WriteString(keys, "voice heard nothing\n")
		waitFor(t, out, "no turn is open")
		_, _ = io.WriteString(keys, "voice audio\n")
		waitFor(t, out, "voice audio is for replying")

		// Drive replying and audio step by step, then a replying turn with no audio.
		_, _ = io.WriteString(keys, "voice listening\nvoice replying\nvoice audio\nvoice idle\nvoice replying\nvoice idle\n")
		for _, want := range []addonapi.VoiceEvent{
			{State: addonapi.VoiceListening},
			{State: addonapi.VoiceReplying},
			{State: addonapi.VoiceReplying, Audio: true},
			{State: addonapi.VoiceIdle},
			{State: addonapi.VoiceReplying},
			{State: addonapi.VoiceIdle},
		} {
			select {
			case v := <-voice:
				if v != want {
					t.Errorf("transcripts %v step: %+v, want %+v", transcripts, v, want)
				}
			case <-time.After(5 * time.Second):
				t.Fatalf("transcripts %v step: no voice event; want %+v", transcripts, want)
			}
		}
		c.Close()
		_, _ = io.WriteString(keys, "quit\n")
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}

// The fake serves a small built-in station list on show and spot, plays/stops stations and sends
// radio.state on changes, and refuses radio.* ops as unavailable on a dot.
func TestTheFakeRadio(t *testing.T) {
	c, keys, _, done := fakeWith(t, `"radio.control"`, "show")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	list, err := c.RadioList(ctx)
	if err != nil || len(list) == 0 {
		t.Fatalf("radio.list = %+v, err = %v", list, err)
	}
	if err := c.RadioPlay(ctx, "No Such Station"); addonapi.CodeOf(err) != addonapi.CodeNotFound {
		t.Fatalf("radio.play(unknown) = %v, want not_found", err)
	}
	if err := c.RadioPlay(ctx, list[0].Name); err != nil {
		t.Fatalf("radio.play(%q) = %v", list[0].Name, err)
	}
	select {
	case ev := <-c.Events():
		if ev.Event != addonapi.EventRadioState {
			t.Fatalf("got event %q, want %q", ev.Event, addonapi.EventRadioState)
		}
		var st addonapi.RadioState
		if err := ev.Decode(&st); err != nil {
			t.Fatal(err)
		}
		if !st.Playing || !st.Live || st.Station != list[0].Name {
			t.Fatalf("radio.state = %+v", st)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("waited too long for radio.state")
	}
	if err := c.RadioStop(ctx); err != nil {
		t.Fatalf("radio.stop = %v", err)
	}
	_, _ = io.WriteString(keys, "quit\n")
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	cDot, keysDot, _, doneDot := fakeWith(t, `"radio.control"`, "dot")
	if _, err := cDot.RadioList(ctx); addonapi.CodeOf(err) != addonapi.CodeUnavailable {
		t.Fatalf("radio.list on a dot = %v, want unavailable", err)
	}
	_, _ = io.WriteString(keysDot, "quit\n")
	if err := <-doneDot; err != nil {
		t.Fatal(err)
	}
}

// With -png, the fake draws a look1 canvas scene on a face (screen.face) and on a full-screen page
// (screen.full) for Show and Spot screens.
func TestTheFakeDrawsCanvas(t *testing.T) {
	if len(display.AddonScreens) == 0 {
		t.Skip("a Dot's build draws no screen")
	}
	dir := t.TempDir()
	for _, tc := range []struct {
		name   string
		caps   string
		family string
		size   string
		wantW  int
		wantH  int
		canvas addonapi.Block
	}{
		{
			name:   "show5-face",
			caps:   `"screen","screen.face"`,
			family: "show",
			size:   "show5",
			wantW:  960,
			wantH:  480,
			canvas: addonapi.Canvas("bg", "saira",
				addonapi.CanvasSlot("station", 0.10, 0.22, 0.80, 0.14, addonapi.Title("KXYZ 101.1"), "#f5e6c8"),
				addonapi.CanvasSlot("play", 0.40, 0.64, 0.20, 0.16, addonapi.Button("play", "Play", "")),
			),
		},
		{
			name:   "spot-face",
			caps:   `"screen","screen.face"`,
			family: "spot",
			size:   "spot",
			wantW:  480,
			wantH:  480,
			canvas: addonapi.Canvas("bg", "inter",
				addonapi.CanvasSlot("station", 0.20, 0.24, 0.60, 0.14, addonapi.Title("KXYZ"), "#f5e6c8"),
				addonapi.CanvasSlot("play", 0.35, 0.58, 0.30, 0.16, addonapi.Button("play", "Play", "")),
			),
		},
		{
			name:   "show5-full",
			caps:   `"screen","screen.full"`,
			family: "show",
			size:   "show5",
			wantW:  960,
			wantH:  480,
			canvas: addonapi.Canvas("bg", "",
				addonapi.CanvasSlot("station", 0.10, 0.24, 0.80, 0.14, addonapi.Title("Full Canvas"), "#f5e6c8"),
			),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			to := filepath.Join(dir, tc.name+".png")
			c, keys, out, done := fakeDrawingManifest(t, tc.caps, `,"looks":true`, tc.family, drawing{to: to, size: tc.size})
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			var b bytes.Buffer
			bg := image.NewRGBA(image.Rect(0, 0, 120, 60))
			for y := range 60 {
				for x := range 120 {
					bg.SetRGBA(x, y, color.RGBA{0x18, 0x15, 0x12, 0xff})
				}
			}
			_ = png.Encode(&b, bg)
			if _, err := c.PutImage(ctx, "bg", b.Bytes()); err != nil {
				t.Fatal(err)
			}
			if err := c.SetScene(ctx, addonapi.OnPage, tc.canvas); err != nil {
				t.Fatal(err)
			}
			waitFor(t, out, "as a "+tc.size+" draws it")
			f, err := os.Open(to)
			if err != nil {
				t.Fatal(err)
			}
			got, err := png.Decode(f)
			f.Close()
			if err != nil || got.Bounds().Dx() != tc.wantW || got.Bounds().Dy() != tc.wantH {
				t.Errorf("%s: got %v, err %v; want %dx%d", to, got.Bounds(), err, tc.wantW, tc.wantH)
			}
			_, _ = io.WriteString(keys, "quit\n")
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		})
	}

	// Without "looks": true in addon.json, a canvas scene is refused with bad_request.
	cNoLooks, keysNoLooks, _, doneNoLooks := fakeDrawing(t, `"screen","screen.face"`, "show", drawing{})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	canvas := addonapi.Canvas("", "", addonapi.CanvasSlot("station", 0.10, 0.24, 0.80, 0.14, addonapi.Title("No Looks"), "#f5e6c8"))
	if err := cNoLooks.SetScene(ctx, addonapi.OnPage, canvas); addonapi.CodeOf(err) != addonapi.CodeBadRequest {
		t.Fatalf("canvas without looks=true in fake: want bad_request, got %v", err)
	}
	_, _ = io.WriteString(keysNoLooks, "quit\n")
	if err := <-doneNoLooks; err != nil {
		t.Fatal(err)
	}
}
