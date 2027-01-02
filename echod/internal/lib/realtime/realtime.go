// Package realtime is a speech-to-speech session with a model: the microphone goes up as it is heard, and
// the answer comes back as speech, as it is made, with no speech-to-text or text-to-speech in between.
// OpenAI's Realtime API and xAI's (which speaks the same events) and Google's Gemini Live are spoken here.
//
// The device decides when somebody has finished speaking, as it does for every other assistant: the
// provider's own detection of speech is turned off, and EndOfSpeech asks for the answer. That keeps the
// turn, the follow-up and the stop word the device's, whoever answers.
//
// Only the functions a session is given are offered to the model, and none of a provider's own tools (a
// web search of its own, code, files) are ever turned on: what a turn may do is decided on the device.
package realtime

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

// Providers.
const (
	OpenAI = "openai"
	XAI    = "xai"
	Gemini = "gemini"
)

// Function is a function the model may call.
type Function struct {
	Name        string
	Description string
	Parameters  map[string]any
}

// Config is a session to open.
type Config struct {
	Provider string
	Key      string
	// Endpoint, when set, is used in place of the provider's own address: a relay on the home network
	// that holds the key, say. The key is sent only to the provider's own address, or to an endpoint
	// given with one.
	Endpoint     string
	Model        string
	Voice        string
	Instructions string
	// Earlier is what was said in the sessions before this one, or nothing: words for the model to know,
	// which it is given as the session is set up, so that it does not take them for something said now.
	Earlier   string
	Functions []Function
}

// Kinds of event.
const (
	Heard     = "heard"     // what was heard, transcribed (Text)
	Saying    = "saying"    // a piece of the answer's words (Text)
	Said      = "said"      // the answer's words, whole (Text)
	Audio     = "audio"     // a piece of the answer's speech (PCM, Rate), with what was heard so far (Text) where Heard is yet to come
	Call      = "call"      // the model calls a function (CallID, Name, Args)
	Calls     = "calls"     // the model's calls so far are all made: their results go back, then Continue
	Done      = "done"      // the answer is finished
	Empty     = "empty"     // nothing was heard: there is nothing to answer
	Failed    = "failed"    // the session failed (Err)
	Interrupt = "interrupt" // the provider ended its answer early (the device never asks it to)
	Accepted  = "accepted"  // the provider says it has taken the session as it was set up
	Counted   = "counted"   // what the provider counted going into an answer (TextTokens, CachedTokens)
)

// Event is something from the session.
type Event struct {
	Kind   string
	Text   string
	PCM    []int16
	Rate   int
	CallID string
	Name   string
	Args   string // JSON
	// Heard is what was heard so far, with a Saying whose provider sends it in pieces (Gemini): the answer's
	// words can come ahead of its audio, which brings the same as its Text.
	Heard string
	// Early is a Call that came while the person was still speaking, before EndOfSpeech: made without the
	// whole of what they ask for.
	Early bool
	Err   error
	// TextTokens is the text a provider counted going into an answer, in its tokens: the instructions and
	// the functions, and whatever of the conversation is text. CachedTokens is how many of them it had
	// kept from before, which it bills for less.
	TextTokens   int
	CachedTokens int
}

// codec is one provider's way of saying things.
type codec interface {
	// model is the model asked for: the one chosen, or the provider's own.
	model(c Config) string
	address(c Config) (string, http.Header, error)
	setup(c Config) []any
	// function is a function as setup sends it.
	function(f Function) map[string]any
	startOfSpeech() []any
	audio(pcm16k []int16) any
	endOfSpeech() []any
	toolResult(callID, name, output string) []any
	// note is words for the model's context that ask for no answer of their own, sent while the user's
	// turn is open (before endOfSpeech): the next answer has them. Nothing where it cannot be said now.
	note(text string) []any
	// goOn is what has the model go on once every call's result is in; nothing where it goes on by itself.
	goOn() []any
	// ready is whether a message says the session is set up, for a provider that says so (Gemini); a
	// provider that does not answers true to its first message, or to none (readyFirst).
	ready(msg []byte) bool
	readyFirst() bool
	read(msg []byte, emit func(Event))
}

