// Package addonapi is the add-on API's wire protocol and a client for it: how a TECHO5 add-on talks to
// the daemon on the device it runs on (docs/addon-api.md). The daemon and the fake daemon for authors
// (cmd/techo5-addon-fake) speak it through the same definitions, as the deck and its agent share
// deckwire, so what an author tests against is what the device reads.
//
// The add-on dials the Unix socket named in TECHO5_ADDON_API. Every message either way is a 4-byte
// big-endian length and that many bytes of UTF-8 JSON, read strictly: a key the receiver does not know,
// one given twice or in another case, or anything after the value refuses the message. The first
// request is hello; after that the add-on sends requests and the daemon answers each by its id, and
// sends events of its own (a command to run, a timer that rang) whenever they happen.
//
// It uses only the standard library, so an add-on that imports it brings nothing else along.
package addonapi

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
)

// Version is the API level this package speaks, as addon.json's "api" and hello say it. Stage 2's
// screen adds ops and events to level 1 rather than changing any, so it is still 1: what an add-on may
// use of it is its capabilities, and the catalog's requires names "screen1" for a version with the
// screen capability, so a device that has no screen ops skips that version.
const Version = 1

// Levels are the catalog's names for what this package speaks: stage 1, stage 2's screen, and stage
// 3's voice.
const (
	LevelAPI1    = "api1"
	LevelScreen1 = "screen1"
	// LevelAudio1 is playing audio of its own (audio.play): audio.sock, as the panel's, for as long as
	// the add-on runs, on every device.
	LevelAudio1 = "audio1"
	// LevelNowPlaying1 is what an audio.play add-on plays shown on the device, with its buttons
	// (nowplaying.set and the transport event, nowplaying.go).
	LevelNowPlaying1 = "nowplaying1"
	// LevelVoice1 is stage 3's: the voice (voice.events, voice.transcripts) and Home Assistant reads
	// and calls (ha.read, ha.call).
	LevelVoice1 = "voice1"
	// LevelHold1 is holding the screen (screen.hold): an add-on keeping its page up, with touches
	// going only to it and swipes nowhere, when Home Assistant asks.
	LevelHold1 = "hold1"
	// LevelPanel1 is taking the whole panel (panel.take): an add-on drawing its own display server on
	// DRM or the framebuffer, receiving calibrated touches and Back, and streaming 48 kHz PCM audio
	// through the device's speaker.
	LevelPanel1 = "panel1"
	// LevelTmp1 is per-add-on memory scratch space (tmp_mb): a dedicated tmpfs mounted at
	// /run/techo5-addons/<id>/tmp (named in TECHO5_ADDON_TMP) while the add-on runs and unmounted when
	// it stops.
	LevelTmp1 = "tmp1"
	// LevelTurn1 is a look for the turn screen (turn.style): pictures the add-on gives once, which the
	// daemon plays during voice turns (turn.go).
	LevelTurn1 = "turn1"
	// LevelTurn2 extends turn.style packs with per-phase headings, word styling or picture-only mode,
	// installed font selection, and a pack frame rate overridden per phase (turn.go).
	LevelTurn2 = "turn2"
	// LevelPage1 is the page's options: a page on the whole screen (screen.full), and an add-on whose
	// tile is left out of the drawer's Add-ons tab (addon.json's "drawer": false).
	LevelPage1 = "page1"
	// LevelCard1 is the card's forms: a card set with "form": "line" (scene.set, FormLine), drawn as one
	// line by the clock. scene.set is sent at run time, so the catalog cannot infer it: a version whose
	// add-on sends one requires it beside screen1, and a device from before it skips that version.
	LevelCard1 = "card1"
	// LevelFetch1 is what a media.play may have its fetches say: referer and user_agent. media.play is
	// sent at run time, so the catalog cannot infer it: a version whose add-on sends either requires it,
	// and a device from before it skips that version.
	LevelFetch1 = "fetch1"
)

// EnvSocket names the environment variable the daemon gives an add-on the socket's path in.
const EnvSocket = "TECHO5_ADDON_API"

// EnvTmp names the environment variable the daemon gives an add-on its tmpfs scratch folder in when
// addon.json sets tmp_mb.
const EnvTmp = "TECHO5_ADDON_TMP"

// Limits, the same on both ends. Past one a request is answered too_large or rate_limited; an add-on
// that keeps on is disconnected for a minute.
const (
	// MaxMessage is the most a message may hold, its length prefix aside.
	MaxMessage = 64 << 10
	// MaxImageMessage is the most an image.put may hold: MaxImage bytes, base64 in JSON, and room for
	// the rest of the request. No other message may be longer than MaxMessage.
	MaxImageMessage = (MaxImage+2)/3*4 + 4<<10
	// Rate and Burst are the requests a second a connection may send, and how many it may send at
	// once after a quiet spell.
	Rate  = 20
	Burst = 40
	// MaxConns is how many connections one add-on may hold at once.
	MaxConns = 4
	// MaxOutstanding is how many requests of one connection may wait for their answers at once.
	MaxOutstanding = 64
	// MaxKeys is the most keys one object in a message may have.
	MaxKeys = 256
	// MaxNesting is how deeply objects and arrays may nest in a message. A scene nests two for each
	// level of blocks (a block and its children), so it is twice MaxSceneDepth and a little over.
	MaxNesting = 32
)

