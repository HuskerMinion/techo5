package addonapi

import "time"

// Each op's arguments and result, and each event's data. A field left out of a request is its zero
// value; every field an op does not name is refused (Unmarshal).

// Limits of the ops.
const (
	// MaxSpeak is the most characters one speak may say, and MaxSpeakQueue how many of an add-on's
	// may wait to be said.
	MaxSpeak      = 400
	MaxSpeakQueue = 3
	// MaxEventData is the most an event.fire's data may come to, as JSON, and EventsPerSecond how
	// many an add-on may fire.
	MaxEventData    = 1024
	EventsPerSecond = 2
	// SoundsPerSecond is how many sounds an add-on may play.
	SoundsPerSecond = 1
	// MaxWAV and MaxWAVLength bound a sound from the add-on's own files: mono, 16-bit.
	MaxWAV       = 512 << 10
	MaxWAVLength = 5 * time.Second
	// MaxTimers is how many timers one add-on may have at once, and MaxTimer the longest one.
	MaxTimers = 8
	MaxTimer  = 24 * time.Hour
	// MaxAwake is the longest a keep-awake hold lasts before it is renewed, and MaxAwakeHolds how many
	// one add-on may hold.
	MaxAwake      = 30 * time.Minute
	MaxAwakeHolds = 4
	// MaxAnswer is the most a command's answer may say, which Home Assistant can speak; MaxTestAnswer
	// a settings test's.
	MaxAnswer     = 1024
	MaxTestAnswer = 200
	// EntitySetsPerSecond is how often one entity's state may be set, and StatesPerSecond how often
	// any of an add-on's may, all together. A state an entity already has is not counted.
	EntitySetsPerSecond = 5
	StatesPerSecond     = 5
	// TimerOpBurst and TimerOpEvery bound timer.start and timer.cancel together: that many at once,
	// then one every TimerOpEvery.
	TimerOpBurst = 8
	TimerOpEvery = 10 * time.Second
	// MediaPlayBurst and MediaPlayEvery bound media.play: that many at once, then one every
	// MediaPlayEvery.
	MediaPlayBurst = 3
	MediaPlayEvery = 30 * time.Second
	// MaxURL, MaxTitle and MaxMediaStartMs bound a media.play.
	MaxURL          = 2048
	MaxTitle        = 100
	MaxUserAgent    = 256
	MaxMediaStartMs = int64((24 * time.Hour) / time.Millisecond)
	// MediaPositionEvery is the most often a media.state event says only that the position moved:
	// a change of state is said at once (within MediaCoalesce), a playing track's position at most this
	// often.
	MediaPositionEvery = 10 * time.Second
	// MediaCoalesce is how long changes to an add-on's media are gathered before the latest is said, so
	// a burst of them (loading, playing, paused) costs one event: at most two a second, besides the one
	// end each media.play has.
	MediaCoalesce = 500 * time.Millisecond
)

// Sounds are the fixed set sound.play plays by name.
var Sounds = []string{"chime", "done", "error", "tick"}

// CommandReply answers a command event that asked for one (Call not 0).
type CommandReply struct {
	Call uint64 `json:"call"`
	OK   bool   `json:"ok"`
	// Text is what the command says back, which Home Assistant may speak; or, with OK false, why it
	// did not work.
	Text string `json:"text,omitempty"`
	// ListenSeconds asks the device to go on listening for this long, at most MaxListenSeconds, once this
	// answer has been said (CapListenLonger). It counts only in the answer to a command the assistant
	// called; anywhere else nothing is made of it.
	ListenSeconds int `json:"listen_seconds,omitempty"`
}

// Fire is event.fire: esphome.techo5_addon on Home Assistant's bus, with the add-on's id, name and
// data.
type Fire struct {
	Name string            `json:"name"`
	Data map[string]string `json:"data,omitempty"`
}

// Speak is speak: words for Home Assistant to say on this device.
type Speak struct {
	Text string `json:"text"`
}

