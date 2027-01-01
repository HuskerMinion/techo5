// Command techo5-addon-fake is the add-on API without a device, for add-on authors (docs/addon-api.md):
// it serves an add-on's socket with the daemon's own server (pkg/addonapi/serve), so the framing, the
// peer check, the limits and every capability's refusal are the device's, and logs what each request
// would have done instead of doing it. From the keyboard it sends the add-on what a device would: a
// command from Home Assistant, a button press, a timer ringing, new settings, a settings test, what
// the media it started is doing (media.state), taps, swipes and the back gesture on its page and card,
// somebody talking to the device (voice), and the Home Assistant values it reads (ha.state), with its
// Home Assistant calls logged. Its scenes and skin are checked as the device checks them, and said in
// the log.
//
//	techo5-addon-fake -manifest addon.json [-settings values.json] [-socket path] [-library use=DIR] [-mic file.wav] [-uploads DIR] [-- program args...]
//
// With a program after --, it runs it with TECHO5_ADDON_API set, as the device does; without, it
// prints the export line to run the add-on by hand. Type help for the keyboard's commands.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/addons/catalog"
	"github.com/HuskerMinion/techo5/echod/internal/feature/display"
	"github.com/HuskerMinion/techo5/echod/internal/lib/answerfilter"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi/serve"
)

func main() {
	manifest := flag.String("manifest", "addon.json", "the add-on's addon.json")
	values := flag.String("settings", "", "a JSON file of the add-on's settings, by key")
	socket := flag.String("socket", "", "where to make the socket's folder (default: a temporary folder)")
	family := flag.String("family", "show", "the device family hello tells: show, spot or dot")
	pngTo := flag.String("png", "", "draw the add-on's page to this PNG, and its card beside it (page-card.png), each time they change")
	size := flag.String("size", "", "the screen the PNG is drawn for: show5, show8 or spot (default: show8, or spot with -family spot)")
	var libs libraryFlags
	flag.Var(&libs, "library", "serve a local folder as one of the add-on's libraries, as use=DIR (may be repeated)")
	micWav := flag.String("mic", "", "loop a mono 16-bit WAV file into the add-on's mic.sock when it calls mic.start")
	flag.StringVar(&fakeUploadsDir, "uploads", "", "keep the sounds uploaded for a sound.upload add-on in this folder (default: a temporary one)")
	delay := flag.Int("audio-delay", int(fakeAudioDelay.Milliseconds()), "the delay_ms audio.state tells an audio.play add-on, in milliseconds (0 leaves it out)")
	flag.Parse()
	fakeAudioDelay = time.Duration(max(*delay, 0)) * time.Millisecond // a device never says a negative delay
	if err := runFake(*manifest, *values, *socket, *family, flag.Args(), os.Stdin, os.Stdout, drawing{to: *pngTo, size: *size}, libs, *micWav); err != nil {
		fmt.Fprintln(os.Stderr, "techo5-addon-fake:", err)
		os.Exit(1)
	}
}

// screens are each family's screen, as hello says them.
var screens = map[string][2]int{"show": {960, 480}, "spot": {480, 480}, "dot": {0, 0}}

func run(manifest, values, socket, family string, program []string, in io.Reader, out io.Writer, draw drawing) error {
	return runWith(manifest, values, socket, family, program, in, out, draw, nil)
}

// maxLoggedArgs is the most of a request's arguments the log shows.
const maxLoggedArgs = 400

func runWith(manifest, values, socket, family string, program []string, in io.Reader, out io.Writer, draw drawing, libs map[string]string) error {
	return runFake(manifest, values, socket, family, program, in, out, draw, libs, "")
}

