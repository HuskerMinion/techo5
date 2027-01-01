// Package voice is a turn: hearing a wake word, listening, waiting for an answer and playing it.
//
// Two halves. The conversation is a state machine on its own goroutine, so a button press, a pipeline
// event and a timeout cannot race each other. Around it sits the voice satellite, which is what Home
// Assistant talks to.
//
// Nothing here has an entity: a turn is not a setting and not a reading.
package voice

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"
	"github.com/ygelfand/go-esphome-device/api"
	"google.golang.org/protobuf/proto"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/announce"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/feature/mute"
	"github.com/HuskerMinion/techo5/echod/internal/feature/phone"
	"github.com/HuskerMinion/techo5/echod/internal/feature/ring"
	"github.com/HuskerMinion/techo5/echod/internal/feature/timer"
	"github.com/HuskerMinion/techo5/echod/internal/feature/video"
	"github.com/HuskerMinion/techo5/echod/internal/feature/wakeword"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/buttons"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/led"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
)

func init() {
	component.Register(component.Device, Get(), component.Order(30))
}

// featureWakeWordAudio is ESPHome's VOICE_ASSISTANT_FEATURE_WAKE_WORD_AUDIO (1 << 7), which the
// protocol library this is built on predates: it tells Home Assistant this satellite can send wake
// word audio ahead of the command when asked (wakeaudio.go).
const featureWakeWordAudio = esphome.VoiceFeature(1 << 7)

// Features is what the device claims it can do with a voice pipeline. Announce and
// StartConversation go together and both need a media player, which this device has. Multichannel
// audio is a turn's microphones on two channels, leveled and as heard, for Home Assistant to choose
// between by what its speech-to-text prefers (assist.go). Wake word audio sends the audio leading up
// to a local wake word ahead of the command when Home Assistant asks for it (wakeaudio.go).
const Features = esphome.DefaultVoiceFeatures |
	esphome.FeatureSpeaker |
	esphome.FeatureAnnounce |
	esphome.FeatureStartConversation |
	esphome.FeatureTimers |
	esphome.FeatureMultiChannelAudio |
	featureWakeWordAudio

// FeaturesFor is Features as offered to Home Assistant: without the speaker flag, unless streamed asks
// for replies over the API.
//
// The speaker flag is what has Home Assistant stream the reply over the API, and with it Home Assistant
// also makes the reply as 16 kHz mono WAV, whatever the device's media player asks for (#715): the band
// of a telephone, on this speaker as on a better one in another room. Without the flag Home Assistant
// makes the reply in the media player's announcement format (media.FormatsFor), the card's full rate,
// and says where it is at TTS_END. A reply sent elsewhere has only ever used that url; one played here
// is fetched from it and plays at that rate, as an announcement does (#858). Fetching starts as soon as
// the url comes, which is before the speech is all made (Home Assistant serves it as it is written), so
// a reply starts no later than a streamed one, which waited for its cushion. Announcements, starting a
// conversation and timers do not depend on the flag.
//
// streamed is the exception: a device that could not fetch a reply from its url (urlUnreachable)
// asks for the stream again, which reaches it over the connection it already has.
func FeaturesFor(streamed bool) esphome.VoiceFeature {
	if streamed {
		return Features
	}
	return Features &^ esphome.FeatureSpeaker
}

// urlUnreachable is a reply this device could not fetch from the url Home Assistant gave for it: its
// internal url not reachable from here, or a certificate refused. Until the device restarts, it asks
// for replies over the API instead (Offer), as falling back to Streamed did when that setting was the
// stream. It is not saved: a fixed address is tried again after a restart, which costs one reply if it
// is still broken, rather than the device keeping the poorer replies for good.
var urlUnreachable atomic.Bool

// askReconnect has Home Assistant connect again once the device is idle; a test has its own.
var askReconnect = func() { wakeword.ReconnectWhenIdle() }

// reconnectNow does it at once if the device is idle; a test has its own.
var reconnectNow = func() { wakeword.ReconnectNow() }

// replyURLFailed is a reply fetched from its url once it was written that failed before any audio:
// replies are asked for over the API from the next connection, which is had once the device is idle.
// Once until restart. Where replies play on another player, the stream would not reach it and is not
// asked for (Wanted).
func replyURLFailed(slot int) {
	if urlUnreachable.Swap(true) {
		return
	}
	slog.Warn("the reply could not be fetched from Home Assistant; asking for replies over the API until restart",
		"slot", slot+1)
	if Wanted()&esphome.FeatureSpeaker != 0 {
		askReconnect()
	}
}

// streamed is whether the connection being served was offered the speaker (FeaturesFor), so Home
// Assistant streams replies over the API on it as well as giving their url. The zero value is the
// device's usual offer, without it.
var streamed atomic.Bool

// Wanted is the voice features the device would offer a connection now: the speaker only where a
// reply's url could not be fetched and replies play here.
func Wanted() esphome.VoiceFeature {
	return FeaturesFor(urlUnreachable.Load() && !config.Get().Brain.RepliesElsewhere())
}

