package voice

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"
	"github.com/ygelfand/go-esphome-device/api"
	"google.golang.org/protobuf/encoding/protowire"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
	"github.com/HuskerMinion/techo5/echod/internal/lib/agc"
)

// subscribeWakeWordAudio is ESPHome's VOICE_ASSISTANT_SUBSCRIBE_WAKE_WORD_AUDIO (1 << 3), which the
// protocol library this is built on predates: Home Assistant sets it on
// SubscribeVoiceAssistantRequest when it wants local wake word audio prepended to each turn.
const subscribeWakeWordAudio uint32 = 1 << 3

// wakeWordAudioDuration is how much microphone history leading up to a local wake word is sent ahead
// of the command when Home Assistant asks for it: the same two-second window confirming uses, up to
// the detection. wakeAudioTail more, after it, is wake word audio too.
const wakeWordAudioDuration = mic.Confirming

// wakeAudioTail is how much of what followed the detection still counts as the wake word. A detector
// fires before the word has quite ended, so wake audio ending at the detection cut its last sound
// off, and Home Assistant's wake word check (any 2026.12 verifier) turned real wakes down: on kept
// "Hey Alfred" clips, 21-26% passed ending at the detection and 53-75% ending 300 ms later (VoicePrint,
// 12-09). The command starts after it; Home Assistant's speech-to-text hears the wake audio too.
const wakeAudioTail = 300 * time.Millisecond

// waitWakeTail waits out what has not happened yet of wakeAudioTail, so the history holds it when the
// turn starts. A test stands in for it.
var waitWakeTail = time.Sleep

// wakeChimeFallback bounds how long a wake sound held for Home Assistant's Voice Support waits
// before playing anyway (#954). Voice Support normally answers in a few hundred milliseconds; if
// the app is slow or unreachable, the sound still plays after a second and the turn goes on without
// playing a second sound later. A test may shorten it.
var wakeChimeFallback = time.Second

// wakeAudioMin is the shortest clamped pre-detection window still worth sending to Voice Support:
// the length of a wake word with a little before it. When busyAt (for instance during or right
// after a phone call) or the ring's remaining room clamps the window below this, sending only the
// word's tail invites a false rejection, so the turn falls back to a plain start instead.
const wakeAudioMin = 1 * time.Second

// crossingWindow is how far apart a wake word's crossing and its turn's opening time may be and
// still match: long enough to cover a nearest-device or command-word wait, short enough not to reuse
// an earlier wake's score.
const crossingWindow = 5 * time.Second

// Field numbers on VoiceAssistantRequest (ID 90) added for Home Assistant 2026.12 Voice Support,
// encoded as unknown fields until go-esphome-device carries them.
const (
	fieldWakeWordID                protowire.Number = 6
	fieldWakeWordAudioBytes        protowire.Number = 7
	fieldWakeWordProbability       protowire.Number = 8
	fieldWakeWordProbabilityCutoff protowire.Number = 9
	fieldWakeWordAudioBytes2       protowire.Number = 10
)

// wakeStart is the turn-start request when Home Assistant asked for wake word audio: the connection
// the decision was made for, the phrase and active model id of the slot that fired, the exact
// wake-audio byte counts at the start of channel 0 and (when dual-channel) channel 1, and the
// detector's score and cutoff at crossing.
type wakeStart struct {
	conn        *esphome.Conn
	phrase      string
	id          string
	audioBytes  uint32
	audioBytes2 uint32
	probability float32
	cutoff      float32
}

// wakeCrossing is the score and cutoff a wake word slot crossed at, kept briefly until its turn opens.
// For an add-on wake word (wake1), addon is true, endSample is the exact monotonic history sample
// boundary reported via mic.sock seq+offset, and tail says whether Home Assistant wake word audio
// should wait for wakeAudioTail past endSample.
type wakeCrossing struct {
	probability float32
	cutoff      float32
	at          time.Time
	ended       time.Time // when the word itself ended, for a local engine that says (Amazon's); zero otherwise
	addon       bool
	endSample   uint64
	tail        bool
	token       uint64
}