func runFake(manifest, values, socket, family string, program []string, in io.Reader, out io.Writer, draw drawing, libs map[string]string, micWav string) error {
	b, err := os.ReadFile(manifest)
	if err != nil {
		return err
	}
	// Read as the device reads it: one it would refuse is refused here first.
	m, libUses, err := parseFakeManifest(b)
	if err != nil {
		return err
	}
	if m.API == 0 {
		return errors.New("the manifest does not speak the API: give it \"api\": 1 and its capabilities")
	}
	if os.Getuid() == 0 {
		return errors.New("run it as yourself, not as root: the API refuses root, as the device does")
	}
	if draw.size == "" {
		draw.size = "show8"
		if family == "spot" {
			draw.size = "spot"
		}
	}
	if _, ok := display.AddonScreens[draw.size]; draw.to != "" && !ok {
		return fmt.Errorf("-size %q: the PNG is drawn for show5, show8 or spot", draw.size)
	}
	d := &fake{out: out, family: family, timers: map[string]*fakeTimer{}, settings: map[string]any{}, draw: draw, weatherTemp: 63, calendarTitle: "Dentist",
		state: fakeState(family), alarms: []addonapi.DeviceAlarm{}, locale: fakeLocale, radioStations: defaultFakeStations()}
	if values != "" {
		vb, err := os.ReadFile(values)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(vb, &d.settings); err != nil {
			return fmt.Errorf("%s: %w", values, err)
		}
	}
	if socket == "" {
		dir, err := os.MkdirTemp("", "techo5-addon")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		socket = dir
	}
	uid := uint32(os.Getuid())
	s := serve.New(socket, d, func(u uint32) bool { return u == uid })
	s.Chown = func(string, int) error { return nil } // it is the author's own user already
	s.Trace = func(id string, req addonapi.Request, err error) {
		result := "ok"
		if err != nil {
			result = err.Error()
		}
		args := string(req.Args)
		if len(args) > maxLoggedArgs {
			// A picture's bytes (image.put, turn.frame, skin.file) say nothing in a log.
			args = fmt.Sprintf("%s... (%d bytes)", args[:maxLoggedArgs], len(args))
		}
		d.say("request %s %s: %s", req.Op, args, result)
	}
	d.srv = s
	d.ha = newFakeHA(d)
	s.HA = d.ha
	s.AnswerControl = d.answerCall
	// A dot has no screen, and refuses the screen's, libraries' and radio's ops as a device does.
	if family != "dot" {
		s.SetScreen(fakeScreen{d: d})
		s.SetSkin(fakeSkin{d: d})
		s.SetPanel(serve.NopPanel{})
		s.SetLibrary(&fakeLibrary{dirs: libs})
		s.SetRadio(fakeRadio{d: d})
		s.SetCamera(fakeCamera{d: d})
	}
	// A dot keeps only a look's ring, as a Dot does.
	s.NoTurnScreen = family == "dot"
	s.SetTurn(fakeTurn{d: d})
	// sound.tone (sound1, #927) and mic.listen (mic1) are available on every device family, including dots.
	s.SetTone(fakeTone{d: d})
	s.SetVolume(fakeVolume{d: d})
	// audio.play (audio1) and its audio.state, on every family.
	d.audio = &fakeAudio{d: d}
	s.Audio = d.audio.stream
	s.AudioDelay = d.audio.delay
	// The name bar says the name the add-on's catalog entry gives it; the fake has only its id.
	// Assigned before s.Open starts accepting so request/draw goroutines never race on them.
	d.id, d.name = m.ID, m.ID
	d.faceTime = m.Face != nil && m.Face.Time
	var micSamples []int16
	if micWav != "" {
		micSamples, err = readMicWAV(micWav)
		if err != nil {
			return err
		}
	}
	d.micSamples = micSamples
	fm := newFakeMic(d, micSamples)
	s.SetMic(fm)
	defer fm.close()
	fw := newFakeWake(d)
	d.wake = fw
	s.SetWake(fw)
	// The folder the keyboard's upload keeps sounds in, as the setup page would (upload.go).
	d.uploadsDir = fakeUploadsDir
	if d.uploadsDir == "" {
		dir, err := os.MkdirTemp("", "techo5-addon-uploads")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		d.uploadsDir = filepath.Join(dir, "uploads")
	}
	path, err := s.Open(serve.Grant{ID: m.ID, UID: uid, Caps: m.Capabilities, Commands: m.Commands, Assistant: m.Assistant.Names(), Entities: m.Entities,
		Settings: m.Settings, Files: m.Files, BinDir: filepath.Dir(manifest), UploadsDir: d.uploadsDir, HARead: m.HARead, HACall: m.HACall,
		Libraries: libUses, FaceTime: m.Face != nil && m.Face.Time, Looks: m.Looks, StandsIn: m.StandsIn,
		Levels: []string{addonapi.LevelDevice1, addonapi.LevelSound1, addonapi.LevelVolume1, addonapi.LevelWeather1, addonapi.LevelCalendar1, addonapi.LevelUpload1, addonapi.LevelFace1, addonapi.LevelFace2, addonapi.LevelFace3, addonapi.LevelRadio1, addonapi.LevelCamera1, addonapi.LevelLook1, addonapi.LevelLook2, addonapi.LevelMic1, addonapi.LevelWake1, addonapi.LevelAudio1, addonapi.LevelNowPlaying1, addonapi.LevelVideoStream1, addonapi.LevelCategory1, addonapi.LevelAssistant1, addonapi.LevelListen1, addonapi.LevelTalk1}}) // as a listing that requires device1, sound1, volume1, weather1, calendar1, upload1, face1, radio1, look1, look2, mic1, wake1, audio1, nowplaying1, videostream1, category1, assistant1, listen1 and talk1 would be
	if err != nil {
		return err
	}
	defer s.Close(m.ID)
	var tmpDir string
	if m.TmpMB > 0 {
		dir, err := os.MkdirTemp("", "techo5-addon-tmp")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		tmpDir = dir
	}
	fmt.Fprintf(out, "serving %s on %s\n", m.ID, path)
	if m.Place != "" { // the page of the device in Home Assistant, when the catalog gives the same
		fmt.Fprintf(out, "place is %s\n", m.Place)
	}
	for _, e := range m.Entities {
		if e.Category != "" { // Home Assistant files it under "Configuration" or "Diagnostic"
			fmt.Fprintf(out, "entity %s is %s\n", e.Ref(), e.Category)
		}
	}
	if len(program) > 0 {
		cmd := exec.Command(program[0], program[1:]...)
		cmd.Env = append(os.Environ(), addonapi.EnvSocket+"="+path)
		if tmpDir != "" {
			cmd.Env = append(cmd.Env, addonapi.EnvTmp+"="+tmpDir)
		}
		cmd.Stdout, cmd.Stderr = out, out
		if err := cmd.Start(); err != nil {
			return err
		}
		defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	} else {
		fmt.Fprintf(out, "run the add-on with:\n  export %s=%s\n", addonapi.EnvSocket, path)
		if tmpDir != "" {
			fmt.Fprintf(out, "  export %s=%s\n", addonapi.EnvTmp, tmpDir)
		}
	}
	return d.keyboard(in, m)
}

