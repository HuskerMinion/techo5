package addonapi

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"syscall"
)

// Live voice ("talk1"): an add-on with the talk capability answers a wake word the owner gave it, as an
// assistant of its own. The device opens every turn, and only a person in the room can: with the wake word
// or a button. The add-on hears the room from then until the turn ends, and speaks back while it hears.
//
// A turn is one connection to a socket of its own (TalkStart.Socket). Up come MicFrames, down go TalkVoices.
// What the two say about the turn (talk.state, talk.flush, talk.end) goes over the API socket, with the
// turn's number in it, so a word about a turn already over changes nothing.
//
// The add-on hears the room only while the turn is open. It stops at once with talk.end, and with whatever
// else ends the turn, also while voice sent before is still being played.

// LevelTalk1 is the catalog requires level for live voice (talk).
const LevelTalk1 = "talk1"

// CapTalk lets an add-on answer a wake word: it hears the room during a turn, and may send that sound off
// the device. Its consent line is drawn in bold.
const CapTalk = "talk"

// TalkTerms is addon.json's "talk": where the sound of a turn goes, every service it can be sent to by name,
// which the consent screen shows in the author's words.
type TalkTerms struct {
	Sends string `json:"sends"`
}

// Valid checks the author's words, as the assistant's "sends" is checked.
func (t *TalkTerms) Valid() error {
	if t == nil {
		return nil
	}
	if err := assistantWords(t.Sends, MaxAssistantSends); err != nil {
		return fmt.Errorf(`talk's "sends", where what it hears goes, %w`, err)
	}
	return nil
}

// Ops, with talk.
const (
	OpTalkReady = "talk.ready"
	OpTalkState = "talk.state"
	OpTalkFlush = "talk.flush"
	OpTalkEnd   = "talk.end"
)

// Events, with talk.
const (
	EventTalkStart = "talk.start" // a turn opened: TalkStart
	EventTalkEnded = "talk.ended" // it is over, whoever ended it: TalkEnded
)

// TalkReady is talk.ready: whether the add-on can take a turn now. Until it says so it can't, and a new API
// connection starts over. A turn asked for meanwhile fails with the device's own tone, and no sound leaves.
type TalkReady struct {
	Ready bool `json:"ready"`
	// Reason is why not, in a few words for the setup page ("Not signed in").
	Reason string `json:"reason,omitempty"`
}

// TalkStart is a turn that opened.
type TalkStart struct {
	Turn uint32 `json:"turn"` // from 1 up
	// Socket is the name of the turn's Unix stream socket, in the folder of TECHO5_ADDON_API. It is there
	// before this event is sent, takes one connection, and is never used for another turn, so an add-on slow
	// to connect can't join the next one.
	Socket string `json:"socket"`
	// Language is the device's, as in "en-US".
	Language string `json:"language"`
	// Seconds is the longest the turn may last: the device's own limit, or what is left of the day's.
	Seconds int `json:"seconds"`
	// NearSpeech is whether this device can tell a person talking over its speaker (TalkFlagNearSpeech).
	NearSpeech bool `json:"near_speech"`
}

// What the add-on is doing, for the ring and the screen (TalkState).
const (
	TalkListening = "listening"
	TalkThinking  = "thinking"
	TalkSpeaking  = "speaking"
)

// TalkState is talk.state. The device shows TalkSpeaking for as long as voice is being heard, whatever is
// said here, and the state said last once it is done.
type TalkState struct {
	Turn  uint32 `json:"turn"`
	State string `json:"state"`
}

// TalkStated is its answer: how the answer being played is getting on.
type TalkStated struct {
	PlayedMS   int `json:"played_ms"`
	BufferedMS int `json:"buffered_ms"` // read by the device and not heard yet
}

// TalkFlush is talk.flush: the voice not played yet is dropped, and the conversation goes on.
type TalkFlush struct {
	Turn uint32 `json:"turn"`
}