// Offer is the voice features to tell the next connection about (Wanted). Home Assistant reads them
// once per connection, so they are worked out afresh for each one, and what was offered is kept: until
// the reconnect that follows a change, a turn goes by what this connection was told (streamedReplies).
func Offer() esphome.VoiceFeature {
	f := Wanted()
	streamed.Store(f&esphome.FeatureSpeaker != 0)
	return f
}

// streamedReplies is whether Home Assistant is streaming replies over the API on this connection.
func streamedReplies() bool { return streamed.Load() }

type Voice struct {
	vs        *esphome.VoiceSatellite
	turn      *conversation
	effect    *esphome.Action
	wakeCalls wakeCallSelects // Call on wake word (wakecall_select.go)

	// wakeSelectMu serializes owner wake word selections (OnSetActiveWakeWords and ChooseWakeWord)
	// against detect.ReconcileAddonWords so a reconcile cannot interleave between load() and the
	// state.json save and leave running slots desynced from saved slots.
	wakeSelectMu sync.Mutex
	wakeLoad     func([]string) []string
	wakeSelected func()
}

var (
	once   sync.Once
	shared *Voice
)

func Get() *Voice {
	once.Do(func() { shared = build() })
	return shared
}

// owner is asked whether the press of the action button happening now belongs to something other
// than the assistant. It is registered rather than called for, because the only thing that owns a
// press — the setup page, which a press on the device lets a browser into — sits above this package
// and cannot be imported from here.
var owner struct {
	mu sync.Mutex
	fn func() bool
}

// OwnsPress registers something that may own a press of the action button. While it says it does,
// the press starts no turn: on a device with no screen the press that answers the setup page arrives
// here as an ordinary tap, and there is nothing else to tell the button apart.
func OwnsPress(fn func() bool) {
	owner.mu.Lock()
	defer owner.mu.Unlock()
	owner.fn = fn
}

// PressOwned is whether a press of the action button now would be somebody else's (OwnsPress): the
// setup page, a house word or first run waiting for one. An add-on's claim on the button stands back
// for it (addonhost).
func PressOwned() bool { return pressOwned() }

// pressOwned is whether the press now being handled is somebody else's.
func pressOwned() bool {
	owner.mu.Lock()
	fn := owner.fn
	owner.mu.Unlock()
	return fn != nil && fn()
}

// build makes the satellite and the conversation together: the satellite's callbacks are the
// conversation's inputs, and the conversation answers back through it.
//
// What the device can hear is not stored — it is worked out on every configuration request, because
// models arrive and are deleted while the device runs.
func build() *Voice {
	ours := wake.Lib().AssistantModels()
	active := activeWakeWords(ours, wakeword.Slots)

	v := &Voice{
		vs: &esphome.VoiceSatellite{
			ActiveWakeWords:     active,
			MaxActiveWakeWords:  wakeword.Slots,
			OnExternalWakeWords: wakeword.Answer,
		},
	}
	v.turn = newConversation(v.vs)
	ring.Answers(func() bool { return hearing(v.turn.Phase()) })
	v.turn.words.Store(&active)
	slog.Info("wake words", "ours", len(ours), "active", active)
	warnRepeatedWord()

	v.vs.OnTimer = timer.Get().Event
	v.vs.OnSubscribed = func(subscribed bool) {
		if subscribed {
			timer.Get().Keep()
		} else {
			timer.Get().ForgetAfter(timer.ForgetGrace)
		}
		v.turn.post(event{kind: evWatch})
	}
	// A stream to Home Assistant stops the moment the microphones are cut, not at the next look.
	mute.Get().Changed.Listen(func(bool) { v.turn.post(event{kind: evWatch}) })
	// A call taking the microphones is seen at once, not at the next tick, so the wake word audio sent
	// after it starts from its end (busyAt).
	phone.Get().Changed.Listen(func(phone.State) { v.turn.post(event{kind: evWatch}) })

	// A recorded announcement asked for right after this device spoke a reply or an announcement
	// starts where the speech ended, with no tone of its own (#970). announce cannot import this
	// package, so it is handed the answer.
	announce.SetQuietSince(v.QuietSince)

	wakeword.Requested.Listen(func(slot int) { v.request(slot) })
	wakeword.CancelRequested.Listen(func(struct{}) { v.CancelRequest() })

	// The action button is the only one where a hold means something different from a press, and what
	// it means is the conversation's to decide. The other buttons are somebody else's listeners.
	buttons.Get().Events.Listen(func(e buttons.Event) {
		// A press something else has taken for the while (buttons.Claim: the sign-in on a Dot) is not
		// the assistant's.
		if e.Name != buttons.Action || buttons.Claimed(e) {
			return
		}
		switch e.Kind {
		case buttons.Tap:
			// The press may not be the assistant's at all: the setup page lets a browser in on a press on
			// the device, and on a device with no screen there is nothing else to say so. A press meant
			// for a settings page must not put the microphone on the network.
			if pressOwned() {
				return
			}
			v.Action()
		case buttons.Hold:
			v.ActionHold()
		case buttons.LongHold:
			// Held on past the second assistant, to something else (Bluetooth pairing on the Dot): the
			// turn the hold started on the way is not what was wanted.
			if v.turn.Busy() {
				v.turn.Cancel()
			}
		}
	})
	return v
}

func (v *Voice) Name() string { return "conversation" }