// fake is a device that says what it would do.
type fake struct {
	srv      *serve.Server
	id       string
	name     string
	family   string
	faceTime bool
	draw     drawing
	drawMu   sync.Mutex
	ha       *fakeHA
	audio    *fakeAudio

	mu  sync.Mutex
	out io.Writer
	// standinAt is when the keyboard last sent page.show, and standinOpened whether the add-on opened its
	// page for it (face.go).
	standinAt     time.Time
	standinOpened bool
	timers        map[string]*fakeTimer
	next          int
	settings      map[string]any

	// The add-on's latest media, as the fake plays it: its state, and its position as of posAt, which
	// moves on while it plays, as a device's does.
	mediaSeq int
	media    addonapi.MediaState
	pos      time.Duration
	posAt    time.Time

	// What the device's voice is doing, as the keyboard says it: its phase and the turn's words so far.
	voice addonapi.VoiceEvent
	ask   uint64 // the number of the last answer (answer.entities)
	// told is the attributes of each of its entities, as the keyboard gave them, for answer.call.
	told map[string]map[string]any

	// Stage 4: the device's state, its alarms and its locale, as the keyboard sets them (device.go).
	state  addonapi.DeviceState
	alarms []addonapi.DeviceAlarm
	locale addonapi.Locale
	// weatherTemp is the temperature the fake's weather has now, and weatherOff is whether it has no forecast.
	weatherTemp float64
	weatherOff  bool
	// calendarTitle is the title of the fake's next event, and calendarOff is whether it has no calendar.
	calendarTitle string
	calendarOff   bool
	// uploadsDir is where the keyboard's upload keeps the add-on's sounds (upload.go).
	uploadsDir string

	// The built-in radio (radio1, radio.go), as the add-on or the keyboard drives it.
	radioStations []addonapi.RadioStation
	radio         addonapi.RadioState

	// The camera viewer (camera1, camera.go): the id of the camera shown, and when a view given a time ends.
	cameraUp    string
	cameraTimer *time.Timer

	// Add-on wake words (wake1, wake.go), as registered by the add-on and selected from the keyboard.
	wake *fakeWake

	// Live voice (talk1, talk.go): the turn that is open, and -mic's sound, which it hears.
	talking    *fakeTalk
	micSamples []int16
}

type fakeTimer struct {
	name    string
	total   time.Duration
	ends    time.Time
	t       *time.Timer
	ringing bool
}

func (d *fake) say(format string, a ...any) {
	d.mu.Lock()
	defer d.mu.Unlock()
	fmt.Fprintf(d.out, "%s %s\n", time.Now().Format("15:04:05"), fmt.Sprintf(format, a...))
}

func (d *fake) Info() addonapi.Device {
	s := screens[d.family]
	d.mu.Lock()
	l := d.locale
	d.mu.Unlock()
	return addonapi.Device{Family: d.family, Name: "Fake device", Width: s[0], Height: s[1], Language: "en", Version: "fake",
		TimeZone: l.TimeZone, Clock24: l.Clock24, Units: l.Units, TextSize: l.TextSize}
}

func (d *fake) Settings(string) map[string]any {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := map[string]any{}
	for k, v := range d.settings {
		out[k] = v
	}
	return out
}

func (d *fake) Connected() bool { return true }
func (d *fake) Quiet() bool     { return false }

func (d *fake) Say(ctx context.Context, id, text string) error {
	d.say("says: %q", text)
	// As long as the words would take, roughly, so a queue of them is seen to wait its turn.
	select {
	case <-time.After(time.Duration(len(text)) * 60 * time.Millisecond):
	case <-ctx.Done():
	}
	return nil
}

func (d *fake) PlaySound(id, name string, w *addonapi.WAV) error {
	if w != nil {
		d.say("plays its own sound: %v at %d Hz", w.Length().Round(time.Millisecond), w.Rate)
		return nil
	}
	d.say("plays the sound %s", name)
	return nil
}