// Capabilities an add-on can be granted. Each is a line on the consent screen, pinned by
// the catalog, and checked on every request that needs it.
const (
	CapCommands  = "commands"
	CapEvents    = "events"
	CapSpeak     = "speak"
	CapSound     = "sound"
	CapTimers    = "timers"
	CapKeepAwake = "keepawake"
	CapSettings  = "settings"
	CapEntities  = "entities"
	CapMedia     = "media"
	// CapScreen is stage 2's ("screen1"): a page of the add-on's own under the Add-ons tab, and a small
	// card over the clock.
	CapScreen = "screen"
	// CapScreenHold ("hold1") lets the add-on hold the screen on its page when Home Assistant asks,
	// with touches going only to its page and swipes nowhere, until it lets go or the owner ends it
	// with the volume buttons or on the setup page; it is in bold, and needs CapScreen and a command
	// or a switch from Home Assistant.
	CapScreenHold = "screen.hold"
	// CapScreenFull ("page1") has the add-on's page drawn on the whole screen, without the name bar:
	// the daemon still draws the way out, a × over the scene in a corner, and a swipe down from the top
	// edge leaves as well. It needs CapScreen.
	CapScreenFull = "screen.full"
	// CapPanel ("panel1") lets the add-on take the whole display panel (DRM master or framebuffer) when
	// asked, receive calibrated touch and Back events while it holds it, and play 48 kHz stereo PCM
	// through the device's speaker; it is in bold, and needs CapScreen.
	CapPanel = "panel"
	// CapAudioPlay lets the add-on be an audio source: audio.sock beside its API socket, for as long as
	// it runs, takes the PCM CapPanel's does, without a screen. A connection is playback.
	CapAudioPlay = "audio.play"
	// CapNowPlaying ("nowplaying1") lets an audio.play add-on say what it plays, for Now Playing and the
	// sensors, and have the device's transport buttons sent to it. It needs CapAudioPlay.
	CapNowPlaying = "nowplaying"
	// CapVoiceEvents is stage 3's ("voice1"): when somebody talks to the device, as the screen's cue
	// follows it (voice events), never what is said. CapVoiceTranscripts adds the words heard and the
	// reply to them; it is a line of its own, in bold, and needs CapVoiceEvents.
	CapVoiceEvents      = "voice.events"
	CapVoiceTranscripts = "voice.transcripts"
	// CapHARead and CapHACall are stage 3's ("voice1"): reading the Home Assistant entities the add-on
	// lists, and asking Home Assistant to run the actions it lists (ha.go).
	CapHARead = "ha.read"
	CapHACall = "ha.call"
)

// CapTurnStyle ("turn1") lets the add-on give the device a look for its turn screen: pictures for
// each phase of a voice turn, given once, which the daemon plays (turn.go). It sees nothing of what is
// said; with CapVoiceEvents beside it, it knows when a turn happens as any such add-on does.
const CapTurnStyle = "turn.style"

// Capabilities is every capability this level knows, in the order the consent screen lists them.
var Capabilities = []string{CapCommands, CapAssistant, CapListenLonger, CapEvents, CapSpeak, CapSound, CapSoundUpload, CapSoundTone, CapVolumeSet, CapTimers, CapKeepAwake, CapSettings,
	CapEntities, CapMedia, CapRadioControl, CapAudioPlay, CapNowPlaying, CapScreen, CapScreenFull, CapScreenFace, CapScreenStandIn, CapScreenHold, CapPanel, CapVideoStream, CapTurnStyle, CapScreenSkin, CapVoiceEvents, CapVoiceTranscripts, CapAnswerEntities, CapAnswerControl, CapMicListen, CapWakeDetect, CapTalk, CapHARead, CapHACall, CapLibraryRead, CapCameraView, CapBLEConnect,
	CapButtons, CapButtonsClaim, CapDeviceState, CapAlarmsRead, CapWeatherRead, CapCalendarRead}

