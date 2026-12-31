package config

import (
	"errors"
	"slices"
)

// errAddonWord is an add-on asked to answer a wake word that an add-on listens for, itself or another one:
// add-ons would open turns, which only a person in the room may.
var errAddonWord = errors.New("wake word: an add-on listens for that word, so no add-on can answer it")

var errWakeMode = errors.New("wake word: choose one of a wake call, realtime voice and an add-on")

// Wake is the wake word configuration, indexed by Home Assistant's wake word slot.
type Wake struct {
	Words []WakeWord `json:"words"`

	// NoneChosen is "No wake word" chosen on purpose. Without it an empty selection reads as a device
	// that was never set up, which starts with the default word so it is not deaf out of the box, and
	// the choice came back undone at every start.
	NoneChosen bool `json:"none_chosen,omitempty"`

	// Stop is the device's own word for interrupting what it is saying. It is not one of the slots
	// above: Home Assistant does not choose it, and it opens no pipeline.
	Stop Stop `json:"stop"`

	// Hangup is a word that hangs up a call, heard on the device. Like Stop it is not one of the slots:
	// it opens no pipeline, and it is listened for only while a call rings or is up.
	Hangup Hangup `json:"hangup,omitempty"`

	// VolumeDown is a word that turns the volume down with no wake word, heard on the device (#191).
	// Like Stop it is not one of the slots: it opens no pipeline, and it is listened for only while
	// something plays.
	VolumeDown CommandWord `json:"volume_down,omitzero"`

	// VolumeUp and NextSong are the other command words, the same way: one turns the volume up, the
	// other skips to the next song.
	VolumeUp CommandWord `json:"volume_up,omitzero"`
	NextSong CommandWord `json:"next_song,omitzero"`

	// OnHA is Home Assistant's own wake word engine, used beside the device's or in its place.
	OnHA OnHA `json:"on_ha,omitempty"`

	// KeepClips keeps short clips of the wake word on the device, for training a model on (feature/
	// detect, clips.go). Off unless chosen, and turning it off deletes what was kept.
	KeepClips bool `json:"keep_clips,omitempty"`

	// Send uploads each kept clip to a trainer on the home network (wakesend.go). Off unless chosen.
	Send WakeSend `json:"send,omitzero"`

	// SendDirection puts where each wake word came from on Home Assistant's Wake word direction, on a
	// board that can tell (feature/detect, direction.go). Off unless chosen: it says where somebody is
	// in the room, as Motion and Presence detection do, and those are off until turned on too.
	SendDirection bool `json:"send_direction,omitempty"`
}

// OnHA is what Home Assistant's wake word engine is asked to do. Both are off unless chosen: either one
// sends the room's audio to Home Assistant, and the device's own engine is what the rest assumes.
type OnHA struct {
	// Stream sends the microphones to Home Assistant all the time the device is idle, and its pipeline's
	// wake word engine listens for the first wake word in place of the device's.
	Stream bool `json:"stream,omitempty"`

	// Confirm asks Home Assistant about a wake the device was not sure of: one that scored at least
	// ConfirmAt but under the wake word threshold opens only if Home Assistant's engine hears it too.
	Confirm bool `json:"confirm,omitempty"`

	// ConfirmThreshold is the lowest score that is worth asking about. Zero is the default.
	ConfirmThreshold float64 `json:"confirm_threshold,omitempty"`

	// ConfirmBelowScore asks about a wake over the wake word threshold too, when this device won the
	// nearest-device decision for it with a score under this (#503): a TV across the room scores as
	// highly on the model as somebody at the device, and much lower on how clearly it stood out. Zero,
	// the default, is off; it needs Confirm, and other devices to compare with.
	ConfirmBelowScore int `json:"confirm_below_score,omitempty"`
}

// The range of ConfirmBelowScore, in the nearest-device score's dB.
const (
	MinConfirmBelowScore = 0
	MaxConfirmBelowScore = 30
)

// FaintBelow is the nearest-device score under which a wake is asked about, zero when none is.
func (o OnHA) FaintBelow() float64 {
	if !o.Confirm || o.ConfirmBelowScore <= 0 {
		return 0
	}
	return float64(min(o.ConfirmBelowScore, MaxConfirmBelowScore))
}