// Session is one open session.
type Session struct {
	conn   *websocket.Conn
	codec  codec
	events chan Event

	wmu sync.Mutex
	// speaking is whether the person is, as far as the session has been told: from its opening, or
	// StartOfSpeech, until EndOfSpeech has been sent.
	speaking atomic.Bool
	closed   chan struct{}
	once     sync.Once
}

const (
	// maxMessage is the most one message from a provider may be: a second of speech, encoded, is under
	// a hundred kilobytes. With eventsKept, it bounds what a provider, or a relay posing as one, can make
	// the device hold.
	maxMessage = 1 << 20
	eventsKept = 64
	// writeWithin is how long one message may take to go.
	writeWithin = 10 * time.Second
	// dialWithin is how long the connection may take.
	dialWithin = 15 * time.Second
)

// ErrNoKey is a provider asked for with no key and no endpoint of its own.
var ErrNoKey = errors.New("realtime: no key")

// Refused is a provider refusing the model a session was to have: it has been retired, say, or its quota is
// used up. Another of its models may still answer. Nothing else is one: not a key it does not take, not a
// connection that failed or was lost, not an error of the provider's own.
type Refused struct{ Err error }

func (r *Refused) Error() string { return r.Err.Error() }
func (r *Refused) Unwrap() error { return r.Err }

// refusals are the words a model is refused in, in lower case. The words have to tell, since the codes do
// not: Gemini closes with 1011 both for a quota used up and for an error of its own. A close has room for 123
// bytes and Gemini's are cut off there, so each is from the front of what is said.
var refusals = []string{
	"exceeded your current quota",  // Gemini (close 1011) and OpenAI
	"resource has been exhausted",  // Gemini
	"is not found for api version", // Gemini (close 1008), as is the next
	"is not supported for bidigeneratecontent",
	"is not supported in the live api", // Gemini (close 1007), for a model that is no Live one
	"insufficient_quota",               // OpenAI's codes, in an error or a close
	"model_not_found",
}

// refusal is err as a Refused when what the provider said with it refuses the model, or else err as it is.
func refusal(err error, said string) error {
	said = strings.ToLower(said)
	for _, w := range refusals {
		if strings.Contains(said, w) {
			return &Refused{Err: err}
		}
	}
	return err
}

// closeWords is what the provider gave as its reason for closing the session, or nothing when err is no such
// close.
func closeWords(err error) string {
	var ce *websocket.CloseError
	if errors.As(err, &ce) {
		return ce.Text
	}
	return ""
}

// DefaultModel is the model a provider's session has when none is chosen, or "" for what is no provider.
func DefaultModel(provider string) string {
	cd, err := codecFor(provider)
	if err != nil {
		return ""
	}
	return cd.model(Config{})
}

// Wire is a function as a provider is sent it when a session opens, in JSON, for its size to be told; nothing
// for what is no provider. It is what goes: the setup is written by the same encoder, which leaves a
// character as it is and escapes only <, > and &.
func Wire(provider string, f Function) []byte {
	cd, err := codecFor(provider)
	if err != nil {
		return nil
	}
	b, _ := json.Marshal(cd.function(f))
	return b
}