// Ops an add-on can ask for.
const (
	OpHello         = "hello"
	OpCommandReply  = "command.reply"
	OpEventFire     = "event.fire"
	OpSpeak         = "speak"
	OpSpeakCancel   = "speak.cancel"
	OpSoundPlay     = "sound.play"
	OpTimerStart    = "timer.start"
	OpTimerCancel   = "timer.cancel"
	OpTimerList     = "timer.list"
	OpAwakeHold     = "awake.hold"
	OpAwakeRenew    = "awake.renew"
	OpAwakeRelease  = "awake.release"
	OpSettingsGet   = "settings.get"
	OpSettingsReply = "settings.reply"
	OpEntitySet     = "entity.set"
	OpMediaPlay     = "media.play"
	OpMediaPause    = "media.pause"
	OpMediaResume   = "media.resume"
	OpMediaStop     = "media.stop"
	OpMediaStatus   = "media.status"

	// With the nowplaying capability (nowplaying.go).
	OpNowPlayingSet  = "nowplaying.set"
	OpTransportReply = "transport.reply"

	// Stage 2, with the screen capability (and screen.hold for hold/release).
	OpSceneSet      = "scene.set"
	OpScenePatch    = "scene.patch"
	OpScreenOpen    = "screen.open"
	OpScreenHold    = "screen.hold"
	OpScreenRelease = "screen.release"
	OpScreenClose   = "screen.close"
	OpCardClear     = "card.clear"
	OpImagePut      = "image.put"
	OpImageDrop     = "image.drop"

	// Direct panel handoff, with the panel capability.
	OpPanelTake    = "panel.take"
	OpPanelRelease = "panel.release"

	// Turn styles, with the turn.style capability (turn.go).
	OpTurnFrame = "turn.frame"
	OpTurnPack  = "turn.pack"
	OpTurnClear = "turn.clear"

	// Stage 3, with the voice.events capability.
	OpVoiceStatus = "voice.status"
	// Stage 3, with ha.read and ha.call.
	OpHAGet  = "ha.get"
	OpHACall = "ha.call"
)

// Events the daemon sends.
const (
	EventCommand       = "command"
	EventTransport     = "transport"
	EventTimer         = "timer"
	EventSettings      = "settings"
	EventSettingsTest  = "settings.test"
	EventEntityCommand = "entity.command"
	EventMediaState    = "media.state"
	// EventAudioState is whether the device holds an audio.play add-on's stream (AudioState).
	EventAudioState = "audio.state"

	// Stage 2, with the screen capability.
	EventTouch       = "touch"
	EventSwipe       = "swipe"
	EventBack        = "back"
	EventScreenState = "screen.state"
	EventChange      = "change"

	// Direct panel handoff, with the panel capability.
	EventPanelState = "panel.state"
	EventPanelTouch = "panel.touch"
	EventPanelKey   = "panel.key"
	EventPanelInput = "panel.input"

	// Stage 3, with the voice.events capability.
	EventVoice = "voice"
	// Stage 3, with ha.read.
	EventHAState = "ha.state"
)

// Error codes, a fixed set.
const (
	CodeBadRequest  = "bad_request"
	CodeDenied      = "denied"
	CodeUnknownOp   = "unknown_op"
	CodeTooLarge    = "too_large"
	CodeRateLimited = "rate_limited"
	CodeBusy        = "busy"
	CodeUnavailable = "unavailable"
	CodeInternal    = "internal"
	// CodeNotFound is a library path that is not there (library1), a radio station not on the list
	// (radio1), or a wake word id not registered by this add-on (wake1).
	CodeNotFound = "not_found"
)

// Request is what an add-on sends.
type Request struct {
	ID   uint64          `json:"id"`
	Op   string          `json:"op"`
	Args json.RawMessage `json:"args,omitempty"`
}

// Response is the daemon's answer to one request, by its id: a result, or an error.
type Response struct {
	ID     uint64          `json:"id"`
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *Error          `json:"error,omitempty"`
}

// Event is something the daemon tells an add-on of its own accord.
type Event struct {
	Event string          `json:"event"`
	Data  json.RawMessage `json:"data,omitempty"`
}

// Error is a refused request: one of the codes, and words for a log.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

// Errorf is an Error with the code given.
func Errorf(code, format string, a ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, a...)}
}

// CodeOf is the code of an error the daemon answered, or internal for any other.
func CodeOf(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return CodeInternal
}

// ErrTooLarge is a message whose length is more than the reader allows.
var ErrTooLarge = errors.New("addonapi: the message is larger than allowed")

// WriteFrame writes one message: its length, then it. Only an image.put may be longer than MaxMessage,
// which the reader checks; this refuses anything past MaxImageMessage.
func WriteFrame(w io.Writer, b []byte) error {
	if len(b) > MaxImageMessage {
		return ErrTooLarge
	}
	buf := make([]byte, 4+len(b))
	binary.BigEndian.PutUint32(buf, uint32(len(b)))
	copy(buf[4:], b)
	_, err := w.Write(buf)
	return err
}

// ReadHeader reads one message's length.
func ReadHeader(r io.Reader) (uint32, error) {
	var h [4]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint32(h[:]), nil
}