// Queued is speak's answer: how many of the add-on's words wait to be said, these included.
type Queued struct {
	Queued int `json:"queued"`
}

// Dropped is speak.cancel's answer.
type Dropped struct {
	Dropped int `json:"dropped"`
}

// Sound is sound.play: one of Sounds by Name, a WAV among the add-on's extra files by File, or, with
// sound.upload (upload1), a sound the owner uploaded for it by Upload. Exactly one of the three.
type Sound struct {
	Name   string `json:"name,omitempty"`
	File   string `json:"file,omitempty"`
	Upload string `json:"upload,omitempty"`
}

// TimerStart is timer.start.
type TimerStart struct {
	Name    string  `json:"name"`
	Seconds float64 `json:"seconds"`
}

// TimerRef names one of the add-on's timers: timer.cancel's arguments, timer.start's answer.
type TimerRef struct {
	ID string `json:"id"`
}

// Timer is one of the add-on's timers, as timer.list lists it.
type Timer struct {
	ID      string  `json:"id"`
	Name    string  `json:"name"`
	Left    float64 `json:"left"`  // seconds
	Total   float64 `json:"total"` // seconds
	Running bool    `json:"running"`
}

// Timers is timer.list's answer.
type Timers struct {
	Timers []Timer `json:"timers"`
}

// AwakeHold is awake.hold's arguments; with Handle, awake.renew's.
type AwakeHold struct {
	Handle  string  `json:"handle,omitempty"`
	Seconds float64 `json:"seconds"`
}

// Awake is awake.hold's and awake.renew's answer: the handle, and when it runs out unless renewed.
type Awake struct {
	Handle string    `json:"handle"`
	Until  time.Time `json:"until"`
}

// AwakeRelease is awake.release.
type AwakeRelease struct {
	Handle string `json:"handle"`
}

// Values is an add-on's settings, by key: settings.get's answer and the settings event's data.
type Values struct {
	Values map[string]any `json:"values"`
}

// SettingsReply answers a settings.test event.
type SettingsReply struct {
	Call uint64 `json:"call"`
	OK   bool   `json:"ok"`
	// Text is why not, with OK false; shown on the card, at most MaxTestAnswer characters.
	Text string `json:"text,omitempty"`
}

// EntitySet is entity.set: one of the add-on's entities, by its id in addon.json, and its state.
type EntitySet struct {
	ID    string `json:"id"`
	State any    `json:"state"`
}

// Media kinds.
const (
	MediaVideo = "video"
	MediaAudio = "audio"
)

// MediaPlay is media.play: a video full screen, or audio on the speaker, from an http(s) address.
// StartMs, for a video with a length, begins playback that many milliseconds in (0..MaxMediaStartMs).
// Referer, for a video, is the page's address the request says it comes from, for a server that sends
// its streams only to its own pages, and UserAgent the program it says it is, for one that answers only
// those it knows; a version that sends either requires LevelFetch1 in the catalog.
type MediaPlay struct {
	URL       string `json:"url"`
	Kind      string `json:"kind"`
	Title     string `json:"title,omitempty"`
	StartMs   int64  `json:"start_ms,omitempty"`
	Referer   string `json:"referer,omitempty"`
	UserAgent string `json:"user_agent,omitempty"`
}

// MediaStarted is media.play's answer: the id the media.state events of what it started carry.
type MediaStarted struct {
	Media string `json:"media"`
}

// Media states a media.state event and media.status say.
const (
	// MediaIdle is media.status for an add-on that has started nothing since the daemon started.
	MediaIdle = "idle"
	// MediaBuffering is media started, or moved through, whose picture or sound has not arrived yet.
	MediaBuffering = "buffering"
	MediaPlaying   = "playing"
	MediaPaused    = "paused"
	// MediaStopped is media that is over, for the Reason given. Nothing follows it for that media.
	MediaStopped = "stopped"
)