// QuietSince is when the room was last clear of this device's own speech, which is a reply or an
// announcement from Home Assistant and nothing else that sounds (not a ring, a timer, a chime or the
// failure tone): now while one is still playing, the end of it plus what the speaker and the room
// still carry afterwards (#960's rule, which can be a moment ahead of now), and zero if none has
// been spoken since the daemon started. The microphones' history from that time on has none of the
// speech in it. It is safe to call from any goroutine.
func (v *Voice) QuietSince() time.Time { return v.turn.spokeSince() }

// Actions is voice_effect (ShowEffect).
func (v *Voice) Actions() []*esphome.Action {
	if v.effect == nil {
		v.effect = &esphome.Action{
			Name: "voice_effect",
			Args: []esphome.Arg{{Name: "effect", Type: esphome.ArgString}},
			Run: func(c esphome.Call) (any, error) {
				return nil, v.ShowEffect(strings.TrimSpace(c.String("effect")))
			},
		}
	}
	return []*esphome.Action{v.effect}
}

// ShowEffect puts the effect named name on the ring for the step the running request is in, for an
// automation to say what the request is waiting on: another speech-to-text taking over, a slow
// answer. None turns the ring off for it, and Default (or nothing) goes back to the step's own
// setting. It is the request's, not a setting: nothing is saved, and the next step, or the next
// request, shows its own effect as ever. With no request running it does nothing; a name the ring
// does not have is refused.
func (v *Voice) ShowEffect(name string) error {
	switch {
	case name == "", name == component.EffectDefault, name == component.EffectNone:
	case !slices.Contains(led.EffectNames(), name):
		return fmt.Errorf("no ring effect called %q", name)
	}
	if !v.turn.Busy() {
		return nil
	}
	v.turn.askEffect(name)
	return nil
}

// Handle is the satellite's own protocol messages, which have no entity to arrive through.
//
// The connection a subscription arrives on is kept: a run at the wake word stage is a request the
// satellite has no call for, and goes out on it directly (hawake.go).
//
// A subscription on a new connection takes over from the one held. The satellite turns it away while
// another connection holds it, and Home Assistant subscribes once per connection: an old connection
// not yet seen to close (the device's Wi-Fi dropped under it) would hold voice with nothing to take it
// back when it finally goes.
func (v *Voice) Handle(ctx context.Context, c *esphome.Conn, msg proto.Message) error {
	if m, ok := msg.(*api.SubscribeVoiceAssistantRequest); ok {
		if old := v.turn.subscribe(c, m.GetSubscribe(), m.GetFlags()); old != nil {
			v.vs.ConnClosed(old)
		}
	}
	return v.vs.Handle(ctx, c, msg)
}

// ConnClosed lets go of a closed connection's subscription, so Home Assistant's next one, on its new
// connection, takes it. The server tells the handlers of each connection that closes.
func (v *Voice) ConnClosed(c *esphome.Conn) {
	v.turn.unsubscribe(c)
	v.vs.ConnClosed(c)
}

// Run owns the conversation until ctx is canceled. Nothing happens on a wake word until it is
// running.
func (v *Voice) Run(ctx context.Context) error {
	v.turn.Run(ctx)
	return nil
}

// Ready reports whether Home Assistant has a voice pipeline listening. Wake detection runs before
// that happens, but nothing can be done with a detection until it does, so this is what the device
// shows on the ring while it comes up.
func (v *Voice) Ready() bool { return v.vs.Subscribed() || config.Get().Brain.Direct() }

// HomeAssistant reports whether Home Assistant itself has a voice pipeline listening, whatever the
// brain. Ready is always true with a direct brain, so it says nothing about whether Home Assistant
// can still reach the device.
func (v *Voice) HomeAssistant() bool { return v.vs.Subscribed() }

// Start asks for a turn as if that slot's wake word had fired, which is how detection and the
// buttons both reach a pipeline. What that means from the phase the conversation is already in is
// the conversation's decision, not the caller's.
//
// A wake word said over a ringing alarm or timer silences it first, the way a button press does:
// whoever says it at a ringing alarm wants it quiet, and should not have to know the one word that
// stops it. The turn goes on, over a quiet room, and "stop" in it ends the ring (see stopsRing).
func (v *Voice) Start(slot int) {
	v.open(slot, false, time.Time{}, wakeClarity{}, time.Time{}, false, 0)
}

// request is Start for a button in Home Assistant, which opens no add-on's live turn: somebody has to be in
// the room for that. The slot's request goes to the device's own assistant.
func (v *Voice) request(slot int) {
	if talkAddon(slot) == "" {
		v.Start(slot)
		return
	}
	if ring.IsSounding() && ring.Silence() {
		slog.Info("a request over a ring, silencing it")
	}
	v.turn.post(event{kind: evStart, slot: slot, at: time.Now(), remote: true})
}

// CancelRequest is the Cancel request button: it ends a request that is running, whichever
// assistant it is for and whatever step it is at, as a tap on the action button ends one, and like
// that tap it silences what holds the speaker then: an announcement or a call ring that came in
// during the request stops with it. A ringing alarm is not on the speaker claim and goes on. With no
// request running it does nothing.
func (v *Voice) CancelRequest() {
	if !v.turn.Busy() {
		return
	}
	slog.Info("cancel request button, canceling the request", "phase", v.turn.Phase())
	v.turn.Cancel()
}