func (d *fake) StartTimer(id, name string, dur time.Duration) (string, error) {
	d.mu.Lock()
	d.next++
	tid := fmt.Sprintf("local:fake%d", d.next)
	ft := &fakeTimer{name: name, total: dur, ends: time.Now().Add(dur)}
	ft.t = time.AfterFunc(dur, func() { d.ring(tid) })
	d.timers[tid] = ft
	d.mu.Unlock()
	d.say("sets the timer %s (%s) for %v", tid, name, dur)
	return tid, nil
}

func (d *fake) ring(tid string) {
	d.mu.Lock()
	ft, ok := d.timers[tid]
	if ok {
		ft.ringing = true
	}
	d.mu.Unlock()
	if !ok {
		return
	}
	d.say("the timer %s (%s) rings; type stop to stop it", tid, ft.name)
	d.srv.Emit(d.id, addonapi.EventTimer, addonapi.TimerEvent{ID: tid, Name: ft.name, State: addonapi.TimerRinging})
}

func (d *fake) CancelTimer(id, tid string) bool {
	d.mu.Lock()
	ft, ok := d.timers[tid]
	if ok {
		ft.t.Stop()
		delete(d.timers, tid)
	}
	d.mu.Unlock()
	if ok {
		d.say("cancels the timer %s", tid)
	}
	return ok
}

func (d *fake) Timers(id string) []addonapi.Timer {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []addonapi.Timer
	for tid, ft := range d.timers {
		if ft.ringing {
			continue
		}
		out = append(out, addonapi.Timer{ID: tid, Name: ft.name, Left: max(time.Until(ft.ends), 0).Seconds(),
			Total: ft.total.Seconds(), Running: true})
	}
	return out
}

func (d *fake) SetAwake(held bool) {
	if held {
		d.say("keeps the screen awake")
	} else {
		d.say("lets the screen sleep")
	}
}

func (d *fake) Fire(id, name string, data map[string]string) error {
	d.say("puts esphome.techo5_addon on Home Assistant's bus: %s %v", name, data)
	return nil
}

func (d *fake) SetEntity(id string, e addonapi.Entity, state any) error {
	d.say("sets %s.addon_%s_%s to %v", e.Domain, strings.ReplaceAll(id, "-", "_"), e.ID, state)
	return nil
}

// fakeBuffers is how long the fake's media takes to start playing.
var fakeBuffers = time.Second

func (d *fake) Media(id, op string, p addonapi.MediaPlay) (string, error) {
	if op == addonapi.OpMediaPlay {
		d.mu.Lock()
		prev := d.endLocked(addonapi.MediaReplaced)
		d.mediaSeq++
		media := fmt.Sprint(d.mediaSeq)
		d.media, d.pos, d.posAt = addonapi.MediaState{Media: media, Kind: p.Kind, State: addonapi.MediaBuffering}, time.Duration(p.StartMs)*time.Millisecond, time.Now()
		d.mu.Unlock()
		if prev != nil {
			d.srv.MediaEnded(d.id, *prev)
		}
		d.say("plays %s %s (%q) as media %s; it buffers for %v, then plays (type help for media)", p.Kind, p.URL, p.Title, media, fakeBuffers)
		time.AfterFunc(fakeBuffers, func() {
			d.mu.Lock()
			now := d.media.Media == media && d.media.State == addonapi.MediaBuffering
			if now {
				d.setLocked(addonapi.MediaPlaying, -1)
			}
			d.mu.Unlock()
			if now {
				d.srv.MediaChanged(d.id)
			}
		})
		return media, nil
	}
	d.mu.Lock()
	on := d.media.Media != "" && d.media.State != addonapi.MediaStopped
	var end *addonapi.MediaState
	if on {
		switch op {
		case addonapi.OpMediaPause:
			d.setLocked(addonapi.MediaPaused, -1)
		case addonapi.OpMediaResume:
			d.setLocked(addonapi.MediaPlaying, -1)
		case addonapi.OpMediaStop:
			end = d.endLocked(addonapi.MediaStoppedByAddon)
		}
	}
	d.mu.Unlock()
	if !on {
		return "", addonapi.Errorf(addonapi.CodeBadRequest, "nothing the add-on started is playing")
	}
	if end != nil {
		d.srv.MediaEnded(d.id, *end)
	}
	d.say("%s", strings.TrimPrefix(op, "media."))
	return "", nil
}

// setLocked moves the media to state, and its position to pos when that is not negative.
func (d *fake) setLocked(state string, pos time.Duration) {
	d.pos = d.positionLocked()
	if pos >= 0 {
		d.pos = pos
	}
	d.posAt = time.Now()
	d.media.State = state
}

// positionLocked is where the media is now: it moves on only while it plays.
func (d *fake) positionLocked() time.Duration {
	if d.media.State == addonapi.MediaPlaying {
		return d.pos + time.Since(d.posAt)
	}
	return d.pos
}