// DefaultConfirmThreshold is where asking starts: under the default wake word threshold by enough to
// catch a word said with an accent, and over the noise that would have Home Assistant asked all day.
const DefaultConfirmThreshold = 0.7

// ConfirmAt is the lowest score asked about.
func (o OnHA) ConfirmAt() float64 {
	if o.ConfirmThreshold <= 0 {
		return DefaultConfirmThreshold
	}
	return o.ConfirmThreshold
}

// Stop is the interrupting word.
type Stop struct {
	// Threshold is the score it has to reach, on its own scale. At StopOff the word is not listened for
	// at all: the model is left unloaded, so switching it off costs nothing rather than costing a
	// comparison. There is no separate switch because this is one.
	Threshold float64 `json:"threshold"`

	// ID is the model listened for as the stop word: empty for the built-in "Stop" that comes with the
	// daemon, which is the default, or a model from the same library as the wake words (#741), such as a
	// "Stopp" of one's own trained on German voices. The threshold and everything the stop word does
	// stay the same whichever it is; only the word listened for changes.
	ID string `json:"id,omitempty"`
}

const (
	// StopOff is a threshold no score can reach, which is how the word is turned off.
	StopOff = 1.0

	// Above the 0.5 the model is calibrated for, below where spoken attempts land.
	DefaultStopThreshold = 0.7
)

func defaultStop() Stop {
	return Stop{Threshold: DefaultStopThreshold}
}

// Listening reports whether the stop word is being listened for.
func (s Stop) Listening() bool { return s.Threshold < StopOff }

// ModelID is the model the stop word takes from the wake word library, empty for the built-in one:
// what has to be kept on the device for it.
func (s Stop) ModelID() string { return s.ID }

// Hangup is the hang-up word: which word, and the score it has to reach. An empty ID is none, which is
// the default, so hanging up by voice is something chosen; HangupStop is the stop word, and anything
// else is a model from the same library as the wake words.
type Hangup struct {
	ID string `json:"id,omitempty"`

	// Threshold is the score it has to reach. Zero is DefaultThreshold, a wake word's.
	Threshold float64 `json:"threshold,omitempty"`
}

// HangupStop is the stop word doing the hang-up word's work: the stop word that is listened for anyway,
// so nothing more is loaded for a call, and a ring during the call is still stopped first.
const HangupStop = "stop_word"

// On reports whether a hang-up word is chosen at all.
func (h Hangup) On() bool { return h.ID != "" }

// StopWord reports whether the stop word is the hang-up word.
func (h Hangup) StopWord() bool { return h.ID == HangupStop }

// ModelID is the model the hang-up word takes from the wake word library, empty for none or the stop
// word: what has to be kept on the device for it.
func (h Hangup) ModelID() string {
	if !h.On() || h.StopWord() {
		return ""
	}
	return h.ID
}

// ThresholdAt is the score the hang-up word has to reach.
func (h Hangup) ThresholdAt() float64 {
	if h.Threshold <= 0 {
		return DefaultThresholdFor(h.ID)
	}
	return h.Threshold
}

// CommandWord is a word that acts on its own, with no wake word before it: which word, and the score it
// has to reach. An empty ID is none, which is the default, so nothing acts on a word nobody chose;
// anything else is a model from the same library as the wake words.
type CommandWord struct {
	ID string `json:"id,omitempty"`

	// Threshold is the score it has to reach. Zero is DefaultCommandThreshold, and at StopOff the word
	// is not listened for, as with the stop word.
	Threshold float64 `json:"threshold,omitempty"`
}

// DefaultCommandThreshold is higher than a wake word's. A command word is short, it is said over the
// music it acts on, and it acts at once: there is no turn after it to show that it was a mistake.
const DefaultCommandThreshold = 0.90

// On reports whether a word is chosen and can be heard at all.
func (w CommandWord) On() bool { return w.ID != "" && w.ThresholdAt() < StopOff }