// Woke is Start for the wake word itself, which is the one way a turn can be opened by mistake: by a
// sound that was not the word (see Mistaken).
func (v *Voice) Woke(slot int) { v.open(slot, true, time.Time{}, wakeClarity{}, time.Time{}, false, 0) }

// WokeAt is Woke for a wake word heard at at and acted on later, once the devices that heard it agreed
// which answers (feature/nearest). The turn sends what was said in between, from the history.
func (v *Voice) WokeAt(slot int, at time.Time) {
	v.open(slot, true, at, wakeClarity{}, time.Time{}, false, 0)
}

// WokeClear is WokeAt for a wake word Nearest device weighed against the other devices, having heard it
// stand out by dB here: the turn's event reports it (#727). A wake it did not weigh has no such reading.
func (v *Voice) WokeClear(slot int, at time.Time, dB float64) {
	v.WokeChimed(slot, at, dB, time.Time{})
}

// WokeChimed is WokeClear for a wake word whose sound ChimeNow played as it was heard, at chimed (#727):
// the turn opens without a second one, and times what it sends from that one. Zero chimed is WokeClear.
func (v *Voice) WokeChimed(slot int, at time.Time, dB float64, chimed time.Time) {
	v.open(slot, true, at, wakeClarity{dB: dB, measured: true}, chimed, false, 0)
}

// WokeOver is WokeChimed for a wake word won while a device in the contest had a turn running (#102):
// the turn opens without wake word audio, since another device's reply may be underneath the word in
// the microphones and Home Assistant's verifier would reject it.
func (v *Voice) WokeOver(slot int, at time.Time, dB float64, chimed time.Time) {
	v.open(slot, true, at, wakeClarity{dB: dB, measured: true}, chimed, true, 0)
}

// WokeAddon opens a turn for an add-on wake word carrying its exact crossing token so stale add-on
// crossings are never matched by another woke start.
func (v *Voice) WokeAddon(slot int, at time.Time, token uint64) {
	v.open(slot, true, at, wakeClarity{}, time.Time{}, false, token)
}

// WokeAddonClear is WokeAddon for an add-on wake word that won nearest-device arbitration.
func (v *Voice) WokeAddonClear(slot int, at time.Time, dB float64, chimed time.Time, overTurn bool, token uint64) {
	v.open(slot, true, at, wakeClarity{dB: dB, measured: true}, chimed, overTurn, token)
}

// ChimeNow plays the wake sound for a wake word in slot heard just now, ahead of the turn it may open,
// and reports when, zero when it did not (#727). Nearest device calls it as it claims the word, so the
// person hears at once that they were heard while the devices decide which of them answers; the one that
// answers opens its turn without another sound (WokeChimed), and the others say nothing more. Nothing but
// the sound: the screen, the ring, the ducking and Home Assistant all wait for the turn, so a device that
// does not answer never looks like it is listening.
//
// It plays only where the turn would have chimed the same way as it opened, and nothing about the sound
// waits on the decision:
//   - not while a turn of this device's own is running: a wake word over it is claimed with a lead and
//     opens at once if it wins (feature/nearest), and the sound would land on the reply;
//   - not while an alarm or timer rings: the wake word that wins silences the ring as its turn opens, as
//     a wake word always has, and only then chimes. A sound over the ring would be lost in it, and on a
//     device that does not answer, a ring going on after a chime says the word was heard and ignored;
//   - not for a slot that calls a contact, which makes no wake sound; nor with the microphones taken or
//     muted, where no turn opens; nor for a slot, or in quiet hours, with no sound at all;
//   - not for a slot after the first with no wake word to reach its pipeline by, which the turn refuses
//     without a sound (start);
//   - not when Home Assistant's Voice Support will check this wake (willCheckWake): the turn holds the
//     sound until Voice Support accepts or the fallback elapses, so a turned-down wake stays silent (#954).
func (v *Voice) ChimeNow(slot int) time.Time {
	if micTaken() || ring.IsSounding() || wakeCallApplies(slot) || v.turn.Busy() || !wakeword.Tones(slot, false) {
		return time.Time{}
	}
	if _, ok := v.turn.phraseFor(slot); slot > 0 && !ok {
		return time.Time{}
	}
	if muted, err := mute.Get().Muted(); err == nil && muted {
		return time.Time{}
	}
	if v.turn.willCheckWake(slot) {
		return time.Time{}
	}
	soundWake(slot, false)
	return time.Now()
}