// endLocked ends the media for reason, when one is on, and answers its end to tell the add-on.
func (d *fake) endLocked(reason string) *addonapi.MediaState {
	if d.media.Media == "" || d.media.State == addonapi.MediaStopped {
		return nil
	}
	d.setLocked(addonapi.MediaStopped, -1)
	d.media.Reason = reason
	st := d.statusLocked()
	return &st
}

func (d *fake) statusLocked() addonapi.MediaState {
	if d.media.Media == "" {
		return addonapi.MediaState{State: addonapi.MediaIdle}
	}
	st := d.media
	st.PositionMs = addonapi.Ms(d.positionLocked())
	return st
}

// NowPlaying says what the add-on says it plays. The fake shows every set as it comes: it has no speaker
// to tell whose audio is heard.
func (d *fake) NowPlaying(_ string, n addonapi.NowPlaying) error {
	if n.Empty() {
		d.say("nothing is now playing")
		return nil
	}
	d.say("now playing: %q by %q, album %q, source %q, playing %v, %.0f of %.0f s, art %q (%d bytes)",
		n.Title, n.Artist, n.Album, n.Source, n.Playing, n.Position, n.Duration, n.Art, len(n.ArtData))
	return nil
}

func (d *fake) MediaStatus(string) addonapi.MediaState {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.statusLocked()
}

// mediaKeys is the keyboard's media command: what the add-on's media does on the device.
func (d *fake) mediaKeys(rest string) {
	verb, arg, _ := strings.Cut(rest, " ")
	arg = strings.TrimSpace(arg)
	secs := func() (time.Duration, bool) {
		if arg == "" {
			return -1, true
		}
		var f float64
		if _, err := fmt.Sscan(arg, &f); err != nil || f < 0 {
			d.say("media %s takes a number of seconds", verb)
			return 0, false
		}
		return time.Duration(f * float64(time.Second)), true
	}
	d.mu.Lock()
	if d.media.Media == "" || d.media.State == addonapi.MediaStopped {
		d.mu.Unlock()
		d.say("the add-on has no media playing; it starts some with media.play")
		return
	}
	d.mu.Unlock()
	switch verb {
	case addonapi.MediaPlaying, addonapi.MediaPaused, addonapi.MediaBuffering:
		at, ok := secs()
		if !ok {
			return
		}
		d.mu.Lock()
		d.setLocked(verb, at)
		d.mu.Unlock()
		d.srv.MediaChanged(d.id)
	case "duration":
		at, ok := secs()
		if !ok || at < 0 {
			return
		}
		d.mu.Lock()
		d.media.DurationMs = addonapi.Ms(at)
		d.mu.Unlock()
		d.srv.MediaChanged(d.id)
	case addonapi.MediaEnded, addonapi.MediaStoppedOnDevice, addonapi.MediaReplaced, addonapi.MediaError:
		d.mu.Lock()
		end := d.endLocked(verb)
		d.mu.Unlock()
		if end != nil {
			d.srv.MediaEnded(d.id, *end)
		}
	default:
		d.say("media takes playing, paused or buffering [SECONDS], duration SECONDS, or an end: ended, device, replaced, error")
		return
	}
	d.say("the media is now %s", verb)
}

// voiceKeys is the keyboard's voice command: what the device's voice does, told to the add-on as a
// device tells it (serve.Voice): the phases to an add-on granted voice.events, the words too to one
// granted voice.transcripts.
func (d *fake) voiceKeys(rest string) {
	verb, words, _ := strings.Cut(rest, " ")
	words = strings.TrimSpace(words)
	var steps []addonapi.VoiceEvent
	d.mu.Lock()
	switch verb {
	case addonapi.VoiceListening:
		d.voice = addonapi.VoiceEvent{State: verb}
		steps = append(steps, d.voice)
	case addonapi.VoiceThinking, addonapi.VoiceIdle:
		d.voice.State = verb
		d.voice.Audio = false
		steps = append(steps, d.voice)
	case addonapi.VoiceReplying:
		if d.voice.State != addonapi.VoiceReplying {
			d.voice.Audio = false
		}
		d.voice.State = verb
		steps = append(steps, d.voice)
	case "audio":
		if d.voice.State != addonapi.VoiceReplying {
			d.mu.Unlock()
			d.say("voice audio is for replying; voice replying enters it first")
			return
		}
		d.voice.Audio = true
		steps = append(steps, d.voice)
	case "heard", "reply":
		if d.voice.State == "" || d.voice.State == addonapi.VoiceIdle {
			d.mu.Unlock()
			d.say("no turn is open; voice listening opens one")
			return
		}
		if verb == "heard" {
			d.voice.Heard = words
		} else {
			d.voice.Reply = words
		}
		steps = append(steps, d.voice)
	case "turn":
		d.voice = addonapi.VoiceEvent{State: addonapi.VoiceIdle, Heard: words, Reply: "Done."}
		steps = []addonapi.VoiceEvent{
			{State: addonapi.VoiceListening},
			{State: addonapi.VoiceThinking, Heard: words},
			{State: addonapi.VoiceReplying, Heard: words, Reply: "Done."},
			{State: addonapi.VoiceReplying, Heard: words, Reply: "Done.", Audio: true},
			{State: addonapi.VoiceIdle},
		}
	default:
		d.mu.Unlock()
		d.say("voice takes listening, thinking, replying, audio or idle, heard WORDS, reply WORDS, or turn WORDS")
		return
	}
	d.mu.Unlock()
	for _, st := range steps {
		d.srv.Voice(st)
	}
	if verb == "turn" {
		d.turnReport(words != "")
	}
	if verb == "audio" {
		d.say("the voice is replying (audio)")
		return
	}
	d.say("the voice is %s", steps[len(steps)-1].State)
}