// TalkFlushed is its answer.
type TalkFlushed struct {
	// PlayedMS is how much of the answer was heard: where to tell the model it was cut off. An answer goes
	// from its first TalkVoice to the one marked last; asked between two, this is about the one before.
	PlayedMS int `json:"played_ms"`
	// DroppedMS is how much the device had read and will not play. What was still on its way is not in it.
	DroppedMS int `json:"dropped_ms"`
	// Epoch goes on every TalkVoice from here on. One with an epoch before it is dropped unlooked at, and one
	// with an epoch not given out yet ends the turn (TalkEndError).
	Epoch uint32 `json:"epoch"`
}

// TalkEnd is talk.end: the add-on is done with the turn. The room's sound stops at once. Voice already sent
// is still played: the device reads the turn's socket to its end, for a few seconds at most. It is answered
// right away, and talk.ended follows once the voice has been heard.
type TalkEnd struct {
	Turn   uint32 `json:"turn"`
	Reason string `json:"reason,omitempty"` // for the log, in a few words
	// Failed has the device drop the voice and play its failure tone, and the turn ends as TalkEndError.
	Failed bool `json:"failed,omitempty"`
}

// Why a turn ended (TalkEnded).
const (
	TalkEndDone    = "done"    // the add-on's own talk.end, not Failed
	TalkEndStopped = "stopped" // the person: the stop word, a button, another wake word
	TalkEndTaken   = "taken"   // a call, an alarm, a timer or an announcement
	TalkEndMuted   = "muted"
	TalkEndTime    = "time"  // TalkStart.Seconds are used up
	TalkEndError   = "error" // the add-on failed, hung, broke the format or never connected
)

// TalkEnded is a turn that is over.
type TalkEnded struct {
	Turn   uint32 `json:"turn"`
	Reason string `json:"reason"`
}

// The sound's format. Up is room audio's (MicFrame): 16 kHz mono in 20 ms frames, echo canceled.
const (
	// TalkHeaderSize is the header in front of each TalkVoice, big-endian:
	//
	//	epoch   uint32  bytes 0..3   TalkFlushed.Epoch, 0 before the turn's first flush
	//	rate    uint32  bytes 4..7   the samples' rate, one of TalkRates; another one within an epoch ends the
	//	                             turn (TalkEndError)
	//	flags   uint16  bytes 8..9   TalkFlagLast
	//	samples uint16  bytes 10..11 how many 16-bit little-endian mono samples follow, TalkMaxSamples at most
	TalkHeaderSize = 12
	// TalkMaxSamples is the most samples in one TalkVoice: 100 ms at 48 kHz.
	TalkMaxSamples = 4800
)

// TalkRates are the rates a TalkVoice may have.
var TalkRates = []int{16000, 24000, 48000}

// Flags on a frame up, beside MicFlagSpeakerPlaying.
const (
	// TalkFlagNearKnown is set while the device can tell a person from its own speaker in this frame.
	TalkFlagNearKnown uint16 = 1 << 2
	// TalkFlagNearSpeech is set while a person talks over the speaker. It means nothing without
	// TalkFlagNearKnown, and is a hint: a loud answer can set it.
	TalkFlagNearSpeech uint16 = 1 << 3
)

// TalkFlagLast is on the last TalkVoice of an answer: once it is heard, the turn listens again. A TalkVoice
// may have it and no samples.
const TalkFlagLast uint16 = 1 << 0

// NearSpeech is whether a person talks over the speaker in this frame, and whether the device can tell.
func (f MicFrame) NearSpeech() (near, known bool) {
	known = f.Flags&TalkFlagNearKnown != 0
	return known && f.Flags&TalkFlagNearSpeech != 0, known
}

// TalkVoice is a piece of the add-on's voice.
type TalkVoice struct {
	Epoch   uint32
	Rate    int
	Last    bool
	Samples []int16
}