// Dial opens a session and sends its setup. A model refused meanwhile is a Refused; a provider can also refuse
// it once the session is open, which comes as a Failed event with one.
func Dial(ctx context.Context, c Config) (*Session, error) {
	cd, err := codecFor(c.Provider)
	if err != nil {
		return nil, err
	}
	addr, header, err := cd.address(c)
	if err != nil {
		return nil, err
	}
	d := websocket.Dialer{HandshakeTimeout: dialWithin, Proxy: nil}
	ctx, cancel := context.WithTimeout(ctx, dialWithin)
	defer cancel()
	conn, resp, err := d.DialContext(ctx, addr, header)
	if err != nil {
		if resp != nil {
			err := fmt.Errorf("realtime: %s answered %s", c.Provider, resp.Status)
			// The key's fault, or the provider's own, whatever it says with it.
			if s := resp.StatusCode; s == http.StatusUnauthorized || s == http.StatusForbidden || s >= 500 {
				return nil, err
			}
			said, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<10))
			return nil, refusal(err, string(said))
		}
		return nil, fmt.Errorf("realtime: %s: %w", c.Provider, scrub(err, c.Key))
	}
	conn.SetReadLimit(maxMessage)
	s := &Session{conn: conn, codec: cd, events: make(chan Event, eventsKept), closed: make(chan struct{})}
	setup := cd.setup(c)
	if err := s.write(setup[0]); err != nil {
		_ = conn.Close()
		return nil, err
	}
	// A provider that says when it is set up is waited for before anything else is sent.
	if !cd.readyFirst() {
		_ = conn.SetReadDeadline(time.Now().Add(dialWithin))
		for {
			_, msg, err := conn.ReadMessage()
			if err != nil {
				_ = conn.Close()
				return nil, refusal(fmt.Errorf("realtime: %s did not finish setting up: %w", c.Provider, scrub(err, c.Key)), closeWords(err))
			}
			if cd.ready(msg) {
				break
			}
			var e []Event
			cd.read(msg, func(ev Event) { e = append(e, ev) })
			for _, ev := range e {
				if ev.Kind == Failed {
					_ = conn.Close()
					return nil, ev.Err
				}
			}
		}
		_ = conn.SetReadDeadline(time.Time{})
	}
	for _, m := range setup[1:] {
		if err := s.write(m); err != nil {
			_ = conn.Close()
			return nil, err
		}
	}
	s.speaking.Store(true)
	go s.readLoop()
	return s, nil
}

func codecFor(provider string) (codec, error) {
	switch provider {
	case OpenAI:
		return openAI{base: "wss://api.openai.com/v1/realtime", defaultModel: "gpt-realtime", defaultVoice: "marin", transcribe: "gpt-4o-mini-transcribe", counts: true}, nil
	case XAI:
		return openAI{base: "wss://api.x.ai/v1/realtime", defaultModel: "grok-voice", defaultVoice: "Ara"}, nil
	case Gemini:
		return &gemini{heard: new(strings.Builder)}, nil
	}
	return nil, fmt.Errorf("realtime: not a provider: %q", provider)
}

// endpoint is the address to use: the provider's own, or a relay of the user's own, which has to be a
// secure one (wss://), since the voice and what is said go through it. Insecure lets a test use ws://, and
// the key never goes to such an address.
func endpoint(c Config, own string) (addr string, keyOK bool, err error) {
	if c.Endpoint == "" {
		return own, true, nil
	}
	u, err := url.Parse(c.Endpoint)
	if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "wss" && !(Insecure && u.Scheme == "ws")) {
		return "", false, errors.New("realtime: the relay is not a wss:// address")
	}
	return c.Endpoint, u.Scheme == "wss", nil
}

// Insecure lets a relay be a plain ws:// address, for the tests' servers only.
var Insecure = false

// Events is what the session says, until it closes.
func (s *Session) Events() <-chan Event { return s.events }

// StartOfSpeech opens a new user turn on an already-open session (e.g. a follow-up after EndOfSpeech).
func (s *Session) StartOfSpeech() error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	s.speaking.Store(true)
	for _, m := range s.codec.startOfSpeech() {
		if err := s.writeLocked(m); err != nil {
			return err
		}
	}
	return nil
}

// Audio sends a piece of the microphone, 16 kHz.
func (s *Session) Audio(pcm16k []int16) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	m := s.codec.audio(pcm16k)
	if m == nil {
		return nil
	}
	return s.writeLocked(m)
}

// EndOfSpeech says the person has finished, and asks for the answer.
func (s *Session) EndOfSpeech() error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	for _, m := range s.codec.endOfSpeech() {
		if err := s.writeLocked(m); err != nil {
			return err
		}
	}
	// After the writes: one can wait on the network for seconds, and a call read meanwhile was made without
	// the end of speech. What answers it cannot be read before the write is done.
	s.speaking.Store(false)
	return nil
}

// ToolResult answers a function call. The model goes on once Continue is sent, after every call of the
// response that made them is answered.
func (s *Session) ToolResult(callID, name, output string) error {
	for _, m := range s.codec.toolResult(callID, name, output) {
		if err := s.write(m); err != nil {
			return err
		}
	}
	return nil
}