// CommandWords are the command words in the order their slots are in: volume down, volume up, next song.
// What keeps their models on the device (a purge, the setup page's remove) goes by this list.
func (w Wake) CommandWords() []CommandWord {
	return []CommandWord{w.VolumeDown, w.VolumeUp, w.NextSong}
}

// Uses reports whether id is chosen anywhere in Wake: a wake word slot, the stop word, the hang-up word
// or one of the command words.
func (w Wake) Uses(id string) bool {
	if id == "" {
		return false
	}
	for _, s := range w.Words {
		if s.ID == id {
			return true
		}
	}
	if w.Stop.ModelID() == id || w.Hangup.ModelID() == id {
		return true
	}
	for _, cw := range w.CommandWords() {
		if cw.ID == id {
			return true
		}
	}
	return false
}

// ThresholdAt is the score the word has to reach.
func (w CommandWord) ThresholdAt() float64 {
	if w.Threshold <= 0 {
		return DefaultCommandThreshold
	}
	return w.Threshold
}

// WakeWord is one slot: which wake word listens there and how it behaves when it fires. An empty ID
// is the slot switched off, which is also how detection is turned off altogether.
type WakeWord struct {
	// CallContact is a phone book contact, by its first name, that a wake of this slot calls in place
	// of opening a turn, while the phone is idle (feature/voice). Empty, the default, is the usual
	// assistant. The number stays in the phone book. Like Realtime, it is the device's own choice: never
	// in a settings file, and never together with Realtime or Talk.
	CallContact string `json:"call_contact,omitempty"`

	ID string `json:"id"`

	// Addon is the add-on ID that owns ID when this slot holds an add-on wake word (wake1), saved
	// alongside ID when the owner selects it so removal cleanup and boot restore match by exact
	// owner rather than by ID prefix. Empty for built-in, uploaded, and Home Assistant wake words.
	Addon string `json:"addon,omitempty"`

	// Threshold is the score a detection has to reach. Per word, because models disagree on scale.
	Threshold float64 `json:"threshold"`

	// ThresholdChosen records that the user set Threshold themselves, so an explicit 0.85 is kept
	// instead of falling back to a word's own default. Omitted when untouched so older builds still
	// read a valid Threshold on disk.
	ThresholdChosen bool `json:"threshold_chosen,omitempty"`

	// PlayingThreshold is the independent cutoff while echo cancellation is active. Zero means an
	// older config: retain its original 0.10 allowance, including the 0.50 floor.
	PlayingThreshold float64 `json:"playing_threshold,omitempty"`

	// RoomThreshold is the cutoff while Home Assistant says something else in the room is playing
	// (Room sound, detect's roomsound.go). Zero is never set: the normal threshold.
	RoomThreshold float64 `json:"room_threshold,omitempty"`

	Tone   Tone   `json:"tone"`
	Effect string `json:"effect"`

	// ThinkingEffect and ReplyingEffect override what those phases show. Empty leaves them to Effect.
	ThinkingEffect string `json:"thinking_effect"`
	ReplyingEffect string `json:"replying_effect"`

	// Delivery is how the reply from this slot's pipeline reaches the device.
	Delivery Delivery `json:"delivery"`

	// FollowUp is seconds to listen after a reply, zero to only do it when Home Assistant asks.
	FollowUp int `json:"follow_up"`

	// FollowUps is how many follow-ups in a row a wake word opens, zero for no limit. It counts only the
	// listening after every reply that FollowUp turns on: a question the assistant asks is always
	// listened for.
	FollowUps int `json:"follow_ups,omitempty"`

	// FollowUpTone is what a turn opened without a wake word sounds like. Empty is the wake word's own
	// tone, which is what a follow-up has always done; None makes the follow-up silent, and any other
	// tone gives it a sound of its own so the two are told apart by ear.
	//
	// Empty is the default, so a slot saved before this existed needs no key for it and no second field
	// recording whether somebody chose: an override nobody touched is stored as nothing at all.
	FollowUpTone Tone `json:"follow_up_tone,omitempty"`

	// Buffer is milliseconds of a streamed reply to collect before playing any of it.
	Buffer int `json:"buffer"`

	// Seconds before giving up. Listening holds the microphone open and Home Assistant normally ends
	// it, so that one is a backstop; thinking holds only the ring, and a model can take a minute.
	MaxListen int `json:"max_listen"`
	MaxThink  int `json:"max_think"`

	// Recordings is how many of this slot's turns to keep the audio of on disk. Zero keeps none.
	Recordings int `json:"recordings"`

	// Realtime is this slot answered by realtime voice (config.Realtime) in place of its assistant.
	Realtime bool `json:"realtime,omitempty"`

	// Talk is the id of the add-on that answers this slot with live voice (addonapi "talk1") in place of its
	// assistant. The device's own choice as Realtime is, and never together with it or CallContact.
	Talk string `json:"talk,omitempty"`
}