// CanAnswer is whether a wake word in slot would open a turn here now: an assistant is there to take it
// (Home Assistant, or the device's own direct pipeline), the microphones are not taken by something
// else (a talk through a camera, takes being recorded), and the slot has a wake word Home Assistant
// knows it by. A slot chosen for realtime voice is
// answered by it alone (backendFor): set up and with minutes left today, whatever Home Assistant is
// doing. One an add-on answers (live.go) alike. A slot chosen to call a contact, with the phone idle, can when the call can be placed
// (wakecall.go). A device that could not answer must not claim a wake word over the others
// (feature/nearest).
func (v *Voice) CanAnswer(slot int) bool {
	if micTaken() {
		return false
	}
	if wakeCallApplies(slot) {
		return v.wakeCallReady(slot)
	}
	if w := config.Get().Wake.Words; slot >= 0 && slot < len(w) && w[slot].Realtime {
		return v.turn != nil && v.turn.realtime.Ready()
	}
	if addon := talkAddon(slot); addon != "" {
		return v.turn != nil && v.turn.liveBackendFor(slot, addon).Ready()
	}
	if !v.Ready() {
		return false
	}
	if config.Get().Brain.Direct() {
		return true
	}
	return slot >= 0 && slot < len(v.ActiveWakeWords())
}

func (v *Voice) open(slot int, woke bool, at time.Time, heard wakeClarity, chimed time.Time, overTurn bool, wakeToken uint64) {
	if micTaken() {
		slog.Info("wake word ignored: the microphones are taken", "by", heldBy())
		return
	}
	silencedRing := ring.IsSounding() && ring.Silence()
	if silencedRing {
		slog.Info("wake word over a ring, silencing it")
		// A ring that began after the word chimed, while the devices decided (#727), drowned that
		// sound: the turn chimes again once it is quiet, as one over a ring always has.
		chimed = time.Time{}
	}
	if woke && wakeCallApplies(slot) {
		// The first wake over a ringing alarm only quiets it. A second can call.
		if !silencedRing {
			v.callOnWake(slot)
		}
		return
	}
	if woke {
		if at.IsZero() && !overTurn && wakeToken == 0 {
			v.turn.Woke(slot)
		} else {
			if at.IsZero() {
				at = time.Now()
			}
			v.turn.postWokeToken(slot, at, heard, chimed, overTurn, wakeToken)
		}
		return
	}
	v.turn.Start(slot)
}

// hearing is whether a turn in phase p may still bring words that answer a silenced ring (ring.Answers):
// they come in while it listens, or while it waits on the pipeline.
func hearing(p phase) bool { return p == phaseListening || p == phaseThinking }

// Busy reports whether a turn is running, for anything that has to leave the speaker alone while one
// is.
func (v *Voice) Busy() bool { return v.turn.Busy() }

// Replying reports whether the turn's answer is being said.
func (v *Voice) Replying() bool { return v.turn.Phase() == phaseReplying }

// Listening reports whether a voice turn is currently listening to the microphone. While listening,
// a reported add-on wake word is part of the user's command and is ignored rather than interrupting.
// Not longer listening (longer.go) nor an add-on's live turn (live.go), which one takes over.
func (v *Voice) Listening() bool { return v.turn.Phase() == phaseListening && !v.turn.givesWay() }

// Interruptible reports whether a wake word heard now takes the turn over: thinking or replying. While
// listening, one is part of what is being said and is ignored (conversation.start), but in longer
// listening and an add-on's live turn.
func (v *Voice) Interruptible() bool {
	p := v.turn.Phase()
	return p == phaseThinking || p == phaseReplying || (p == phaseListening && v.turn.givesWay())
}

// Cancel stops a turn that is running, for a gesture that turned out to mean something else: the
// second tap of a double, the way a long hold already undoes the turn its hold began.
func (v *Voice) Cancel() {
	if v.turn.Busy() {
		v.turn.Cancel()
	}
}

// Action is the action button: it gives up on whatever is happening, or starts something if nothing
// is. Canceling is the more useful half — it is the way out of a turn that is waiting on a pipeline
// that is not going to answer.
func (v *Voice) Action() {
	// A call ringing or up is what the button is for until it is over: it answers or hangs up.
	if phone.Get().Button() {
		return
	}

	// Talking through a camera, or takes being recorded: the press ends it, as it hangs up a call,
	// rather than asking a question that would go out of the camera's speaker or into the takes.
	if micTaken() && !ring.IsSounding() {
		if y, ok := holder(); ok {
			go y.release()
		}
		return
	}

	// Anything audible is what the press meant. Asking a question is what the button is for when the
	// device is doing nothing; while it is talking or playing, reaching for it means make it stop.
	if v.Stop() {
		return
	}

	// No wake word, so no slot to pair with: the first pipeline is the one Home Assistant falls back
	// to for anything that reports no phrase.
	v.turn.Start(0)
}

// What Stop and Interrupt ask of the music, and what lets go of the wake light a ring left on; here
// so tests can stand in for them.
var (
	musicPlaying = func() bool { return media.Get().Audible() }
	pauseMusic   = func() { media.Get().PauseAudible() }
	releaseRing  = ring.Release
	videoRunning = video.Running
	stopVideo    = video.Stop
)

// shownHere is whether the screen puts up what was heard itself, a camera asked for by its name: the
// turn is answered by it. Nil on a device without a screen. The screen installs it (SetShownHere).
var shownHere func(heard string) bool

// SetShownHere installs what the screen shows of what was heard.
func SetShownHere(fn func(heard string) bool) { shownHere = fn }

// stopAfterRequest is how long after a request ended the stop word can still be the end of it, "turn off the
// light at the bus stop": the detector tells a word once its score has peaked, and the device's own end of
// speech can be the sooner of the two.
const stopAfterRequest = time.Second