// answerKeys is the keyboard's answer command: the entities an answer is about and their states, told to
// an add-on granted answer.entities as a device tells it, and only what a device would (lib/answerfilter).
func (d *fake) answerKeys(rest string) {
	verb, more, _ := strings.Cut(rest, " ")
	if verb != "state" {
		ids := strings.Fields(strings.ReplaceAll(rest, ",", " "))
		for _, id := range ids {
			if !answerfilter.Known(id) {
				d.say("a device tells an add-on nothing of %s", id)
				return
			}
		}
		if len(ids) == 0 || len(ids) > addonapi.MaxAnswerEntities {
			d.say("answer takes 1 to %d entities, or state ENTITY STATE [JSON]", addonapi.MaxAnswerEntities)
			return
		}
		d.mu.Lock()
		d.ask++
		d.told = map[string]map[string]any{}
		for _, id := range ids {
			d.told[id] = nil
		}
		a := addonapi.AnswerEntities{Ask: d.ask, Voice: d.voice.State != "" && d.voice.State != addonapi.VoiceIdle, Entities: ids, Seconds: 20}
		d.mu.Unlock()
		d.srv.Answer(a)
		d.say("answer %d is about %s", a.Ask, strings.Join(ids, ", "))
		return
	}
	id, more, _ := strings.Cut(strings.TrimSpace(more), " ")
	state, raw, _ := strings.Cut(strings.TrimSpace(more), " ")
	attrs := map[string]any{}
	if raw = strings.TrimSpace(raw); raw != "" {
		if err := json.Unmarshal([]byte(raw), &attrs); err != nil {
			d.say("the attributes are a JSON object: %v", err)
			return
		}
	}
	if state == "" || !answerfilter.Allowed(id, attrs) {
		d.say("a device tells an add-on nothing of %q with these attributes (a sensor needs its device_class)", id)
		return
	}
	area, _ := attrs["area"].(string)
	d.mu.Lock()
	ask := d.ask
	if _, ok := d.told[id]; ok {
		d.told[id] = attrs
	}
	d.mu.Unlock()
	if ask == 0 {
		d.say("there is no answer yet; answer ENTITY... makes one")
		return
	}
	d.srv.AnswerState(addonapi.AnswerState{Ask: ask, Entity: id, State: answerfilter.Text(state), Attrs: answerfilter.Attrs(id, attrs), Area: answerfilter.Text(area)})
	d.say("%s is %s", id, state)
}

// answerCall is answer.call, held to what a device would run. It changes nothing: what comes of it is the
// keyboard's to say (answer state).
func (d *fake) answerCall(_ context.Context, call addonapi.AnswerCall) error {
	d.mu.Lock()
	attrs, ok := d.told[call.Entity]
	ask := d.ask
	d.mu.Unlock()
	switch {
	case call.Ask != ask:
		return addonapi.Errorf(addonapi.CodeUnavailable, "the answer is over, or another took its place")
	case !ok:
		return addonapi.Errorf(addonapi.CodeDenied, "%q is not one of the answer's entities", call.Entity)
	}
	data, err := answerfilter.Control(call.Entity, call.Action, call.Data, attrs)
	if err != nil {
		return addonapi.Errorf(addonapi.CodeDenied, "%v", err)
	}
	d.say("has Home Assistant run %s.%s on %s %v", answerfilter.Domain(call.Entity), call.Action, call.Entity, data)
	return nil
}

// assistantWait is as long as realtime voice waits, in the turn and then in the background.
const assistantWait = 70 * time.Second

// assistant is the voice assistant calling a command, and what the model would be told.
func (d *fake) assistant(name string, args map[string]any) {
	ctx, cancel := context.WithTimeout(context.Background(), assistantWait)
	defer cancel()
	r, err := d.srv.AssistantAnswer(ctx, d.id, name, args)
	if err != nil {
		d.say("assistant %s: %v", name, err)
		return
	}
	d.say("the assistant is answered: %q", r.Text)
	if r.ListenSeconds > 0 {
		d.say("the device would then listen for %d seconds, or less if the owner says so", r.ListenSeconds)
	}
}