// Reasons a media.state that says MediaStopped gives.
const (
	// MediaEnded is media that played to its end.
	MediaEnded = "ended"
	// MediaStoppedOnDevice is media stopped on the device: its Stop button, the stop word, Home
	// Assistant, the sleep timer, the Video switch turned off.
	MediaStoppedOnDevice = "device"
	// MediaReplaced is media something else was played in place of: the add-on's own next media.play,
	// or anything else, which the add-on is not told about.
	MediaReplaced = "replaced"
	// MediaError is media that could not be fetched or played.
	MediaError = "error"
	// MediaStoppedByAddon is media the add-on stopped itself (media.stop).
	MediaStoppedByAddon = "addon"
)

// AudioState is an audio.state event's data. Held is true while the device holds the audio.play
// add-on's stream (a call, other music, a turn with Music during a turn set to Pause): what is sent to
// audio.sock meanwhile is thrown away.
type AudioState struct {
	Held bool `json:"held"`
	// DelayMs is how long what the device has taken off audio.sock takes to be heard, the socket's own
	// contents not counted; 0 where the device does not say.
	DelayMs int `json:"delay_ms,omitempty"`
}

// MediaState is what media an add-on started is doing: a media.state event's data, and media.status's
// answer. It is only ever about media the add-on started itself.
type MediaState struct {
	// Media is media.play's id for it; empty with State idle.
	Media string `json:"media,omitempty"`
	// Kind is MediaVideo or MediaAudio.
	Kind  string `json:"kind,omitempty"`
	State string `json:"state"`
	// Reason is why, with State stopped.
	Reason string `json:"reason,omitempty"`
	// PositionMs is how far into it the device is, in milliseconds; DurationMs how long it is. Each is
	// left out when the device cannot tell: audio says no length, and a live stream none either.
	PositionMs *int64 `json:"position_ms,omitempty"`
	DurationMs *int64 `json:"duration_ms,omitempty"`
}

// Position is PositionMs as a duration, and whether it is known.
func (m MediaState) Position() (time.Duration, bool) { return msOf(m.PositionMs) }

// Duration is DurationMs as a duration, and whether it is known.
func (m MediaState) Duration() (time.Duration, bool) { return msOf(m.DurationMs) }

func msOf(p *int64) (time.Duration, bool) {
	if p == nil {
		return 0, false
	}
	return time.Duration(*p) * time.Millisecond, true
}

// Ms is d as a MediaState's milliseconds.
func Ms(d time.Duration) *int64 {
	v := d.Milliseconds()
	return &v
}

// None is the arguments of an op that takes none, and the result of one that says nothing.
type None struct{}

// CommandEvent is a command called from Home Assistant: by the addon_command action, which waits for
// a CommandReply when Call is not 0, or by the command's button; or by the device's voice assistant,
// which waits for one too.
type CommandEvent struct {
	Call    uint64         `json:"call,omitempty"`
	Command string         `json:"command"`
	Args    map[string]any `json:"args,omitempty"`
	// From is "action", "button" or "assistant" (FromAssistant).
	From string `json:"from"`
}

// Timer states a timer event carries.
const (
	TimerRinging  = "ringing"
	TimerStopped  = "stopped"
	TimerCanceled = "canceled"
)

// TimerEvent is one of the add-on's timers ringing, its ring stopped, or it canceled on the device.
// Quiet is a timer that ran out in quiet hours: it made no sound, and no "stopped" follows.
type TimerEvent struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	State string `json:"state"`
	Quiet bool   `json:"quiet,omitempty"`
}

// SettingsTest asks whether these values, the form's, work; answered with a SettingsReply.
type SettingsTest struct {
	Call   uint64         `json:"call"`
	Values map[string]any `json:"values"`
}

// EntityCommand is Home Assistant setting one of the add-on's entities: a switch turned, an option
// picked, a number set, a text written (State), or a button pressed (Press).
type EntityCommand struct {
	ID    string `json:"id"`
	State any    `json:"state,omitempty"`
	Press bool   `json:"press,omitempty"`
}

// Stage 2: the screen. Scenes and their blocks are in scene.go.