const (
	DefaultThreshold                     = 0.85
	HomeAssistantDefaultThreshold        = 0.75
	HomeAssistantDefaultPlayingThreshold = 0.70
	DefaultPlayingSlack                  = 0.10
	MinWakeThreshold                     = 0.50
	DefaultEffect                        = "Pulse"
	DefaultTone                          = ToneHA
	DefaultDelivery                      = DeliveryWhole

	DefaultMaxListen = 15
	DefaultMaxThink  = 90

	// Zero is no follow-up unless Home Assistant asks for one.
	DefaultFollowUp = 0

	// Home Assistant paces itself to stay 384 ms ahead, so holding that much consumes the whole lead:
	// measured, 384 gave 8 seams in a 13 second reply and 650 gave one.
	DefaultBuffer = 650
)

// DefaultThresholdFor is the default quiet-room cutoff for a built-in wake word ID.
func DefaultThresholdFor(id string) float64 {
	if id == "home_assistant" {
		return HomeAssistantDefaultThreshold
	}
	return DefaultThreshold
}

// DefaultPlayingThresholdFor is the default playback cutoff for a built-in wake word ID.
func DefaultPlayingThresholdFor(id string) float64 {
	if id == "home_assistant" {
		return HomeAssistantDefaultPlayingThreshold
	}
	return max(DefaultThreshold-DefaultPlayingSlack, MinWakeThreshold)
}

func (w WakeWord) defaultID() string {
	if w.Addon != "" {
		return ""
	}
	return w.ID
}

// customThreshold reports whether this slot holds a user-chosen Threshold rather than the stored
// default. Devices saved before ThresholdChosen existed wrote DefaultThreshold (0.85) on untouched
// slots, so any other positive value is treated as user-chosen too.
func (w WakeWord) customThreshold() bool {
	if w.Threshold <= 0 {
		return false
	}
	return w.ThresholdChosen || w.Threshold != DefaultThreshold
}

// ThresholdAt is the effective score a detection has to reach in a quiet room.
func (w WakeWord) ThresholdAt() float64 {
	if w.customThreshold() {
		return w.Threshold
	}
	return DefaultThresholdFor(w.defaultID())
}

// PlayingThresholdAt is the effective playback cutoff. Missing settings retain the old formula for
// a custom threshold, and use the word's own playback default when the slot is on defaults.
func (w WakeWord) PlayingThresholdAt() float64 {
	if w.PlayingThreshold > 0 {
		return w.PlayingThreshold
	}
	if w.customThreshold() {
		return max(w.Threshold-DefaultPlayingSlack, MinWakeThreshold)
	}
	return DefaultPlayingThresholdFor(w.defaultID())
}

// RoomThresholdAt is the effective cutoff while Room sound is on. Until it is set it is the normal
// threshold, so the switch changes nothing by itself; once set it is independent, as the playing one is.
func (w WakeWord) RoomThresholdAt() float64 {
	if w.RoomThreshold > 0 {
		return w.RoomThreshold
	}
	return w.ThresholdAt()
}

// DefaultWakeWord is a slot nobody has set: switched off, and everything else ready for when it is.
func DefaultWakeWord() WakeWord {
	return WakeWord{
		Threshold: DefaultThreshold,
		Tone:      DefaultTone,
		Effect:    DefaultEffect,
		Delivery:  DefaultDelivery,
		FollowUp:  DefaultFollowUp,
		Buffer:    DefaultBuffer,
		MaxListen: DefaultMaxListen,
		MaxThink:  DefaultMaxThink,
	}
}

