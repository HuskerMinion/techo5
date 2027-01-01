// Package addonhost is the device's side of the add-on API (docs/addon-api.md): the server for each
// running add-on's socket (pkg/addonapi/serve), and what each request does here. Commands reach an
// add-on from Home Assistant (the addon_command action and a button per command); its words are said
// by Home Assistant's announce on this device, as a reminder's are; its timers are the device's own;
// its keep-awake holds keep the screen in use; its settings are drawn on its card on the setup page;
// its entities are made in Home Assistant under its id; it can play a video or audio here; and it can
// be told when somebody talks to the device (and, granted transcripts, what was said).
//
// Nothing here is a device setting. What an add-on adds comes with it and goes with it.
package addonhost

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addons"
	"github.com/HuskerMinion/techo5/echod/internal/feature/hastate"
	"github.com/HuskerMinion/techo5/echod/internal/feature/libraries"
	"github.com/HuskerMinion/techo5/echod/internal/feature/timer"
	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/buttons"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi/serve"
)

func init() {
	if !addons.Here {
		return
	}
	// After the add-ons' update entities (Order 98): the entity list is read in this order, so should an
	// add-on's entity have the key of another add-on's update entity, the add-on's entity is the one
	// left out (api.addEach), never the update entity the owner relies on.
	component.Register(component.Network, Get(), component.Order(99))
}

// Host is the add-on API on this device. There is one (Get); tests make their own.
type Host struct {
	srv      *serve.Server
	settings *settingsStore
	dev      *device
	ha       *haLink

	// grants is the installed add-ons that speak the API (addons.Manager.APIGrants), names their
	// names, for the entities, and icons the icons their catalog entries give them, for the screen
	// (ScreenTiles): variables, so tests need no supervisor.
	grants func() []addons.APIGrant
	names  func() map[string]string
	icons  func() map[string]string
	// noDrawer is the add-ons whose addon.json leaves their tile out of the drawer ("drawer": false).
	noDrawer func() map[string]bool
	// loaded reports whether the supervisor has finished reading installed add-ons from disk.
	loaded func() bool

	mu            sync.Mutex
	entities      map[string]*addonEntities // by add-on id
	tracks        map[string]*track         // what each audio.play add-on says it plays (nowplaying.go)
	releasedCombo time.Time                 // when the last volume-combo press ended a screen hold

	turnMu     sync.Mutex
	turnScreen TurnSink // the display's side of add-on looks, where there is a screen (SetTurn)

	watch deviceWatch // stage 4's looks at the device (device1.go)
	mic   hostMic     // room audio tap and Home Assistant sensor (mic.go)
	wake  *hostWake   // add-on wake words (wake.go)

	answers *answers // the entities an answer is about (answer.go)

	camera *deviceCamera // the camera viewer (camera.go); nil without a screen
}

var (
	once   sync.Once
	shared *Host
)

// Get is the device's add-on API.
func Get() *Host {
	once.Do(func() {
		f := addons.Get()
		shared = newHost(serve.DefaultDir, func() string { return addons.Root }, f.InstalledUID, &device{})
		shared.grants = f.APIGrants
		shared.names = func() map[string]string {
			out := map[string]string{}
			for _, s := range f.Installed() {
				out[s.ID] = s.Name
			}
			return out
		}
		shared.icons = func() map[string]string {
			out := map[string]string{}
			for _, s := range f.Installed() {
				if s.Icon != "" {
					out[s.ID] = s.Icon
				}
			}
			return out
		}
		shared.noDrawer = func() map[string]bool {
			out := map[string]bool{}
			for _, s := range f.Installed() {
				if s.NoDrawer {
					out[s.ID] = true
				}
			}
			return out
		}
		shared.loaded = f.Loaded
		f.SetAPI(shared)
		// Add-ons' looks: the ring's side here, the screen's given by the display (SetTurn).
		shared.startTurn()
		// Add-ons' tone filters (sound1, #927), available on every device (Shows, Spot and Dots).
		shared.startTone()
		shared.startVolume()
		// Add-ons read the device's forecast (weather1) and calendar (calendar1), on every device.
		shared.startWeather()
		shared.startCalendar()
		// Add-ons' room audio (mic1), available on every device with microphones (Shows, Spot and Dots).
		shared.startMic()
		// Add-ons' wake words (wake1), available on every device with microphones (Shows, Spot and Dots).
		shared.startWake()
		// Add-ons that answer a wake word (talk1), alike.
		shared.startTalk()
		// Bluetooth LE devices (ble1), on every device with the Bluetooth proxy's radio.
		shared.startBLE()
		// Libraries (library1), on the Shows and the Spot: the owner's folders, by add-on and use.
		if hasScreen() {
			lib := libraries.Get()
			// Kept files get a read-only view only the add-on's own group (gid = its uid) can open.
			lib.SetGIDOf(func(id string) (uint32, bool) {
				g, ok := f.APIGrantOf(id)
				return g.UID, ok && g.UID != 0
			})
			shared.srv.SetLibrary(lib)
			lib.SetOnStateChange(func(id string, _ addonapi.LibraryStatus) { shared.srv.LibraryChanged(id) })
			// Built-in radio (radio1), on the Shows and the Spot (the devices with a Radio page).
			shared.startRadio()
			// The camera viewer (camera1), with the cameras the owner ticks for each add-on.
			shared.startCamera()
		}
		// The device's voice, for the add-ons granted voice.events: once, for the one host that serves.
		voice.Changed.Listen(shared.voiceChanged)
		// Both volume buttons held together end an add-on's hold on the screen, and a short tap on
		// Action sends Back to an add-on that owns the panel.
		buttons.Claim(shared.actionClaimed)
		// Presses of the action button an add-on claimed (claim1).
		shared.startClaims()
		buttons.Get().Events.Listen(shared.buttonEvent)
		// Stage 4: turns, near misses, buttons, the device's state, its alarms, its locale, reboots.
		shared.startDevice()
	})
	return shared
}