const help = `the keyboard's commands:
  command NAME [JSON]   call a command from Home Assistant, as addon_command does, and wait for its answer
  assistant NAME [JSON] the voice assistant calls a command the add-on gives it, and waits up to 70 seconds
  press NAME            press a command's button, which waits for nothing
  entity ID JSON        Home Assistant sets one of the add-on's entities (a switch, select, number or text)
  push ID               Home Assistant presses one of the add-on's button entities
  settings JSON         the setup page saves these settings
  test [JSON]           the setup page's Test, with these values (or the ones saved)
  stop                  the stop word: stops every timer ringing
  media STATE [SECONDS] the add-on's media is playing, paused or buffering (at SECONDS in), as media.state says
  media duration SECONDS the add-on's media says how long it is
  media REASON          the add-on's media ends: ended, device (the Stop button), replaced (other media), error
  radio list|play NAME|stop|pause|resume|title TEXT|artist TEXT
                        drive the fake built-in radio and send radio.state (radio.control)
  camera close|replace|untick
                        ends the add-on's camera view as somebody at the device would (camera.state)
  transport COMMAND     a button pressed for what the add-on says it plays: play, pause, stop, next or previous (the transport event)
  audio hold|release    something else takes the speaker from the add-on's audio.play stream, or gives it back (audio.state)
  audio delay MS        the output's delay changes, as when a jack is plugged in (audio.state)
  voice STATE           the device's voice is listening, thinking, replying or idle (listening starts a turn)
  voice audio           the reply's audio has reached the speaker (while replying; sends replying with audio: true)
  voice heard WORDS     the words heard in this turn, for an add-on granted voice.transcripts
  voice reply WORDS     the reply in this turn, likewise
  voice turn WORDS      a whole turn: listening, thinking with WORDS heard, replying "Done." (then with audio), then idle, and its turn event
  talk [SECONDS]        somebody says the wake word the add-on answers (talk): it hears -mic's sound, or quiet
  talk stop             the stop word ends that conversation
  answer ENTITY...      an answer is about these entities (answer.entities)
  answer state ENTITY STATE [JSON] one of them is in this state, with these attributes (answer.state)
  select ID [1|2]       select a registered add-on wake word in slot 1 (default) or 2 and send wake.active
  unselect [ID|1|2]     clear one wake word slot (or all slots) and send wake.active
  nearmiss WORD PEAK [CUTOFF] a wake word came close (near_miss, to an add-on granted voice.events)
  weather [TEMP|off]    the weather changes: a new temperature now, or no forecast (the weather event, to an add-on granted weather.read)
  calendar [TITLE|off]  the calendar changes: a new title for the next event, or no calendar (the calendar event, to an add-on granted calendar.read)
  upload FILE           upload a WAV for the add-on, as its card on the setup page would (the uploads event, to an add-on granted sound.upload)
  unupload NAME         delete a sound uploaded for the add-on, as its card would
  uploads               list the sounds uploaded for the add-on
  button NAME [PRESS]   a button is pressed: action, mute, volume_down or volume_up; press, hold, long_hold,
                        double_press or triple_press (to an add-on granted buttons; a claimed one goes to its add-on)
  state FIELD VALUE     the device's state changes: muted, night, dnd, quiet or home on|off, volume 0..1,
                        screen on|dim|off, wifi DBM|off (device.state)
  alarm HH:MM [DAYS]    an alarm is set on the device, repeating on DAYS (mon tue ...) if given (alarms.read)
  locale FIELD VALUE    the locale changes: zone NAME, clock24 on|off, units F|C, text PERCENT (to every add-on)
  shutdown [WHY]        the add-on is told it is about to be stopped: restart, update, reboot, stop or remove
  tile                  tap the add-on's tile under the Add-ons tab: its page comes up
  touch ID [page|card]  tap the button, chip or list item of this id on the page (or the card) in view
  change ID VALUE [page|card] a tap on a stepper (VALUE, the number it makes it), a toggle (on or off) or page dots (the dot's number, from 0)
  swipe left|right      swipe across the page in view
  back                  the back gesture on the page in view
  shown page|card on|off the page or the card comes into view, or goes (a ring covering it, say); the add-on
                        is told of its page, and of its card nothing
  face STATE            the home face's state (screen.face): shown, preempted, night, off or unchosen (face.state)
  standin WHY [radar]   the weather page asked of the add-on (screen.standin): WHY is question or tap (page.show)
  standin hide          the stand-in page came down (page.hide)
  dismiss               swipe the card away (the add-on is told dismissed)
  close                 the name bar's way out: the page goes (absent while the add-on holds the screen)
  unhold                end the add-on's hold on the screen, as both volume buttons or the setup page do
  scene [page|card]     print the page's (or the card's) scene as it is now
  ha ENTITY[:ATTR] VALUE Home Assistant sends a state (or an attribute) the add-on reads (ha.state)
  actions on|off        whether Home Assistant lets the device perform actions (ha.call); on to start
  calls                 list every action the add-on asked Home Assistant to run
  quit                  stop serving`