func talkRate(rate int) bool {
	for _, r := range TalkRates {
		if r == rate {
			return true
		}
	}
	return false
}

// WriteTalkVoice writes one piece to w, in one write.
func WriteTalkVoice(w io.Writer, v TalkVoice) error {
	if !talkRate(v.Rate) {
		return fmt.Errorf("addonapi: talk voice at %d Hz, want one of %v", v.Rate, TalkRates)
	}
	if len(v.Samples) > TalkMaxSamples {
		return fmt.Errorf("addonapi: talk voice has %d samples, at most %d", len(v.Samples), TalkMaxSamples)
	}
	if len(v.Samples) == 0 && !v.Last {
		return errors.New("addonapi: talk voice with no samples")
	}
	b := make([]byte, TalkHeaderSize+2*len(v.Samples))
	binary.BigEndian.PutUint32(b[0:4], v.Epoch)
	binary.BigEndian.PutUint32(b[4:8], uint32(v.Rate))
	if v.Last {
		binary.BigEndian.PutUint16(b[8:10], TalkFlagLast)
	}
	binary.BigEndian.PutUint16(b[10:12], uint16(len(v.Samples)))
	for i, s := range v.Samples {
		binary.LittleEndian.PutUint16(b[TalkHeaderSize+2*i:], uint16(s))
	}
	_, err := w.Write(b)
	return err
}

// ReadTalkVoice reads one piece from r. A header out of bounds is an error before any sample is read, and
// the stream can't be read on from it.
func ReadTalkVoice(r io.Reader) (TalkVoice, error) {
	var h [TalkHeaderSize]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return TalkVoice{}, err
	}
	rate, flags := binary.BigEndian.Uint32(h[4:8]), binary.BigEndian.Uint16(h[8:10])
	n := int(binary.BigEndian.Uint16(h[10:12]))
	v := TalkVoice{Epoch: binary.BigEndian.Uint32(h[0:4]), Last: flags&TalkFlagLast != 0}
	if rate > 1<<20 || !talkRate(int(rate)) {
		return TalkVoice{}, fmt.Errorf("addonapi: talk voice header claims %d Hz", rate)
	}
	if n > TalkMaxSamples || n == 0 && !v.Last {
		return TalkVoice{}, fmt.Errorf("addonapi: talk voice header claims %d samples", n)
	}
	v.Rate = int(rate)
	b := make([]byte, 2*n)
	if _, err := io.ReadFull(r, b); err != nil {
		if errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF // the header was there
		}
		return TalkVoice{}, err
	}
	v.Samples = make([]int16, n)
	for i := range v.Samples {
		v.Samples[i] = int16(binary.LittleEndian.Uint16(b[2*i:]))
	}
	return v, nil
}

// Talk is the add-on's end of one turn. One goroutine may Hear while one other Says; Flush, State, End and
// Fail may be called from any.
type Talk struct {
	Turn uint32

	c    *Client
	conn net.Conn
	mic  *MicReader

	mu    sync.Mutex // epoch and ended, and a voice going out whole
	epoch uint32
	ended bool
}