// ErrNoteHeld says Note sent nothing: the provider cannot take a note outside the user's turn.
var ErrNoteHeld = errors.New("realtime: no open turn to put the note in")

// Note puts words in the conversation without asking for an answer, for the model to have in the next
// one: what a call still running when it was answered came to (#1084). It is sent while the person's turn
// is open, before EndOfSpeech, so it never cuts into an answer being spoken: Gemini's clientContent would
// (BidiGenerateContentClientContent: "a message here will interrupt any current model generation"), so
// Gemini has it as realtime text inside the turn's activity, which does not.
//
// ErrNoteHeld is returned when the provider had nowhere to put the note (Gemini with no open activity),
// so nothing was sent and the caller may keep the note for a later turn.
func (s *Session) Note(text string) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	msgs := s.codec.note(text)
	if len(msgs) == 0 && text != "" {
		return ErrNoteHeld
	}
	for _, m := range msgs {
		if err := s.writeLocked(m); err != nil {
			return err
		}
	}
	return nil
}

// Continue has the model go on, its calls answered.
func (s *Session) Continue() error {
	for _, m := range s.codec.goOn() {
		if err := s.write(m); err != nil {
			return err
		}
	}
	return nil
}

// Close ends the session at once.
func (s *Session) Close() error {
	var err error
	s.once.Do(func() {
		close(s.closed)
		err = s.conn.Close()
	})
	return err
}

func (s *Session) write(m any) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	return s.writeLocked(m)
}

func (s *Session) writeLocked(m any) error {
	select {
	case <-s.closed:
		return errors.New("realtime: closed")
	default:
	}
	_ = s.conn.SetWriteDeadline(time.Now().Add(writeWithin))
	return s.conn.WriteJSON(m)
}

func (s *Session) readLoop() {
	defer close(s.events)
	for {
		_, msg, err := s.conn.ReadMessage()
		if err != nil {
			select {
			case <-s.closed:
			default:
				s.emit(Event{Kind: Failed, Err: refusal(err, closeWords(err))})
			}
			return
		}
		s.take(msg)
	}
}

func (s *Session) emit(e Event) {
	select {
	case s.events <- e:
	case <-s.closed:
	}
}

// take is a message from the provider as events. Whether its calls are early is as it is read, not as an
// event is taken from the channel, which can be after the speech has ended; and once for all of them.
func (s *Session) take(msg []byte) {
	early := s.speaking.Load()
	s.codec.read(msg, func(e Event) {
		e.Early = e.Kind == Call && early
		s.emit(e)
	})
}

// scrub takes a key out of an error, which can quote the address it was in.
func scrub(err error, key string) error {
	if key == "" || !strings.Contains(err.Error(), key) {
		return err
	}
	return errors.New(strings.ReplaceAll(err.Error(), key, "<key>"))
}

// pcmBase64 is samples as little-endian bytes, in base64.
func pcmBase64(pcm []int16) string {
	b := make([]byte, 2*len(pcm))
	for i, v := range pcm {
		binary.LittleEndian.PutUint16(b[2*i:], uint16(v))
	}
	return base64.StdEncoding.EncodeToString(b)
}

// pcmFrom is base64 little-endian bytes as samples.
func pcmFrom(s string) []int16 {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return nil
	}
	out := make([]int16, len(b)/2)
	for i := range out {
		out[i] = int16(binary.LittleEndian.Uint16(b[2*i:]))
	}
	return out
}

// upTo24k is 16 kHz speech at 24 kHz, two samples become three, by straight lines between them.
func upTo24k(in []int16) []int16 {
	if len(in) == 0 {
		return nil
	}
	out := make([]int16, 0, len(in)*3/2+1)
	for i := 0; i+1 < len(in); i += 2 {
		a, b := int32(in[i]), int32(in[i+1])
		c := b
		if i+2 < len(in) {
			c = int32(in[i+2])
		}
		out = append(out, int16(a), int16((a+2*b)/3), int16((2*b+c)/3))
	}
	if len(in)%2 == 1 {
		out = append(out, in[len(in)-1])
	}
	return out
}