// keyboard reads what to send the add-on, a line at a time.
func (d *fake) keyboard(in io.Reader, m catalog.Manifest) error {
	fmt.Fprintln(d.out, "type help for what the keyboard does")
	sc := bufio.NewScanner(in)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		verb, rest, _ := strings.Cut(line, " ")
		rest = strings.TrimSpace(rest)
		switch verb {
		case "":
		case "help":
			fmt.Fprintln(d.out, help)
		case "quit", "exit":
			return nil
		case "command", "press", "assistant":
			name, raw, _ := strings.Cut(rest, " ")
			var args map[string]any
			if raw != "" {
				if err := json.Unmarshal([]byte(raw), &args); err != nil {
					d.say("the arguments are a JSON object: %v", err)
					continue
				}
			}
			if verb == "assistant" {
				// On its own, as a device's turn goes on while a slow command runs.
				go d.assistant(name, args)
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			text, err := d.srv.Command(ctx, d.id, name, args, map[bool]string{true: "action", false: "button"}[verb == "command"], verb == "command")
			cancel()
			switch {
			case err != nil:
				d.say("%s %s: %v", verb, name, err)
			case verb == "command":
				d.say("Home Assistant is answered: %q", text)
			}
		case "entity", "push":
			id, raw, _ := strings.Cut(rest, " ")
			e, ok := addonapi.FindEntity(m.Entities, id)
			if !ok {
				d.say("the add-on declares no entity %q", id)
				continue
			}
			ev := addonapi.EntityCommand{ID: id, Press: verb == "push"}
			if verb == "entity" {
				if err := json.Unmarshal([]byte(raw), &ev.State); err != nil {
					d.say("the state is JSON: %v", err)
					continue
				}
				if e.Domain == addonapi.DomainText {
					// As the daemon does: text the entity could not hold never reaches the add-on.
					if err := e.CheckState(ev.State); err != nil {
						d.say("%v", err)
						continue
					}
				}
			}
			d.srv.EntityCommand(d.id, ev)
		case "settings":
			var v map[string]any
			if err := json.Unmarshal([]byte(rest), &v); err != nil {
				d.say("settings are a JSON object: %v", err)
				continue
			}
			d.mu.Lock()
			d.settings = v
			d.mu.Unlock()
			d.srv.Emit(d.id, addonapi.EventSettings, addonapi.Values{Values: v})
		case "test":
			v := d.Settings(d.id)
			if rest != "" {
				if err := json.Unmarshal([]byte(rest), &v); err != nil {
					d.say("settings are a JSON object: %v", err)
					continue
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			ok, why, err := d.srv.Test(ctx, d.id, v)
			cancel()
			switch {
			case err != nil:
				d.say("test: %v", err)
			case ok:
				d.say("the add-on says the settings work")
			default:
				d.say("the add-on says the settings do not work: %s", why)
			}
		case "media":
			d.mediaKeys(rest)
		case "radio":
			d.radioKeys(rest)
		case "camera":
			d.cameraKeys(rest)
		case "audio":
			d.audio.keys(rest)
		case "transport":
			d.say("transport %s: the add-on answered ok: %v", rest, d.srv.Transport(d.id, rest))
		case "voice":
			d.voiceKeys(rest)
		case "talk":
			d.talkKeys(rest)
		case "answer":
			d.answerKeys(rest)
		case "select", "unselect":
			d.wake.keys(verb, rest)
		case "weather":
			d.weatherKeys(rest)
		case "calendar":
			d.calendarKeys(rest)
		case "upload", "unupload", "uploads":
			d.uploadKeys(verb, rest, m)
		case "button", "nearmiss", "state", "alarm", "locale", "shutdown":
			d.deviceKeys(verb, rest)
		case "ha", "actions", "calls":
			d.ha.keys(verb, rest, m.HARead)
		case "tile", "touch", "change", "swipe", "back", "shown", "dismiss", "close", "unhold", "scene":
			d.screenKeys(verb, rest)
		case "face":
			d.faceKeys(rest)
		case "standin":
			d.standinKeys(rest)
		case "stop":
			d.mu.Lock()
			var rung []addonapi.TimerEvent
			for tid, ft := range d.timers {
				if ft.ringing {
					rung = append(rung, addonapi.TimerEvent{ID: tid, Name: ft.name, State: addonapi.TimerStopped})
					delete(d.timers, tid)
				}
			}
			d.mu.Unlock()
			for _, e := range rung {
				d.srv.Emit(d.id, addonapi.EventTimer, e)
			}
			d.say("stopped %d ringing", len(rung))
		default:
			d.say("no such command %q; type help", verb)
		}
	}
	slog.Debug("the keyboard closed")
	return sc.Err()
}