// DefaultWakeID is the word a new device answers to; the model ships in the image.
const DefaultWakeID = "alexa"

// defaultWords is the one slot a new device comes with.
func defaultWords() []WakeWord {
	w := DefaultWakeWord()
	w.ID = DefaultWakeID
	return []WakeWord{w}
}

// Slot is one wake word slot, or an unset one with the defaults in it.
func (w Wake) Slot(n int) WakeWord {
	if n < 0 || n >= len(w.Words) {
		return DefaultWakeWord()
	}
	return w.Words[n]
}

// RepeatedWord is a wake word set in more than one slot, or empty when there is none. The same word
// in two slots fires both at once, and only the slot that fires first answers, so which assistant gets
// the request is down to chance (#344).
func (w Wake) RepeatedWord() string {
	for i, a := range w.Words {
		for _, b := range w.Words[i+1:] {
			if a.ID != "" && a.ID == b.ID {
				return a.ID
			}
		}
	}
	return ""
}

// Slots is the first n slots, one entry each whether or not any has been set.
func (w Wake) Slots(n int) []WakeWord {
	out := make([]WakeWord, n)
	for i := range out {
		out[i] = w.Slot(i)
	}
	return out
}

// OnHAWriter is Home Assistant's wake word engine.
type OnHAWriter struct{ st *Store }

func (w OnHAWriter) Stream(v bool) error {
	return w.st.Update(func(c *Config) { c.Wake.OnHA.Stream = v })
}

func (w OnHAWriter) Confirm(v bool) error {
	return w.st.Update(func(c *Config) { c.Wake.OnHA.Confirm = v })
}

func (w OnHAWriter) ConfirmThreshold(v float64) error {
	return w.st.Update(func(c *Config) { c.Wake.OnHA.ConfirmThreshold = v })
}

func (w OnHAWriter) ConfirmBelowScore(v int) error {
	v = min(max(v, MinConfirmBelowScore), MaxConfirmBelowScore)
	return w.st.Update(func(c *Config) { c.Wake.OnHA.ConfirmBelowScore = v })
}

// StopWriter is the stop word, which belongs to no slot.
type StopWriter struct{ st *Store }

func (w StopWriter) Threshold(v float64) error {
	return w.st.Update(func(c *Config) { c.Wake.Stop.Threshold = v })
}

// ID is the model listened for as the stop word, empty for the built-in one.
func (w StopWriter) ID(v string) error {
	return w.st.Update(func(c *Config) { c.Wake.Stop.ID = v })
}

// HangupWriter is the hang-up word, which belongs to no slot.
type HangupWriter struct{ st *Store }

func (w HangupWriter) ID(v string) error {
	return w.st.Update(func(c *Config) { c.Wake.Hangup.ID = v })
}

func (w HangupWriter) Threshold(v float64) error {
	return w.st.Update(func(c *Config) { c.Wake.Hangup.Threshold = v })
}

// VolumeDownWriter is the volume down word, which belongs to no slot either.
type VolumeDownWriter struct{ st *Store }

func (w VolumeDownWriter) ID(v string) error {
	return w.st.Update(func(c *Config) { c.Wake.VolumeDown.ID = v })
}

func (w VolumeDownWriter) Threshold(v float64) error {
	return w.st.Update(func(c *Config) { c.Wake.VolumeDown.Threshold = v })
}

// VolumeUpWriter is the volume up word, which belongs to no slot either.
type VolumeUpWriter struct{ st *Store }

func (w VolumeUpWriter) ID(v string) error {
	return w.st.Update(func(c *Config) { c.Wake.VolumeUp.ID = v })
}

func (w VolumeUpWriter) Threshold(v float64) error {
	return w.st.Update(func(c *Config) { c.Wake.VolumeUp.Threshold = v })
}

// NextSongWriter is the next song word, which belongs to no slot either.
type NextSongWriter struct{ st *Store }

func (w NextSongWriter) ID(v string) error {
	return w.st.Update(func(c *Config) { c.Wake.NextSong.ID = v })
}