// preOpenedAudio is a turn's history and live-frame subscription taken in start before queueing the
// VoiceAssistantRequest, so wake_word_audio_bytes matches the exact samples in pre even when the
// ring is only partially filled. ctx, cancel, and done let the start closure stop and wait for the
// turn's audio pump before emptying the send queue if the subscription changed before start ran.
// chimePlayed, when non-nil, closes when a wake sound held for Voice Support plays (#954), so the
// audio pump times tone hold and end-of-speech from the sound rather than from turn start.
type preOpenedAudio struct {
	frames      <-chan []int16
	pre         []int16
	unlisten    func()
	wakeSamples int
	lv          *agc.AGC
	at          time.Time
	ctx         context.Context
	cancel      context.CancelFunc
	done        chan struct{}
	chimePlayed <-chan struct{}
}

// WakeCrossed records the score and cutoff slot crossed its threshold at, so the turn that opens a
// moment later (after any nearest-device or command-word wait) can report them to Home Assistant.
// ended is when the word ended, or zero when the engine does not say: the turn's audio starts there
// where it would otherwise reach back a fixed time.
func (v *Voice) WakeCrossed(slot int, probability, cutoff float64, at, ended time.Time) {
	v.turn.wakeCrossed(slot, probability, cutoff, at, ended)
}

// WakeCrossedAddon records a wake1 add-on detection for slot with its exact monotonic history
// sample boundary (endSample) and tail flag, returning a unique token that the turn opened for this
// detection must carry so a stale detection can never be consumed by another woke start.
func (v *Voice) WakeCrossedAddon(slot int, probability, cutoff float64, endAt time.Time, endSample uint64, tail bool) uint64 {
	return v.turn.wakeCrossedAddon(slot, probability, cutoff, endAt, endSample, tail)
}

// DropWakeCrossing removes an unconsumed add-on crossing matching token (for example when a
// nearest-device claim is lost).
func (v *Voice) DropWakeCrossing(slot int, token uint64) {
	v.turn.dropWakeCrossing(slot, token)
}

func (c *conversation) wakeCrossed(slot int, probability, cutoff float64, at, ended time.Time) {
	c.crossingMu.Lock()
	defer c.crossingMu.Unlock()
	if c.crossings == nil {
		c.crossings = map[int]wakeCrossing{}
	}
	c.crossings[slot] = wakeCrossing{
		probability: float32(probability),
		cutoff:      float32(cutoff),
		at:          at,
		ended:       ended,
	}
}

func (c *conversation) wakeCrossedAddon(slot int, probability, cutoff float64, endAt time.Time, endSample uint64, tail bool) uint64 {
	tok := c.nextCrossing.Add(1)
	c.crossingMu.Lock()
	defer c.crossingMu.Unlock()
	if c.crossings == nil {
		c.crossings = map[int]wakeCrossing{}
	}
	c.crossings[slot] = wakeCrossing{
		probability: float32(probability),
		cutoff:      float32(cutoff),
		at:          endAt,
		addon:       true,
		endSample:   endSample,
		tail:        tail,
		token:       tok,
	}
	return tok
}

func (c *conversation) dropWakeCrossing(slot int, token uint64) {
	if token == 0 {
		return
	}
	c.crossingMu.Lock()
	defer c.crossingMu.Unlock()
	if cr, ok := c.crossings[slot]; ok && cr.token == token {
		delete(c.crossings, slot)
	}
}

// wordEndedAt is when the word of slot's wake heard at at ended, by its engine, or zero when that is not
// known. The crossing is left for the turn.
func (c *conversation) wordEndedAt(slot int, at time.Time) time.Time {
	c.crossingMu.Lock()
	defer c.crossingMu.Unlock()
	cr, ok := c.crossings[slot]
	if !ok || cr.addon || at.Sub(cr.at).Abs() > crossingWindow {
		return time.Time{}
	}
	return cr.ended
}

// crossingEntryFor consumes and returns the wakeCrossing recorded for slot. Local crossings match
// within crossingWindow of at when token is 0; add-on crossings match only the exact turn token
// returned by WakeCrossedAddon so a stale add-on detection can never be consumed by another woke
// start, and an add-on token never consumes a local crossing.
func (c *conversation) crossingEntryFor(slot int, at time.Time, token uint64) (wakeCrossing, bool) {
	c.crossingMu.Lock()
	defer c.crossingMu.Unlock()
	cr, ok := c.crossings[slot]
	if !ok || cr.at.IsZero() {
		return wakeCrossing{}, false
	}
	if cr.addon {
		if token == 0 || cr.token != token {
			return wakeCrossing{}, false
		}
		delete(c.crossings, slot)
		return cr, true
	}
	if token != 0 {
		return wakeCrossing{}, false
	}
	d := at.Sub(cr.at)
	if d < 0 {
		d = -d
	}
	if d > crossingWindow {
		return wakeCrossing{}, false
	}
	delete(c.crossings, slot)
	return cr, true
}