// audioIdle is how long an audio.play add-on's stream may send nothing before the speaker is given
// back: a paused player that keeps audio.sock open must not keep what it displaced suspended.
const audioIdle = 3 * time.Second

// audioDelay is how long what an audio.play add-on's stream has been read takes to be heard: the add-on
// audio ring, the speaker's own buffers and what the path adds after them.
func audioDelay() time.Duration {
	return panelRingFrames*time.Second/speaker.Rate + speaker.OutputLatency + speaker.Get().LateBy()
}

func newHost(dir string, root func() string, allowed func(uint32) bool, d *device) *Host {
	h := &Host{settings: &settingsStore{root: root}, dev: d, entities: map[string]*addonEntities{}, tracks: map[string]*track{},
		grants: func() []addons.APIGrant { return nil }, names: func() map[string]string { return nil },
		icons: func() map[string]string { return nil }, noDrawer: func() map[string]bool { return nil }}
	d.host = h
	h.srv = serve.New(dir, d, allowed)
	h.srv.FetchImage = fetchImage
	// Not silenced in quiet hours, unlike a panel's: the night volume holds it, as it does music.
	h.srv.Audio = func(ctx context.Context, id string, r io.Reader, held func(bool)) {
		pa := newPanelAudio(nil)
		pa.tell, pa.track = held, h.track(id)
		pa.run(ctx, r, audioIdle)
	}
	h.srv.AudioDelay = audioDelay
	// Not on the write loop, which emits: telling an add-on writes to its socket.
	speaker.Get().OnLate.Listen(func(struct{}) { go h.srv.AudioDelayChanged() })
	h.ha = newHALink()
	h.srv.HA = h.ha
	h.answers = h.newAnswers()
	h.srv.AnswerControl = h.answers.control
	timer.Get().Owned.Listen(h.timerEvent)
	hastate.Get().Changed.Listen(func(u hastate.Update) { h.srv.HAChanged(u.Entity, u.Attribute, u.Value) })
	component.Subscribed.Listen(func(struct{}) { h.ha.subscribed() })
	return h
}

func (h *Host) Name() string { return "add-on API" }

// The supervisor's half (addons.API).

// Open makes an add-on's socket, granting it what its manifest uses and the owner agreed to, and
// prepares its entities first so an entity.set sent right after hello lands on them before Home
// Assistant reconnects to list them.
func (h *Host) Open(g addons.APIGrant) (string, error) {
	h.ensureEntities(g)
	path, err := h.srv.Open(serveGrant(g))
	if err == nil {
		h.notifyScreenGrants(g)
	}
	return path, err
}