func (w NextSongWriter) Threshold(v float64) error {
	return w.st.Update(func(c *Config) { c.Wake.NextSong.Threshold = v })
}

type WakeWriter struct {
	st   *Store
	slot int
}

// CallContact chooses the contact a wake of the slot calls, or none with "". Refused for a slot set for
// realtime voice or an add-on's, checked in the same update as it is written.
func (w WakeWriter) CallContact(v string) error {
	if w.slot < 0 {
		return errSlot(w.slot)
	}
	conflict := false
	err := w.st.Update(func(c *Config) {
		for len(c.Wake.Words) <= w.slot {
			c.Wake.Words = append(c.Wake.Words, DefaultWakeWord())
		}
		word := &c.Wake.Words[w.slot]
		if v != "" && (word.Realtime || word.Talk != "") {
			conflict = true
			return
		}
		word.CallContact = v
	})
	if err == nil && conflict {
		return errWakeMode
	}
	return err
}

// Talk chooses the add-on that answers the slot with live voice, or none with "". Refused for a slot with
// no wake word, for one set for realtime voice or a wake call, and for a word an add-on listens for.
func (w WakeWriter) Talk(addon string) error {
	if w.slot < 0 {
		return errSlot(w.slot)
	}
	var refused error
	err := w.st.Update(func(c *Config) {
		if w.slot == 0 && len(c.Wake.Words) == 0 {
			c.Wake.Words = append(c.Wake.Words, DefaultWakeWord())
		}
		if w.slot >= len(c.Wake.Words) {
			refused = errSlot(w.slot)
			return
		}
		word := &c.Wake.Words[w.slot]
		switch {
		case addon != "" && (word.Realtime || word.CallContact != ""):
			refused = errWakeMode
		case addon != "" && word.Addon != "":
			refused = errAddonWord
		case addon != "" && w.slot > 0 && word.ID == "":
			refused = errSlot(w.slot)
		default:
			word.Talk = addon
		}
	})
	if err == nil {
		err = refused
	}
	return err
}

// ForgetTalk takes a removed add-on off every slot it answers, which their usual assistant has again.
func (w Writer) ForgetTalk(addon string) error {
	has := func(word WakeWord) bool { return addon != "" && word.Talk == addon }
	if !slices.ContainsFunc(w.st.Get().Wake.Words, has) {
		return nil
	}
	return w.st.Update(func(c *Config) {
		for i := range c.Wake.Words {
			if has(c.Wake.Words[i]) {
				c.Wake.Words[i].Talk = ""
			}
		}
	})
}

func (w WakeWriter) ID(v string) error {
	return w.Choice(v, "")
}

// Choice sets the slot's wake word ID and owning add-on ID (empty for non-add-on words) in one
// write to state.json. An add-on that answered the slot no longer does once an add-on listens for the word.
func (w WakeWriter) Choice(id, addon string) error {
	return w.word(func(word *WakeWord) {
		word.ID = id
		word.Addon = addon
		if addon != "" {
			word.Talk = ""
		}
	})
}

func (w WakeWriter) Threshold(v float64) error {
	return w.word(func(word *WakeWord) {
		word.Threshold = v
		word.ThresholdChosen = true
	})
}

func (w WakeWriter) PlayingThreshold(v float64) error {
	return w.word(func(word *WakeWord) { word.PlayingThreshold = v })
}

func (w WakeWriter) RoomThreshold(v float64) error {
	return w.word(func(word *WakeWord) { word.RoomThreshold = v })
}

func (w WakeWriter) Tone(v Tone) error {
	return w.word(func(word *WakeWord) { word.Tone = v })
}

func (w WakeWriter) Effect(v string) error {
	return w.word(func(word *WakeWord) { word.Effect = v })
}

func (w WakeWriter) ThinkingEffect(v string) error {
	return w.word(func(word *WakeWord) { word.ThinkingEffect = v })
}

func (w WakeWriter) ReplyingEffect(v string) error {
	return w.word(func(word *WakeWord) { word.ReplyingEffect = v })
}

func (w WakeWriter) Delivery(v Delivery) error {
	return w.word(func(word *WakeWord) { word.Delivery = v })
}