// subscribe updates the active Home Assistant connection and whether it asked for wake word audio.
// Serialized under subMu so an older connection unsubscribing or closing cannot clear a newer
// connection's subscription.
func (c *conversation) subscribe(conn *esphome.Conn, on bool, flags uint32) (old *esphome.Conn) {
	c.subMu.Lock()
	defer c.subMu.Unlock()

	if on {
		prev := c.conn.Swap(conn)
		if prev != nil && prev != conn {
			old = prev
		}
		if prev != conn {
			c.leftRun.Store(true)
		}
		c.setWakeWordAudio(flags&subscribeWakeWordAudio != 0)
		return old
	}
	if c.conn.Load() == conn {
		c.setWakeWordAudio(false)
	}
	return nil
}

// unsubscribe clears the active connection and its wake word audio state when conn closes, leaving a
// newer connection untouched.
func (c *conversation) unsubscribe(conn *esphome.Conn) {
	c.subMu.Lock()
	defer c.subMu.Unlock()

	if c.conn.CompareAndSwap(conn, nil) {
		c.setWakeWordAudio(false)
	}
}

// setWakeWordAudio records whether Home Assistant wants wake word audio on local wakes and logs once
// whenever that changes. Held with subMu.
func (c *conversation) setWakeWordAudio(on bool) {
	if c.wakeWordAudio.Swap(on) == on {
		return
	}
	if on {
		slog.Info("home assistant requested wake word audio")
	} else {
		slog.Info("home assistant stopped requesting wake word audio")
	}
}

// wakeAudioSub returns the active Home Assistant connection and whether it asked for wake word
// audio, read together under subMu so a concurrent subscribe cannot pair a new connection with the
// old flag.
func (c *conversation) wakeAudioSub() (*esphome.Conn, bool) {
	c.subMu.Lock()
	defer c.subMu.Unlock()
	return c.conn.Load(), c.wakeWordAudio.Load()
}

// willCheckWake reports whether a local wake word in slot will be checked by Home Assistant's Voice
// Support once its turn opens (#954). Safe to call off the conversation goroutine (ChimeNow runs on
// the wake engine's goroutine). When true, ChimeNow stays silent and the turn holds the wake sound
// until Home Assistant moves the run on to speech-to-text or wakeChimeFallback elapses.
//
// Mirrors start()'s wake-audio eligibility as far as detection-time state allows, including the
// busyAt window clamp (via busyAtNS) and minimum ring depth (via ringSamples). Conditions that can
// only change or become known during the Nearest window (overTurn, afterWatch, or a mid-window
// subscription change) are handled by start() chiming immediately whenever it falls back to a plain
// start.
func (c *conversation) willCheckWake(slot int) bool {
	if c == nil || !c.wakeWordAudio.Load() || !haAnswers(slot) || c.micBusy() || c.isAddonSlot(slot) {
		return false
	}
	if (c.ha.ready == nil && c.ha.vs == nil) || !c.ha.Ready() {
		return false
	}
	phrase, _ := c.phraseFor(slot)
	if phrase == "" || c.wordID(slot) == "" {
		return false
	}
	if ns := c.busyAtNS.Load(); ns != 0 {
		now := time.Now()
		if c.now != nil {
			now = c.now()
		}
		if now.Sub(time.Unix(0, ns))-watchTick < wakeAudioMin {
			return false
		}
	}
	return c.ringSamples() >= samplesIn(wakeAudioMin)
}

// wantsWakeAudio reports whether a turn opened by n on Home Assistant should prepend wake word audio.
// Only local wake words with a phrase and active model id qualify: follow-ups, HA start_conversation,
// button starts, runs that continued or waited on an HA wake-word run, and wake words won while a
// device in the contest had a turn running (#102) never send wake audio.
func (c *conversation) wantsWakeAudio(n nextTurn, phrase string, slot int) bool {
	// Microphones that are a call's, a camera talkback's or muted now send nothing from just before.
	return c.wakeWordAudio.Load() && !c.micBusy() &&
		n.woke && !n.followUp && !n.asked && !n.continued && !n.afterWatch && !n.confirmed && !n.overTurn &&
		phrase != "" && c.wordID(slot) != ""
}