// SceneSet is scene.set: the whole scene for the add-on's page or its card (OnPage, OnCard). Form is
// the card's, how it is drawn (CardForms): FormLine for one line by the clock, none for the card it has
// always been. Its patches keep it. A device from before card forms refuses a scene.set with a form
// (bad_request), as it refuses any key it does not know.
type SceneSet struct {
	On    string `json:"on"`
	Form  string `json:"form,omitempty"`
	Scene Block  `json:"scene"`
}

// ScenePatch is scene.patch: the block of this id in the page's or the card's scene replaced by Block,
// which keeps the id, so a timer's chip or a ticked item does not send the whole page again.
type ScenePatch struct {
	On    string `json:"on"`
	ID    string `json:"id"`
	Block Block  `json:"block"`
}

// ImagePut is image.put: a JPEG, a PNG or a WebP under a name, which a scene's image block shows by that
// name (Block.Name). It is kept in RAM only, counted toward the add-on's MaxImageBudget, until
// image.drop, another put of the name, or the add-on's last connection closing.
type ImagePut struct {
	Name string `json:"name"`
	Data []byte `json:"data"`
}

// ImageDrop is image.drop: the image of that name let go. A scene that still shows it draws its place
// empty.
type ImageDrop struct {
	Name string `json:"name"`
}

// ImageBudget is the answer to image.put and image.drop: how much of the add-on's MaxImageBudget its
// images now take, in bytes as they are counted (ImageCost).
type ImageBudget struct {
	Used   int `json:"used"`
	Budget int `json:"budget"`
}

// TouchEvent is a tap on one of the add-on's buttons or chips, or on a list item with an id, by its id,
// on its page or its card.
type TouchEvent struct {
	ID string `json:"id"`
	On string `json:"on"`
}

// ChangeEvent is a tap that changed one of the add-on's blocks on the screen itself, by its id, on its page
// or its card, and what it made it (Value): a stepper's number (a float64, held to its range), a toggle's
// on or off (a bool), the dot of page dots now lit (a float64, a whole number from 0). The device shows it
// at once; the add-on may patch the block to set it otherwise, as it would any block.
type ChangeEvent struct {
	ID    string `json:"id"`
	On    string `json:"on"`
	Value any    `json:"value"`
}

// Number is a stepper's new number, or the dot of page dots now lit, and whether Value is one.
func (e ChangeEvent) Number() (float64, bool) {
	v, ok := e.Value.(float64)
	return v, ok
}

// Bool is a toggle's new state, and whether Value is one.
func (e ChangeEvent) Bool() (bool, bool) {
	v, ok := e.Value.(bool)
	return v, ok
}

// SwipeEvent is a swipe left or right across the add-on's page (SwipeLeft, SwipeRight). A swipe on the
// card is the daemon's: it puts the card away.
type SwipeEvent struct {
	Direction string `json:"direction"`
}

// ScreenStateEvent is the add-on's page coming into view or going out of it (Shown), whether it holds
// the screen on its page (Held, from screen.hold until screen.release, screen.close, or the owner
// ending the hold with the volume buttons or on the setup page), or its card swiped away by the owner
// (On is OnCard, Dismissed true): it is gone, and comes back only with the next scene.set for the card.
// Of the card nothing else is said, as when it is in view would tell an add-on when somebody is looking
// at the clock.
type ScreenStateEvent struct {
	On        string `json:"on"`
	Shown     bool   `json:"shown"`
	Held      bool   `json:"held,omitempty"`
	Dismissed bool   `json:"dismissed,omitempty"`
}

// Voice states, a voice event's State: the phases of a turn as the screen's cue follows them.
const (
	VoiceListening = "listening"
	VoiceThinking  = "thinking"
	VoiceReplying  = "replying"
	VoiceIdle      = "idle"
)

// MaxVoiceText is the most characters of the words heard, and of the reply, a voice event carries: as
// many as the device's own esphome.techo5_voice event gives Home Assistant.
const MaxVoiceText = 1000