// waitedFor is how long the turn has waited on its answer, for one that does.
func (c *conversation) waitedFor() time.Duration {
	return time.Duration(c.now().UnixNano() - c.thinkingAt.Load())
}

// Interrupt is the stop word.
//
// It only acts while the device is making a sound, or waits on an answer. "Stop" is an ordinary word:
// somebody halfway through "stop the timer" is talking to Home Assistant, not to the device, and cutting their
// turn off there would be worse than not listening for it at all. Nothing is playing then, so there is nothing
// the word could sensibly mean.
//
// Once the request is in, it means the request: an assistant can take most of a minute over one, and a press
// of the button was the only way out (#1484). Not in the first moment (stopAfterRequest).
func (v *Voice) Interrupt() {
	// What realtime voice remembers of the last exchanges (realtime_memory.go) is let go whatever the word
	// stops, and with nothing to stop too: saying it is the one way to have that at once.
	v.turn.realtime.forget()
	// In an add-on's live turn "stop" ends the turn at any step of it, sounding or not: the microphones are
	// open to the add-on all the while, and there is always a word that shuts them.
	if v.turn.inLive.Load() && !ring.IsSounding() {
		slog.Info("stop word: ending the live turn")
		v.turn.Cancel()
		return
	}
	// In longer listening (listen1) "stop" ends the listening, and nothing else: the music under a recipe
	// was playing all along, and nobody has said a wake word to stop it.
	if v.turn.Phase() == phaseListening && v.turn.inLonger.Load() && !ring.IsSounding() {
		slog.Info("stop word: ending the longer listening")
		v.turn.Cancel()
		return
	}
	// "<wake word>, stop" over a video: the turn's listening screen covered it and paused it under it,
	// so nothing sounds, and the music below cannot find it either; the video is what was meant. While
	// the turn thinks too, as the stop word can be heard only once the speaker has finished, and
	// canceling the turn alone would put the video back on with the question gone. A ring over the
	// video is what is reached for first (Stop).
	if p := v.turn.Phase(); (p == phaseListening || p == phaseThinking) && !ring.IsSounding() && videoRunning() {
		slog.Info("stop word after the wake word: stopping the video")
		v.turn.Cancel()
		stopVideo()
		return
	}
	// "<wake word>, stop" over music: the stop word hears "stop" while the turn the wake word opened is
	// still listening, and it is the music that was meant, not the question that has not been asked.
	if v.turn.Phase() == phaseListening && !ring.IsSounding() {
		if musicPlaying() {
			slog.Info("stop word after the wake word: pausing the music")
			v.turn.Cancel()
			pauseMusic()
			return
		}
	}
	if !speaker.Sound().Busy() && !ring.IsSounding() {
		if !musicPlaying() && !videoRunning() {
			if v.turn.Phase() == phaseThinking {
				if waited := v.turn.waitedFor(); waited < stopAfterRequest {
					slog.Info("stop word as the request ended, taken for part of it", "waited_ms", waited.Milliseconds())
					return
				}
				slog.Info("stop word while waiting on the answer: canceling the request")
				v.turn.Cancel()
				return
			}
			// Nothing audible, but the wake light held at full after an alarm (#161) is the device
			// plainly doing something, and stop is what somebody waking under it says to turn it off.
			if releaseRing() {
				slog.Info("stop word with nothing sounding: the held wake light let go")
				return
			}
			slog.Debug("stop word ignored, nothing to stop")
			return
		}
	}
	v.Stop()
}

// Sounding reports whether the stop word has something to stop: a ring, the device's own speech or
// another sound of its own, a video, music, or an add-on's live turn. An add-on's "<word>, stop" (wake.report with stop,
// docs/addon-api.md) is refused without it, so "Alexa, stop the timer" said with nothing sounding
// stays a request to Home Assistant.
func (v *Voice) Sounding() bool {
	return v.turn.inLive.Load() || ring.IsSounding() || speaker.Sound().Busy() || speaker.Get().VoiceSounding() || videoRunning() || musicPlaying()
}

// LookHere says the answer being given put something on the screen, so it is not followed by
// listening again, whose screen would cover it.
func (v *Voice) LookHere() { v.turn.LookHere() }

// Stop ends whatever the device is doing audibly, and reports whether there was anything to end.
//
// One ladder, because there is one meaning: a turn is canceled, a sound is silenced, a track is
// stopped. The action button falls through to starting a turn when it returns false; a stop word has
// nothing to fall through to and simply does nothing.
//
// Whatever it ends, what realtime voice remembers of the last exchanges (realtime_memory.go) goes with
// it. Not with nothing to end: the action button then asks a question, which is told them.
func (v *Voice) Stop() bool {
	if !v.stop() {
		return false
	}
	v.turn.realtime.forget()
	return true
}