// wakeAudioDuration is how much pre-detection wake audio may be sent for a detection at at that is
// starting after later: up to wakeWordAudioDuration, never reaching back past busyAt plus one
// watchTick (busyAt is only refreshed on the evWatch tick, so a call, camera talkback, or mute can
// end up to one tick after it) or past what the ring can hold ahead of after. When that clamp leaves
// less than wakeAudioMin, it returns zero so the turn sends a plain start instead of a clipped word.
func (c *conversation) wakeAudioDuration(at time.Time, after time.Duration) time.Duration {
	d := wakeWordAudioDuration
	if !c.busyAt.IsZero() {
		d = min(d, max(at.Sub(c.busyAt)-watchTick, 0))
	}
	d = min(d, max(mic.Held-after, 0))
	if d < wakeAudioMin {
		return 0
	}
	return d
}

// encodeWakeRequestFields wire-encodes VoiceAssistantRequest fields 6 through 10, omitting zero
// values as proto3 does.
func encodeWakeRequestFields(w wakeStart) []byte {
	var b []byte
	if w.id != "" {
		b = protowire.AppendTag(b, fieldWakeWordID, protowire.BytesType)
		b = protowire.AppendString(b, w.id)
	}
	if w.audioBytes > 0 {
		b = protowire.AppendTag(b, fieldWakeWordAudioBytes, protowire.VarintType)
		b = protowire.AppendVarint(b, uint64(w.audioBytes))
	}
	if w.probability > 0 {
		b = protowire.AppendTag(b, fieldWakeWordProbability, protowire.Fixed32Type)
		b = protowire.AppendFixed32(b, math.Float32bits(w.probability))
	}
	if w.cutoff > 0 {
		b = protowire.AppendTag(b, fieldWakeWordProbabilityCutoff, protowire.Fixed32Type)
		b = protowire.AppendFixed32(b, math.Float32bits(w.cutoff))
	}
	if w.audioBytes2 > 0 {
		b = protowire.AppendTag(b, fieldWakeWordAudioBytes2, protowire.VarintType)
		b = protowire.AppendVarint(b, uint64(w.audioBytes2))
	}
	return b
}

// wakeStartRequest builds the VoiceAssistantRequest for a turn with wake word audio.
func wakeStartRequest(w wakeStart) *api.VoiceAssistantRequest {
	req := &api.VoiceAssistantRequest{
		Start:          true,
		WakeWordPhrase: w.phrase,
		AudioSettings:  audioSettings(),
	}
	if extra := encodeWakeRequestFields(w); len(extra) > 0 {
		req.ProtoReflect().SetUnknown(extra)
	}
	return req
}

// errWakeAudioChanged is returned by startWithWake when Home Assistant stopped asking for wake
// word audio or a new connection replaced the old one after start already decided to prepend wake
// audio. The start closure treats this error by stopping the turn's audio pump, emptying the queued
// wake audio, and ending the turn quietly rather than streaming to a subscriber that did not ask or
// signaling a failure.
var errWakeAudioChanged = errors.New("wake word audio subscription changed before turn start")

// sendWakeRequest writes a wake-audio VoiceAssistantRequest on conn; a test stands in for it.
var sendWakeRequest = func(conn *esphome.Conn, req *api.VoiceAssistantRequest) error {
	return conn.Send(req)
}

// startWithWake sends VoiceAssistantRequest with wake word audio fields 6 through 10 on Home
// Assistant's connection directly, as startWatch sends its own request. When no wake audio is being
// sent it delegates to VoiceSatellite.StartTurn so the request is byte-for-byte what it has always
// been. When wake audio was prepared, it sends only if wake word audio is still on and the
// connection matches the one start decided for; otherwise it returns errWakeAudioChanged so the
// turn stops its audio pump, discards the queued wake audio, and ends quietly.
func (c *conversation) startWithWake(w wakeStart) error {
	if w.audioBytes == 0 || w.id == "" {
		return c.vs.StartTurn(w.phrase, audioSettings())
	}
	conn, want := c.wakeAudioSub()
	if conn == nil || !c.vs.Subscribed() {
		return esphome.ErrNoSubscriber
	}
	if !want || conn != w.conn {
		return errWakeAudioChanged
	}
	return sendWakeRequest(conn, wakeStartRequest(w))
}