// Serve serves the API to an add-on over one stream instead of a socket, as the Panel's wasm host
// bridges a module's standard input and output: the grant is prepared as Open prepares one, and the
// stream is served until it ends — which is when the module exits. Identity is the module this
// host started: there is no socket for anything else to connect to, and a sandboxed module has no
// way to name one. The screen's notices go out before the stream is served, since ServePipe blocks
// until the add-on is gone; a grant a stream cannot carry (serve.ErrStreamCaps) is refused by
// ServePipe before anything is registered, and the notice costs nothing.
func (h *Host) Serve(g addons.APIGrant, rw io.ReadWriteCloser) error {
	h.ensureEntities(g)
	h.notifyScreenGrants(g)
	return h.srv.ServePipe(serveGrant(g), rw)
}

// notifyScreenGrants is what the screen re-reads once an add-on that draws has been granted the API:
// the turn styles to offer, the skins, the faces, and the add-ons standing in for pages.
func (h *Host) notifyScreenGrants(g addons.APIGrant) {
	if has(g.Capabilities(), addonapi.CapTurnStyle) {
		h.notifyTurnStyles()
	}
	if has(g.Capabilities(), addonapi.CapScreenSkin) {
		SkinsChanged.Emit(struct{}{})
	}
	if has(g.Capabilities(), addonapi.CapScreenFace) {
		FacesChanged.Emit(struct{}{})
	}
	if has(g.Capabilities(), addonapi.CapScreenStandIn) {
		StandInsChanged.Emit(struct{}{})
	}
}

// serveGrant is an installed add-on as the API serves it.
func serveGrant(g addons.APIGrant) serve.Grant {
	return serve.Grant{ID: g.ID, UID: g.UID, Caps: screenCaps(g.Capabilities()), Commands: g.Man.Commands,
		Assistant: assistantCommands(g),
		Entities:  g.Man.Entities, Settings: g.Man.Settings, Files: g.Man.Files, BinDir: g.BinDir,
		UploadsDir: g.UploadsDir,
		HARead:     haReads(g), HACall: haCalls(g), BLE: bleNames(g), Libraries: g.Man.Libraries, Levels: g.Requires,
		FaceTime: g.Man.Face != nil && g.Man.Face.Time, Looks: g.Man.Looks, StandsIn: g.Man.StandsIn}
}

// Close takes an add-on's socket away as it stops: its connections and keep-awake holds go with it.
func (h *Host) Close(id string) { h.srv.Close(id) }

// Updated is an add-on update that has committed (after its trial passed, or while stopped). If
// the new version no longer holds wake.detect, any saved wake word slots owned by it are cleared; if it
// no longer holds sound.upload, the sounds uploaded for it are deleted; if it no longer holds camera.view,
// the cameras ticked for it are taken away; if it no longer holds listen.longer, how long it may is forgotten;
// if it no longer holds talk, the wake words it answered go back to the assistant.
func (h *Host) Updated(g addons.APIGrant) {
	if !has(g.Capabilities(), addonapi.CapWakeDetect) {
		h.wakeClearSaved(g.ID)
	}
	if !has(g.Capabilities(), addonapi.CapCameraView) {
		h.cameraForget(g.ID)
	}
	if !has(g.Capabilities(), addonapi.CapListenLonger) {
		listenForget(g.ID)
	}
	if !has(g.Capabilities(), addonapi.CapTalk) {
		talkForget(g.ID)
	}
	h.dropUploads(g)
}

// Removed is an add-on gone from the device: its timers are canceled, and what it played stopped, and
// its entities are not made again (Home Assistant reads the list again on the reconnect the removal
// asks for).
func (h *Host) Removed(id string) {
	h.srv.Close(id)
	h.wakeClearSaved(id)
	if n := timer.Get().CancelAllOwned(id); n > 0 {
		slog.Info("addonhost: a removed add-on's timers were canceled", "addon", id, "count", n)
	}
	h.dev.forget(id)
	h.mu.Lock()
	delete(h.entities, id)
	h.mu.Unlock()
	h.dropTrack(id)
	h.cameraForget(id)
	listenForget(id)
	talkForget(id)
	if hasScreen() {
		// Its folders are the owner's choice for it alone: a later install starts without them.
		if err := libraries.Get().UnassignAddon(id); err != nil {
			slog.Warn("addonhost: a removed add-on's library folders could not be let go", "addon", id, "err", err)
		}
	}
	h.notifyTurnStyles()
	FacesChanged.Emit(struct{}{})
}

// timerEvent tells an add-on what became of its timer.
func (h *Host) timerEvent(e timer.OwnedEvent) {
	h.srv.Emit(e.Owner, addonapi.EventTimer, addonapi.TimerEvent{ID: e.ID, Name: e.Name, State: e.State, Quiet: e.Quiet})
}