func (w WakeWriter) FollowUp(seconds int) error {
	return w.word(func(word *WakeWord) { word.FollowUp = seconds })
}

func (w WakeWriter) FollowUps(n int) error {
	return w.word(func(word *WakeWord) { word.FollowUps = n })
}

func (w WakeWriter) FollowUpTone(v Tone) error {
	return w.word(func(word *WakeWord) { word.FollowUpTone = v })
}

func (w WakeWriter) Buffer(ms int) error {
	return w.word(func(word *WakeWord) { word.Buffer = ms })
}

func (w WakeWriter) MaxListen(seconds int) error {
	return w.word(func(word *WakeWord) { word.MaxListen = seconds })
}

func (w WakeWriter) MaxThink(seconds int) error {
	return w.word(func(word *WakeWord) { word.MaxThink = seconds })
}

func (w WakeWriter) Recordings(count int) error {
	return w.word(func(word *WakeWord) { word.Recordings = count })
}

// word grows the list to reach the slot, so slot 1 can be set on a device where slot 0 never was.
// The slots invented along the way get the defaults rather than zeros.
func (w WakeWriter) word(f func(*WakeWord)) error {
	if w.slot < 0 {
		return errSlot(w.slot)
	}
	return w.st.Update(func(c *Config) {
		for len(c.Wake.Words) <= w.slot {
			c.Wake.Words = append(c.Wake.Words, DefaultWakeWord())
		}
		f(&c.Wake.Words[w.slot])
	})
}

// Delivery is when and through what cushion a spoken reply from Home Assistant starts playing. It is per
// slot because a local pipeline and a cloud one differ in how long the audio takes to start, so the
// trade between starting sooner and not pausing is not the same for both. The reply itself comes from
// the url Home Assistant serves it at, at the announcement rate, for every value (#858); Home Assistant
// streams it over the API only to a device that could not fetch that url (voice.Offer).
type Delivery string

const (
	// DeliveryWhole fetches the reply from its url once the agent has written it, and plays it as it
	// arrives through a fixed cushion (media.AnnounceBuffer), given up on if it stops arriving. The
	// default. Its name is from when it was the alternative to the stream over the API.
	DeliveryWhole Delivery = "whole"

	// DeliveryStream fetches the reply from its url once the agent has written it, as DeliveryWhole
	// does, and plays it as it arrives through the slot's Reply buffer, the cushion the stream over the
	// API played through when this was that stream. On a connection that still streams (voice.Offer),
	// it is that stream.
	DeliveryStream Delivery = "stream"

	// DeliveryEarly fetches the reply from its url as soon as Home Assistant says it can be, while the
	// agent is still writing it, and plays it as it arrives through the Reply buffer. It starts
	// soonest, and it can pause where the agent is slower than the speech, mostly between sentences,
	// since that is where text to speech cuts it.
	DeliveryEarly Delivery = "early"
)

// Label is how the setting is shown.
func (d Delivery) Label() string {
	switch d {
	case DeliveryWhole:
		return "Whole file"
	case DeliveryStream:
		return "Streamed"
	case DeliveryEarly:
		return "Early"
	}
	return string(d)
}

// Tone is the sound a wake word makes when it fires.
type Tone string

const (
	// ToneHA is the Home Assistant satellites' own wake sound, the default (hardware/speaker/clips.go).
	ToneHA Tone = "home_assistant"

	// ToneNone is silence: the ring is feedback enough for some people.
	ToneNone Tone = "none"

	// ToneChirp is two quick rising notes.
	ToneChirp Tone = "chirp"

	// ToneDing is one longer note, for somewhere noisy.
	ToneDing Tone = "ding"

	// ToneRise is three ascending notes, the most conspicuous of them.
	ToneRise Tone = "rise"
)

// Label is how the setting is shown.
func (t Tone) Label() string {
	switch t {
	case ToneHA:
		return "Home Assistant"
	case ToneNone:
		return "None"
	case ToneChirp:
		return "Chirp"
	case ToneDing:
		return "Ding"
	case ToneRise:
		return "Rise"
	}
	return string(t)
}