// DialTalk joins the turn a talk.start event opened. dir is the folder its socket is in, empty for
// that of TECHO5_ADDON_API.
func (c *Client) DialTalk(ctx context.Context, st TalkStart, dir string) (*Talk, error) {
	if dir == "" {
		api := os.Getenv(EnvSocket)
		if api == "" {
			return nil, fmt.Errorf("addonapi: %s is not set and no folder was given", EnvSocket)
		}
		dir = filepath.Dir(api)
	}
	if st.Socket == "" || st.Socket != filepath.Base(st.Socket) {
		return nil, fmt.Errorf("addonapi: turn %d names no socket", st.Turn)
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", filepath.Join(dir, st.Socket))
	if err != nil {
		return nil, err
	}
	return &Talk{Turn: st.Turn, c: c, conn: conn, mic: NewMicReader(conn)}, nil
}

// Hear is the next 20 ms of the room, into dst as MicReader.ReadFrameInto has it. The turn's end is io.EOF.
func (t *Talk) Hear(dst []int16) (MicFrame, error) {
	f, err := t.mic.ReadFrameInto(dst)
	if errors.Is(err, syscall.ECONNRESET) { // it ended with some of the voice unread
		err = io.EOF
	}
	return f, err
}

// Say sends some of the answer, of any length, and with last its end. The device keeps a few seconds and
// then makes the sender wait. At a flush it reads on and drops, so a Say waiting then comes back.
func (t *Talk) Say(samples []int16, rate int, last bool) error {
	t.mu.Lock()
	epoch := t.epoch
	t.mu.Unlock()
	for {
		n := min(len(samples), TalkMaxSamples)
		v := TalkVoice{Rate: rate, Samples: samples[:n], Last: last && n == len(samples)}
		if n == 0 && !v.Last {
			return nil
		}
		t.mu.Lock()
		if t.ended {
			t.mu.Unlock()
			return net.ErrClosed
		}
		if t.epoch != epoch { // flushed meanwhile: the rest is not wanted
			t.mu.Unlock()
			return nil
		}
		v.Epoch = epoch
		err := WriteTalkVoice(t.conn, v)
		t.mu.Unlock()
		if samples = samples[n:]; err != nil || len(samples) == 0 {
			return err
		}
	}
}

// Flush drops the voice not heard yet, whatever a Say under way has left with it.
func (t *Talk) Flush(ctx context.Context) (TalkFlushed, error) {
	var out TalkFlushed
	if err := t.c.Call(ctx, OpTalkFlush, TalkFlush{t.Turn}, &out); err != nil {
		return out, err
	}
	t.mu.Lock()
	t.epoch = max(t.epoch, out.Epoch) // two flushes at once may be answered in either order
	t.mu.Unlock()
	return out, nil
}

// State says what the add-on is doing: TalkListening, TalkThinking or TalkSpeaking.
func (t *Talk) State(ctx context.Context, state string) (TalkStated, error) {
	var out TalkStated
	err := t.c.Call(ctx, OpTalkState, TalkState{t.Turn, state}, &out)
	return out, err
}

// End ends the turn once what was sent has been heard. Nothing can be said after it.
func (t *Talk) End(ctx context.Context, reason string) error {
	// The sound's end goes out before the word that there is no more of it: they are two sockets.
	t.mu.Lock()
	t.ended = true
	if w, ok := t.conn.(interface{ CloseWrite() error }); ok {
		_ = w.CloseWrite()
	}
	t.mu.Unlock()
	return t.c.Call(ctx, OpTalkEnd, TalkEnd{Turn: t.Turn, Reason: reason}, nil)
}

// Fail ends the turn at once with the device's failure tone, whatever was left to say.
func (t *Talk) Fail(ctx context.Context, reason string) error {
	return t.c.Call(ctx, OpTalkEnd, TalkEnd{Turn: t.Turn, Reason: reason, Failed: true}, nil)
}

// Close leaves the turn, which ends it if it is still open.
func (t *Talk) Close() error { return t.conn.Close() }

// TalkReady tells the device whether the add-on can take a turn, and if not why.
func (c *Client) TalkReady(ctx context.Context, ready bool, reason string) error {
	return c.Call(ctx, OpTalkReady, TalkReady{ready, reason}, nil)
}

// TalkStartOf is a talk.start event's turn, and TalkEndedOf a talk.ended one's.
func TalkStartOf(e Event) (st TalkStart, ok bool) {
	ok = e.Event == EventTalkStart && json.Unmarshal(e.Data, &st) == nil
	return st, ok
}

func TalkEndedOf(e Event) (en TalkEnded, ok bool) {
	ok = e.Event == EventTalkEnded && json.Unmarshal(e.Data, &en) == nil
	return en, ok
}