// ReadFrame reads one message of at most max bytes. One that says it is longer is not read: the
// caller is told ErrTooLarge and the length, and either skips that many bytes to carry on or hangs up.
func ReadFrame(r io.Reader, max int) ([]byte, uint32, error) {
	n, err := ReadHeader(r)
	if err != nil {
		return nil, 0, err
	}
	if int64(n) > int64(max) {
		return nil, n, ErrTooLarge
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return nil, n, err
	}
	return b, n, nil
}

// Marshal is v as a message's JSON. Nothing in the protocol needs HTML escaping, and a message is
// read by a program, so none is done.
func Marshal(v any) ([]byte, error) {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}

// Unmarshal reads a message strictly, as both ends do. Go's decoder takes the last of two keys with
// the same name, matches a key whatever its case, and skips one it has no field for: each lets one
// message say two things, so a key has to be lowercase ASCII, appear once in its object and name a
// field, and nothing may follow the value.
func Unmarshal(b []byte, v any) error {
	if err := checkKeys(b); err != nil {
		return err
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return err
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return errors.New("something follows the JSON value")
	}
	return nil
}

// keyPattern is every key the protocol has, and every name an add-on gives a command's argument, a
// setting or an entity: lowercase ASCII, digits and underscores. Go matches a key to a field with
// Unicode case folding, so a key outside ASCII (U+017F, the long s, folds to s) could name a field
// spelled otherwise.
var keyPattern = regexp.MustCompile(`^[a-z0-9_]+$`)

// checkKeys walks the tokens and refuses a key that is not lowercase ASCII, or one its object has
// already.
func checkKeys(b []byte) error {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	type frame struct {
		object bool
		keys   map[string]bool
		key    bool
	}
	var stack []*frame
	depth := 0
	for {
		t, err := d.Token()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		var top *frame
		if len(stack) > 0 {
			top = stack[len(stack)-1]
		}
		if top != nil && top.object && top.key && t != json.Delim('}') {
			k, ok := t.(string)
			if !ok {
				return errors.New("an object key is not a string")
			}
			// Lowercase ASCII only, so a key in another case is refused here and two alike are the same
			// string: a map finds them, where comparing each with every other grows with the square.
			if !keyPattern.MatchString(k) {
				return fmt.Errorf("the key %q is not lowercase ASCII letters, digits and underscores", k)
			}
			if top.keys[k] {
				return fmt.Errorf("the key %q is given twice in one object", k)
			}
			if len(top.keys) >= MaxKeys {
				return fmt.Errorf("an object has more than %d keys", MaxKeys)
			}
			top.keys[k] = true
			top.key = false
			continue
		}
		switch t {
		case json.Delim('{'), json.Delim('['):
			// Nesting deeper than a scene needs is no use to anything in the protocol, and costs the
			// reader for nothing.
			if depth++; depth > MaxNesting {
				return errors.New("nested too deeply")
			}
			stack = append(stack, &frame{object: t == json.Delim('{'), keys: map[string]bool{}, key: true})
			continue
		case json.Delim('}'), json.Delim(']'):
			depth--
			stack = stack[:len(stack)-1]
		}
		if len(stack) > 0 && stack[len(stack)-1].object {
			stack[len(stack)-1].key = true
		}
	}
}

// Hello is the first request's arguments: the API level the add-on was written for.
type Hello struct {
	API int `json:"api"`
}

// Welcome is the daemon's answer to hello.
type Welcome struct {
	API          int            `json:"api"`
	Addon        string         `json:"addon"`
	Capabilities []string       `json:"capabilities"`
	Device       Device         `json:"device"`
	Settings     map[string]any `json:"settings,omitempty"`
}

// Device is what an add-on is told about the device it runs on.
type Device struct {
	// Family is "show", "spot" or "dot"; Board the model's board ("cronos", "rook" and the rest).
	Family string `json:"family"`
	Board  string `json:"board,omitempty"`
	// Name is the device's own name, the one it announces; empty from a release that does not tell it.
	Name string `json:"name,omitempty"`
	// Width and Height are the screen's, in pixels; 0 on a device without one.
	Width  int `json:"width"`
	Height int `json:"height"`
	// Language is the screen's, as a BCP 47 tag ("en", "de").
	Language string `json:"language"`
	// Version is the TECHO5 release it runs.
	Version string `json:"version,omitempty"`
	// From stage 4 ("device1"): the IANA time zone the device keeps its clock in, its screen's 24-hour
	// clock setting, how it shows temperatures (UnitsF or UnitsC), and its screen's text size in percent
	// (100 without a screen). A device before stage 4 leaves them out; a locale event says them again
	// when one changes.
	TimeZone string `json:"time_zone,omitempty"`
	Clock24  bool   `json:"clock_24"`
	Units    string `json:"units,omitempty"`
	TextSize int    `json:"text_size,omitempty"`
}