// VoiceEvent is a voice event's data, and voice.status's answer: the phase the device's voice is in.
// Heard and Reply are only ever given to an add-on granted voice.transcripts, and only while the device
// sends Home Assistant the words too (its Send voice text switch); voice.status never has them. They are
// the turn's words so far: Heard once the words are known, Reply once the answer has come.
//
// In VoiceReplying, Audio is false (omitted on the wire) when Home Assistant hands over the answer and
// becomes true on a second VoiceReplying event the moment the first reply audio reaches the speaker,
// once per reply; if no audio ever arrives, the turn ends without Audio ever becoming true.
type VoiceEvent struct {
	State string `json:"state"`
	Heard string `json:"heard,omitempty"`
	Reply string `json:"reply,omitempty"`
	Audio bool   `json:"audio,omitempty"`
}

// Panel kinds, reasons, touch phases, and key names for direct panel handoff (panel.take).
const (
	PanelDRM   = "drm"
	PanelFBDev = "fbdev"

	PanelReasonAddon     = "addon"
	PanelReasonGesture   = "gesture"
	PanelReasonButtons   = "buttons"
	PanelReasonVoice     = "voice"
	PanelReasonPreempted = "preempted"
	PanelReasonDevice    = "device"

	PanelTouchDown   = "down"
	PanelTouchMove   = "move"
	PanelTouchUp     = "up"
	PanelTouchCancel = "cancel"

	PanelKeyBack = "back"

	PanelAudioRate     = 48000
	PanelAudioChannels = 2
)

// PanelLease is panel.take's answer: the panel the daemon handed over, its geometry and rotation into
// the device's upright frame, and the Unix stream socket in the add-on's folder that takes 48 kHz
// stereo S16_LE PCM through the device's speaker while the panel is held.
type PanelLease struct {
	Kind       string `json:"kind"`
	Device     string `json:"device"`
	RenderNode string `json:"render_node,omitempty"`
	Connector  string `json:"connector,omitempty"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
	// Rotation into the upright visible frame: for "drm", the Wayland wl_output transform (270 on
	// portrait Echo Show 5/8, 90 on Lenovo ThinkSmart View, 0 on landscape panels); for "fbdev", the
	// clockwise rotation in degrees (90 for Xorg Rotate "CW" on portrait Echo Show 5/8, 0 on Spot).
	Rotation    int          `json:"rotation"`
	AudioSocket string       `json:"audio_socket,omitempty"`
	AudioRate   int          `json:"audio_rate,omitempty"`
	AudioCh     int          `json:"audio_channels,omitempty"`
	SeatSocket  string       `json:"seat_socket,omitempty"`
	Inputs      []PanelInput `json:"inputs,omitempty"`
}

// PanelInput is a paired Bluetooth controller or keyboard event node lent to the add-on while it owns
// the panel.
type PanelInput struct {
	Path string `json:"path"`
	Name string `json:"name,omitempty"`
	Kind string `json:"kind,omitempty"`
}

// PanelInputs is panel.input: the full list of external input nodes currently lent to the add-on
// whenever a paired controller or keyboard connects or disconnects while the panel is held.
type PanelInputs struct {
	Inputs []PanelInput `json:"inputs"`
}

// PanelState is panel.state: whether the add-on owns the panel now, and when false, why it ended.
type PanelState struct {
	Active bool   `json:"active"`
	Reason string `json:"reason,omitempty"`
}

// PanelTouch is panel.touch: one finger's movement in the upright visible frame (0..VisibleW-1 by
// 0..VisibleH-1) while the add-on owns the panel. ID (0..9) identifies each simultaneous finger from
// "down" through "up" or "cancel" (0 for a single finger).
type PanelTouch struct {
	ID    int    `json:"id"`
	Phase string `json:"phase"`
	X     int    `json:"x"`
	Y     int    `json:"y"`
}

// PanelKey is panel.key: a hardware button mapped for the add-on while it owns the panel ("back" on a
// short tap of the Action button).
type PanelKey struct {
	Key string `json:"key"`
}