func (v *Voice) stop() bool {
	// Before the turn, because a timer or an alarm ringing over one is what the person is reaching for.
	// Only while one sounds: ring.End also takes down a reminder left on the screen, and that must
	// not stand in for stopping the music or a turn.
	if ring.IsSounding() && ring.End() {
		return true
	}

	if v.turn.Busy() {
		v.turn.Cancel()
		return true
	}

	// An announcement outside a turn: nothing is listening, but something is playing.
	if sound := speaker.Sound(); sound.Busy() {
		sound.Silence()
		return true
	}

	// A video is stopped, not paused as music is: its sound is a track of the media player's, which
	// a pause would hold with the picture still up, and a stop said at a video means to take it down,
	// as the screen's own Stop does. Before the music, which would find that track.
	if videoRunning() {
		slog.Info("stop: ending the video")
		stopVideo()
		return true
	}

	if musicPlaying() {
		pauseMusic()
		return true
	}
	// Last: a reminder left on the screen, with nothing else going on, is what the press was for. And
	// the wake light held at full after an alarm (#161), which nothing above stops: reaching for stop
	// with nothing sounding lets it go, as Stop in Home Assistant does.
	ended := ring.End()
	return releaseRing() || ended
}

// ActionHold is holding the action button, which reaches the second assistant. Holding does not
// cancel: a press is the way out of a turn, so holding while one is running interrupts it with the
// other assistant instead, which is the same thing saying the other wake word would do.
func (v *Voice) ActionHold() {
	// Where holding on reaches something else (buttons.LongHold), a hold with no second assistant set
	// up is on its way there, not a request to report as failed.
	if buttons.LongHolds() {
		if _, ok := v.turn.phraseFor(1); !ok {
			slog.Debug("action held, no second assistant set up")
			return
		}
	}
	if micTaken() {
		return
	}
	v.turn.Start(1)
}

// A feature that takes the microphones for something of its own (feature/talkback sending them to a
// camera, feature/takes recording takes of a word; neither can be imported here) says so through
// YieldTo: while its taken says so, no turn starts, and the action button calls its release instead.
type yielding struct {
	name    string // what has the microphones, for the log: "a talk through a camera"
	taken   func() bool
	release func()
}

// yields is every feature that has said so, in the order they did. It is read on every frame of a
// stream to Home Assistant (hawake.go), so it is a pointer to a list that is replaced, never changed.
var yields atomic.Pointer[[]yielding]

// YieldTo is how such a feature is told about. Each call adds one: a talk and a recording are
// different features, and either may have the microphones.
func YieldTo(name string, taken func() bool, release func()) {
	for {
		old := yields.Load()
		var next []yielding
		if old != nil {
			next = append(next, *old...)
		}
		next = append(next, yielding{name: name, taken: taken, release: release})
		if yields.CompareAndSwap(old, &next) {
			return
		}
	}
}

// holder is the feature that has the microphones now, if one has.
func holder() (yielding, bool) {
	if ys := yields.Load(); ys != nil {
		for _, y := range *ys {
			if y.taken() {
				return y, true
			}
		}
	}
	return yielding{}, false
}

func micTaken() bool {
	_, taken := holder()
	return taken
}

// MicTaken is whether a feature that said so through YieldTo has the microphones now, for a listener
// on the action button that does not go through Action: the Dot's double tap, whose first tap may
// have been the one that started or stopped a recording.
func MicTaken() bool { return micTaken() }

// heldBy names what has the microphones, for the log.
func heldBy() string {
	y, _ := holder()
	return y.name
}

// WithWakeSelectLock runs fn while holding Voice's wake-selection lock, serializing add-on slot
// reconciliation against Home Assistant and settings-sheet wake word changes so running and saved
// selections cannot diverge.
func (v *Voice) WithWakeSelectLock(fn func()) {
	v.wakeSelectMu.Lock()
	defer v.wakeSelectMu.Unlock()
	fn()
}

// OnWakeWord is called when Home Assistant changes the selection, so the engine can follow. It is
// given every slot: load reports which of them it accepted, and only those are echoed back as
// active, because Home Assistant takes the echo as authoritative and reverts a slot whose word is
// missing from it. A slot the device will not run therefore reverts in the interface rather than
// sitting there looking armed.
//
// selected is called after the slots have been written, for whatever else a new selection changes.
func (v *Voice) OnWakeWord(load func(ids []string) []string, selected func()) {
	v.wakeSelectMu.Lock()
	v.wakeLoad = load
	v.wakeSelected = selected
	v.wakeSelectMu.Unlock()

	v.vs.OnSetActiveWakeWords = func(ids []string) {
		v.wakeSelectMu.Lock()
		v.applyWakeWordSelectionLocked(ids, load, false)
		running := v.ActiveWakeWords()
		v.wakeSelectMu.Unlock()
		// Another word took the place of one that is not set up. Home Assistant shows "No wake word" for
		// that until it asks again. home-assistant/core#192714 or home-assistant/core#188435 should fix it
		// there: once the oldest Home Assistant we support has either, this block, wakeword.ReconnectNow
		// and idleReconnect.now can go.
		if len(running) > 0 && !slices.Contains(ids, running[0]) {
			reconnectNow()
		}
		warnRepeatedWord()
		if selected != nil {
			selected()
		}
	}
}