// Banned is until when an add-on is disconnected for going past its limits, for its card.
func (h *Host) Banned(id string) (time.Time, bool) { return h.srv.Banned(id) }

// Connected is whether the add-on is connected to the API now, for its card.
func (h *Host) Connected(id string) bool { return h.srv.Connected(id) > 0 }

// grant is an installed add-on's grant, when it speaks the API.
func (h *Host) grant(id string) (addons.APIGrant, bool) {
	for _, g := range h.grants() {
		if g.ID == id {
			return g, true
		}
	}
	return addons.APIGrant{}, false
}

// Settings is an add-on's settings schema and its values as saved, when it was granted settings. A
// secret's value is in it: the caller that draws a form must never put one back in the page.
func (h *Host) Settings(id string) (*addonapi.Settings, map[string]any, bool) {
	g, ok := h.grant(id)
	if !ok || g.Man.Settings == nil || !has(g.Capabilities(), addonapi.CapSettings) {
		return nil, nil, false
	}
	return g.Man.Settings, h.settings.load(g.Dir, id, g.Man.Settings), true
}

func has(caps []string, c string) bool {
	for _, x := range caps {
		if x == c {
			return true
		}
	}
	return false
}

// SaveSettings saves the settings in a setup page form, writing only when they changed, and tells the
// add-on the new values when they did.
func (h *Host) SaveSettings(id string, form func(string) string) (bool, error) {
	schema, saved, ok := h.Settings(id)
	if !ok {
		return false, fmt.Errorf("%s has no settings", id)
	}
	values, err := fromForm(schema, form, saved)
	if err != nil {
		return false, err
	}
	g, _ := h.grant(id) // Settings said it is there: its folder is where its settings go
	changed, err := h.settings.save(g.Dir, id, values)
	if err != nil || !changed {
		return changed, err
	}
	slog.Info("addonhost: an add-on's settings were changed on the setup page", "addon", id)
	h.srv.Emit(id, addonapi.EventSettings, addonapi.Values{Values: values})
	return true, nil
}

// testWait is how long Test waits for the add-on's answer.
var testWait = 10 * time.Second

// TestSettings asks the add-on whether the settings in the form work, without saving them: ok, or its
// words for why not.
func (h *Host) TestSettings(ctx context.Context, id string, form func(string) string) (bool, string, error) {
	schema, saved, ok := h.Settings(id)
	if !ok {
		return false, "", fmt.Errorf("%s has no settings", id)
	}
	values, err := fromForm(schema, form, saved)
	if err != nil {
		return false, "", err
	}
	ctx, cancel := context.WithTimeout(ctx, testWait)
	defer cancel()
	return h.srv.Test(ctx, id, values)
}

// commandWait is how long the addon_command action waits for an add-on's answer. It runs on Home
// Assistant's connection, which waits with it, so an add-on is held to a few seconds: what it says
// back is meant to be said at once ("Step two: stir"), not fetched slowly.
var commandWait = 4 * time.Second

// Command calls an add-on's command from Home Assistant and waits for its answer.
func (h *Host) Command(id, name, args string) (string, error) {
	var a map[string]any
	if args != "" {
		if err := addonapi.Unmarshal([]byte(args), &a); err != nil {
			return "", fmt.Errorf("addon_command: args is a JSON object of the command's arguments: %v", err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), commandWait)
	defer cancel()
	return h.srv.Command(ctx, id, name, a, "action", true)
}

// SetScreenSize is the screen's size, which hello tells an add-on; the display sets it as it opens.
func SetScreenSize(w, h int) {
	screenMu.Lock()
	screenW, screenH = w, h
	screenMu.Unlock()
}

var (
	screenMu         sync.Mutex
	screenW, screenH int
)

// language is the screen's, as hello says it.
func language() string {
	if l := config.Get().Screen.Language; l != "" {
		return l
	}
	return "en"
}

// asAPIError keeps an error the device returned for a request as one of the API's codes, or makes it
// one: words for the add-on's log, never more of the device than that.
func asAPIError(code string, err error) error {
	if err == nil {
		return nil
	}
	var e *addonapi.Error
	if errors.As(err, &e) {
		return e
	}
	return addonapi.Errorf(code, "%v", err)
}

// logCommand says a command from Home Assistant was not carried out.
func logCommand(id, cmd string, err error) {
	slog.Info("addonhost: a command from Home Assistant was not carried out", "addon", id, "command", cmd, "err", err)
}