func (v *Voice) applyWakeWordSelectionLocked(ids []string, load func(ids []string) []string, explicitSlot0 bool) {
	prevActive := v.ActiveWakeWords()
	prevSaved := config.Get().Wake
	accepted := load(ids)
	v.setActiveWakeWords(accepted)

	models := wake.Lib().AssistantModels()
	release := config.HoldWrites()
	for slot := range wakeword.Slots {
		prevShown := ""
		if slot < len(prevActive) {
			prevShown = prevActive[slot]
		}
		id := ""
		if slot < len(accepted) {
			id = accepted[slot]
		}
		sw := prevSaved.Slot(slot)
		// When a slot is only showing a fallback for an offline add-on word and Home Assistant
		// echoes that fallback back unchanged (for instance, the owner changed the other slot in
		// Home Assistant), keep the saved add-on choice in state.json. An explicit owner pick of
		// slot 0 through ChooseWakeWord (setup page or device settings sheet) saves the chosen
		// built-in word even when it matches the fallback currently shown.
		if !(explicitSlot0 && slot == 0) && len(ids) > 0 && savedSlotIsAddon(sw) && sw.ID != prevShown && id == prevShown {
			continue
		}
		addon := ""
		if id != "" {
			if m, ok := wake.Find(models, id); ok && m.Kind == wake.KindAddon {
				addon = m.Addon
			}
		}
		if err := config.Set().Wake(slot).Choice(id, addon); err != nil {
			slog.Error("saving the wake word failed", "slot", slot+1, "err", err)
		}
	}
	// Nothing asked for is "No wake word", which must survive a restart; something asked for and
	// refused is not, and leaves the start-up default to do its job.
	if err := config.Set().NoneChosen(len(ids) == 0); err != nil {
		slog.Error("saving the wake word choice failed", "err", err)
	}
	release()
	if len(accepted) != len(ids) {
		slog.Warn("some wake words were refused", "asked", ids, "running", accepted)
	}
}

// ChooseWakeWord puts id in the first slot from the device itself — the settings sheet — by the same
// path Home Assistant's selection takes, keeping a second slot if one is set (including a saved
// add-on word whose add-on is offline or just reconnected). Choosing the second slot's own word has the
// two change places, so the first is not lost (#1326). The API then reconnects, because Home Assistant
// reads the selection once per connection and would otherwise keep showing the old word.
func (v *Voice) ChooseWakeWord(id string) {
	if id == "" {
		return
	}
	v.wakeSelectMu.Lock()
	load := v.wakeLoad
	selected := v.wakeSelected
	if load == nil {
		set := v.vs.OnSetActiveWakeWords
		v.wakeSelectMu.Unlock()
		if set == nil {
			return
		}
		ids := []string{id}
		if cur := v.ActiveWakeWords(); len(cur) > 1 && cur[1] != id {
			ids = append(ids, cur[1])
		}
		slog.Info("wake word chosen on the device", "id", id)
		set(ids)
		component.Reconnect.Emit(struct{}{})
		return
	}
	ids := []string{id}
	cur := v.ActiveWakeWords()
	if len(cur) > 1 && cur[1] != id {
		ids = append(ids, cur[1])
	} else if sw := config.Get().Wake.Slot(1); savedSlotIsAddon(sw) && sw.ID != id {
		if m, ok := wake.Find(wake.Lib().AssistantModels(), sw.ID); ok && m.Kind == wake.KindAddon && m.Addon == sw.Addon {
			ids = append(ids, sw.ID)
		}
	} else if first := config.Get().Wake.Slot(0).ID; len(cur) > 1 && cur[0] == first && first != id && sw.CallContact == "" && !sw.Realtime && sw.Talk == "" {
		// Not a word standing in for an add-on's that is offline, which nobody chose, and not into a slot
		// that calls somebody, or sends what is said to a provider or an add-on: that was chosen for the other word.
		ids = append(ids, first)
	}
	slog.Info("wake word chosen on the device", "id", id)
	v.applyWakeWordSelectionLocked(ids, load, true)
	v.wakeSelectMu.Unlock()
	warnRepeatedWord()
	if selected != nil {
		selected()
	}
	component.Reconnect.Emit(struct{}{})
}

// ActiveWakeWords is what the device is advertising as listening, by slot.
func (v *Voice) ActiveWakeWords() []string {
	if v.turn != nil {
		return v.turn.activeWords()
	}
	return v.vs.ActiveWakeWords
}

// setActiveWakeWords is what the satellite advertises, and the snapshot of it read off the connection's
// goroutine (conversation.activeWords).
func (v *Voice) setActiveWakeWords(ids []string) {
	v.vs.ActiveWakeWords = ids
	if v.turn != nil {
		v.turn.words.Store(&ids)
	}
}

// SetActiveWakeWords corrects what is advertised to what is actually running. The engine loads at
// start-up rather than waiting to be told, so this is how the advertisement is reconciled with what
// came up: anything that failed to load is not claimed.
func (v *Voice) SetActiveWakeWords(ids []string) {
	v.setActiveWakeWords(ids)
	slog.Info("wake words listening", "active", ids)
}

// warnRepeatedWord says so in the log when the same wake word is in two slots: both fire at once, and
// only the one that fires first answers, which looks like the other assistant missing requests.
func warnRepeatedWord() {
	if id := config.Get().Wake.RepeatedWord(); id != "" {
		slog.Warn("the same wake word is in two slots: only one of them answers each time, whichever fires first; give one slot a different word", "word", id)
	}
}
