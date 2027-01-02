package addonapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"runtime"
	"sync"
	"time"
)

// Client is an add-on's connection to the daemon. It is safe for use from several goroutines: requests
// may be in flight at once, and events arrive on Events in the order they were sent.
type Client struct {
	conn    net.Conn
	welcome Welcome

	wmu sync.Mutex // one frame written at a time

	mu      sync.Mutex
	next    uint64
	pending map[uint64]chan Response
	err     error     // why the connection ended, once it has
	ended   sync.Once // ends the state once, whoever gets there first: see end

	events chan Event
	done   chan struct{}

	// evc is where the read loop hands event frames to the dispatcher, which is the only sender
	// on the event channels below: see dispatch.
	evc chan rawEvent

	// media, once WatchMedia has made it, is where media.state events go instead of events.
	media chan MediaState
	// screen, once WatchScreen has made it, is where touch, swipe, back and screen.state go.
	screen chan ScreenEvent
	// panel, once WatchPanel has made it, is where panel.state, panel.touch and panel.key go.
	panel chan PanelEvent
	// voice, once WatchVoice has made it, is where voice events go.
	voice chan VoiceEvent
}

// ErrClosed is a request on a connection that has ended.
var ErrClosed = errors.New("addonapi: the connection to the daemon has ended")

// eventsQueue is how many events the client holds of its own accord before the dispatcher waits
// on the next one: an add-on that reads nothing finds its queue full here first, and the daemon
// hangs up on it before that.
const eventsQueue = 64

// Dial connects to the daemon at path, or at TECHO5_ADDON_API when path is empty, and says hello.
// An add-on started with TECHO5_ADDON_STDIO=1 and no socket to name — the Panel's, whose host runs it
// as a wasm module with no socket to dial — rides its standard input and output instead; the frames
// are the same either way.
func Dial(ctx context.Context, path string) (*Client, error) {
	if path == "" {
		path = os.Getenv(EnvSocket)
	}
	if path == "" {
		if os.Getenv(EnvStdio) == "1" {
			return NewRW(ctx, Stdio())
		}
		return nil, fmt.Errorf("addonapi: %s is not set: the add-on was not started with the API (its addon.json says \"api\": 1?)", EnvSocket)
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", path)
	if err != nil {
		return nil, err
	}
	return newClient(ctx, conn)
}

// newClient says hello and starts reading conn: what Dial does once it has a socket, and NewRW does
// over any stream wrapped as one. hello goes out before the read loop starts, not after: on a
// single-threaded runtime — a wasm module on wasip1, which is how the Panel runs its add-ons — a
// blocking read of the stream parks the whole program, not just the goroutine doing the reading,
// so a reader started first would freeze the module before its first frame reached the stream and
// nothing would ever wake it to write it. hello rides out alone; the welcome waits in the stream
// for the loop that reads it. On a socket, where a read parks only its own goroutine, the same
// order costs nothing: the answer cannot arrive before the call that asked for it.
func newClient(ctx context.Context, conn net.Conn) (*Client, error) {
	c := &Client{conn: conn, pending: map[uint64]chan Response{}, events: make(chan Event, eventsQueue), done: make(chan struct{}), evc: make(chan rawEvent)}
	if pc, ok := conn.(*pipeConn); ok {
		// A stream's write timeout ends the stream, and that close may wake the read loop at
		// once — so the client has already ended its own state by then, ErrClosed and no more:
		// see pipeConn.onWriteTimeout and end.
		pc.onWriteTimeout = func() { c.end(ErrClosed) }
	}
	id, ch, err := c.send(ctx, OpHello, Hello{API: Version})
	if err != nil {
		c.Close()
		return nil, err
	}
	go c.dispatch()
	go c.read()
	if err := c.wait(ctx, id, ch, &c.welcome); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

// Welcome is what the daemon answered to hello: its API level, the capabilities granted, the device,
// and the add-on's settings.
func (c *Client) Welcome() Welcome { return c.welcome }

// Events are what the daemon sends of its own accord. The channel is closed when the connection ends.
// An add-on that does not read them is disconnected once the daemon's queue for it is full.
func (c *Client) Events() <-chan Event { return c.events }

// Done is closed when the connection has ended; Err then says why.
func (c *Client) Done() <-chan struct{} { return c.done }

// Err is why the connection ended, or nil while it is up.
func (c *Client) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// Close ends the connection. It ends the client's own state as it closes, without waiting for the
// read loop to notice: a full event queue can leave that loop handing a frame to the dispatcher and
// the dispatcher waiting on the queue, with the end of the stream unread behind them, and closing
// the stream under them wakes neither — Done and the event channels end here, so a full queue can
// never hold the end off, EOF read or not.
func (c *Client) Close() error {
	c.end(ErrClosed)
	return c.conn.Close()
}

// end ends the client's own state: Err says why from here on, every pending Call comes back with
// ErrClosed, Done closes, and later Calls find it closed. The first to end it says why: a read loop
// that wakes late on a stream whose write timeout ended the state (see Call) finds it over and steps
// on nothing. The event channels are the dispatcher's to close — it is their only sender — and it
// selects on done in all of its waits, so they end with the client wherever the read loop happens
// to be: a blocking stream may never wake it. A Watch asked after the end returns a closed channel
// of its own.
func (c *Client) end(why error) {
	c.ended.Do(func() {
		c.mu.Lock()
		c.err = why
		for id, ch := range c.pending {
			close(ch)
			delete(c.pending, id)
		}
		c.mu.Unlock()
		close(c.done)
	})
}

// frame is anything the daemon sends: a response has an id, an event a name.
type frame struct {
	ID     uint64          `json:"id"`
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result"`
	Error  *Error          `json:"error"`
	Event  string          `json:"event"`
	Data   json.RawMessage `json:"data"`
}

// rawEvent is an event frame as the read loop hands it to the dispatcher.
type rawEvent struct {
	name string
	data json.RawMessage
}

func (c *Client) read() {
	var err error
	// The event channels are the dispatcher's to close, not this loop's: on a blocking stream a
	// read here may never wake, and the watchers must find their channels closed all the same.
	defer func() { c.end(err) }()
	for {
		var b []byte
		if b, _, err = ReadFrame(c.conn, MaxImageMessage); err != nil { // a camera.still is longer than MaxMessage
			return
		}
		var f frame
		if err = Unmarshal(b, &f); err != nil {
			err = fmt.Errorf("addonapi: the daemon sent what does not read: %w", err)
			return
		}
		if f.Event != "" {
			select {
			case c.evc <- rawEvent{f.Event, f.Data}:
			case <-c.done:
				return // the dispatcher is gone; the state ended without this loop
			}
		} else {
			c.mu.Lock()
			ch, ok := c.pending[f.ID]
			delete(c.pending, f.ID)
			c.mu.Unlock()
			if ok {
				ch <- Response{ID: f.ID, OK: f.OK, Result: f.Result, Error: f.Error}
			}
		}
		// One yield per frame, for the runtime with one thread and no async preemption: a wasm
		// module on wasip1, which is how the Panel runs add-ons. Whoever this frame was for —
		// the caller waiting on its id, the dispatcher carrying an event to its watcher — is
		// runnable now, and the next read parks the whole program: go straight back to it and
		// the module starves on its own reader, answers delivered and never read. Natively the
		// yield costs a call and changes nothing.
		runtime.Gosched()
	}
}

// dispatch routes the events the read loop reads: decoded to a watcher's channel when one is
// watching, plain on events otherwise, in the order they arrived. It is the only sender on every
// event channel and owns closing them all. Each send is tried without waiting first, so an event
// with room to land is never the one a select loses to a done that closed a moment ago — the last
// event before a normal EOF, handed over just as the read loop saw the end, used to go missing
// that way — and only a full queue waits, and every wait selects on done: a watch left unread
// cannot hold it past the end, and wherever the read loop is stuck — a blocking stream that wakes
// nothing already in progress — the channels close with the client.
func (c *Client) dispatch() {
	for {
		var ev rawEvent
		select {
		case <-c.done:
			c.closeEvents()
			return
		case ev = <-c.evc:
		}
		c.mu.Lock()
		media, screen, panel, voice := c.media, c.screen, c.panel, c.voice
		c.mu.Unlock()
		if voice != nil && ev.name == EventVoice {
			var v VoiceEvent
			if err := json.Unmarshal(ev.data, &v); err == nil {
				if !deliver(voice, v, c.done) {
					c.closeEvents()
					return
				}
				continue
			}
		}
		if media != nil && ev.name == EventMediaState {
			var st MediaState
			if err := json.Unmarshal(ev.data, &st); err == nil {
				if !deliver(media, st, c.done) {
					c.closeEvents()
					return
				}
				continue
			}
		}
		if screen != nil {
			if sev, ok := screenEvent(ev.name, ev.data); ok {
				if !deliver(screen, sev, c.done) {
					c.closeEvents()
					return
				}
				continue
			}
		}
		if panel != nil {
			if pev, ok := panelEvent(ev.name, ev.data); ok {
				if !deliver(panel, pev, c.done) {
					c.closeEvents()
					return
				}
				continue
			}
		}
		if !deliver(c.events, Event{Event: ev.name, Data: ev.data}, c.done) {
			c.closeEvents()
			return
		}
	}
}

// deliver hands an event to a channel, first without waiting: a channel with room takes it even
// if the client ended a moment ago, so the last event before a normal EOF lands before Done is
// weighed against it. Only a full queue waits, and a waiting send gives way the moment the
// client ends — which is what keeps an unread watch from holding the dispatcher past the end.
// It reports whether the event landed.
func deliver[T any](ch chan<- T, ev T, done <-chan struct{}) bool {
	select {
	case ch <- ev:
		return true
	default:
	}
	select {
	case <-done:
		return false
	case ch <- ev:
		return true
	}
}

// closeEvents closes every event channel the client holds, once, as the dispatcher ends: its last
// word, and the only close these channels see. A Watch asked after the end hands out a closed
// channel of its own, never one held here, so nothing is ever closed twice.
func (c *Client) closeEvents() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.media != nil {
		close(c.media)
	}
	if c.screen != nil {
		close(c.screen)
	}
	if c.panel != nil {
		close(c.panel)
	}
	if c.voice != nil {
		close(c.voice)
	}
	close(c.events)
}

// callWriteWithin is how long one Call's write may wait for the daemon to take the frame before its
// deadline ends it — and, over a stream, ends the connection with it: see PipeConn. A variable, for
// tests.
var callWriteWithin = 5 * time.Second

// Call sends one request and waits for its answer, which is decoded into result when it is not nil.
// A refusal comes back as an *Error with its code (CodeOf). A frame past MaxImageMessage is refused
// (ErrTooLarge) before anything is written: the connection is untouched and rides on. A write whose
// deadline passes, or that fails in any other way, ends the connection: the frame it left half
// written can never land after a later one, so the next Call finds a dead connection (ErrClosed)
// rather than a stream to race on. The client ends its own state the moment the write fails — Done,
// Err, and every waiting Call know it at once, without waiting for a read loop that a blocking stream
// may never wake.
func (c *Client) Call(ctx context.Context, op string, args, result any) error {
	id, ch, err := c.send(ctx, op, args)
	if err != nil {
		return err
	}
	return c.wait(ctx, id, ch, result)
}

// send registers a call and writes its frame, answering with the id and the channel its answer
// will come on. The client's read loop must be running — or be started between send and wait —
// for the answer to arrive: see newClient.
func (c *Client) send(ctx context.Context, op string, args any) (uint64, chan Response, error) {
	var raw json.RawMessage
	if args != nil {
		b, err := Marshal(args)
		if err != nil {
			return 0, nil, err
		}
		raw = b
	}
	ch := make(chan Response, 1)
	c.mu.Lock()
	if c.err != nil {
		c.mu.Unlock()
		return 0, nil, ErrClosed
	}
	c.next++
	id := c.next
	c.pending[id] = ch
	c.mu.Unlock()

	b, err := Marshal(Request{ID: id, Op: op, Args: raw})
	if err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return 0, nil, err
	}
	if len(b) > MaxImageMessage {
		// Checked before anything is written: the stream is untouched, so this call alone comes
		// back — its pending entry goes, and the client and its other calls ride on.
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return 0, nil, ErrTooLarge
	}
	c.wmu.Lock()
	// Looked at again with the write lock held: a Call that failed partway through its frame may
	// have ended the client while this one waited for the lock, and nothing may follow a partial
	// frame onto the connection.
	c.mu.Lock()
	ended := c.err != nil
	c.mu.Unlock()
	if ended {
		c.wmu.Unlock()
		return 0, nil, ErrClosed
	}
	_ = c.conn.SetWriteDeadline(time.Now().Add(callWriteWithin))
	err = WriteFrame(c.conn, b)
	if err != nil {
		// A failed write may have left part of the frame on the connection, so its framing is
		// broken for every frame after it: the client ends, and the connection is closed, before
		// the write lock is let go, so no Call waiting for the lock writes a frame behind the
		// partial one, and a later Call finds ErrClosed. Over a stream (see PipeConn) a timeout
		// has already closed it (see pipeConn.onWriteTimeout) and closing it again does no harm;
		// any other failure closes it here, since closing a blocking stream does not necessarily
		// wake a read already in progress and the client cannot wait for the read loop to notice.
		// A socket is closed too, so the daemon sees the add-on go instead of waiting on the rest
		// of a frame that will never come.
		c.end(ErrClosed)
		_ = c.conn.Close()
		c.wmu.Unlock()
		return 0, nil, err
	}
	c.wmu.Unlock()
	return id, ch, nil
}

// wait is a call's second half: the answer to the call send made, or ctx ending first.
func (c *Client) wait(ctx context.Context, id uint64, ch chan Response, result any) error {
	select {
	case r, ok := <-ch:
		if !ok {
			return ErrClosed
		}
		if !r.OK {
			if r.Error == nil {
				return Errorf(CodeInternal, "refused without a reason")
			}
			return r.Error
		}
		if result != nil && len(r.Result) > 0 {
			return json.Unmarshal(r.Result, result)
		}
		return nil
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return ctx.Err()
	}
}

// The ops, typed.

// ReplyCommand answers a command event that waits for one.
func (c *Client) ReplyCommand(ctx context.Context, call uint64, ok bool, text string) error {
	return c.Call(ctx, OpCommandReply, CommandReply{Call: call, OK: ok, Text: text}, nil)
}

// ReplyCommandListen answers a command the assistant called, and asks the device to go on listening for
// seconds once the answer has been said (CapListenLonger).
func (c *Client) ReplyCommandListen(ctx context.Context, call uint64, text string, seconds int) error {
	return c.Call(ctx, OpCommandReply, CommandReply{Call: call, OK: true, Text: text, ListenSeconds: seconds}, nil)
}

// Fire puts esphome.techo5_addon on Home Assistant's bus.
func (c *Client) Fire(ctx context.Context, name string, data map[string]string) error {
	return c.Call(ctx, OpEventFire, Fire{Name: name, Data: data}, nil)
}

// Speak asks for words to be said on the device, and answers how many of the add-on's wait to be.
func (c *Client) Speak(ctx context.Context, text string) (int, error) {
	var q Queued
	err := c.Call(ctx, OpSpeak, Speak{Text: text}, &q)
	return q.Queued, err
}

// CancelSpeech drops the add-on's words not yet said.
func (c *Client) CancelSpeech(ctx context.Context) (int, error) {
	var d Dropped
	err := c.Call(ctx, OpSpeakCancel, None{}, &d)
	return d.Dropped, err
}

// PlaySound plays one of Sounds.
func (c *Client) PlaySound(ctx context.Context, name string) error {
	return c.Call(ctx, OpSoundPlay, Sound{Name: name}, nil)
}

// PlayFile plays a WAV among the add-on's extra files.
func (c *Client) PlayFile(ctx context.Context, file string) error {
	return c.Call(ctx, OpSoundPlay, Sound{File: file}, nil)
}

// StartTimer sets a timer on the device, and answers its id.
func (c *Client) StartTimer(ctx context.Context, name string, d time.Duration) (string, error) {
	var r TimerRef
	err := c.Call(ctx, OpTimerStart, TimerStart{Name: name, Seconds: d.Seconds()}, &r)
	return r.ID, err
}

// CancelTimer cancels one of the add-on's timers.
func (c *Client) CancelTimer(ctx context.Context, id string) error {
	return c.Call(ctx, OpTimerCancel, TimerRef{ID: id}, nil)
}

// Timers lists the add-on's timers.
func (c *Client) Timers(ctx context.Context) ([]Timer, error) {
	var t Timers
	err := c.Call(ctx, OpTimerList, None{}, &t)
	return t.Timers, err
}

// HoldAwake keeps the screen on for d, and answers the hold.
func (c *Client) HoldAwake(ctx context.Context, d time.Duration) (Awake, error) {
	var a Awake
	err := c.Call(ctx, OpAwakeHold, AwakeHold{Seconds: d.Seconds()}, &a)
	return a, err
}

// RenewAwake makes a hold last d from now.
func (c *Client) RenewAwake(ctx context.Context, handle string, d time.Duration) (Awake, error) {
	var a Awake
	err := c.Call(ctx, OpAwakeRenew, AwakeHold{Handle: handle, Seconds: d.Seconds()}, &a)
	return a, err
}

// ReleaseAwake ends a hold.
func (c *Client) ReleaseAwake(ctx context.Context, handle string) error {
	return c.Call(ctx, OpAwakeRelease, AwakeRelease{Handle: handle}, nil)
}

// Settings is the add-on's settings as they are now.
func (c *Client) Settings(ctx context.Context) (map[string]any, error) {
	var v Values
	err := c.Call(ctx, OpSettingsGet, None{}, &v)
	return v.Values, err
}

// ReplyTest answers a settings.test event.
func (c *Client) ReplyTest(ctx context.Context, call uint64, ok bool, text string) error {
	return c.Call(ctx, OpSettingsReply, SettingsReply{Call: call, OK: ok, Text: text}, nil)
}

// SetEntity sets the state of one of the add-on's entities.
func (c *Client) SetEntity(ctx context.Context, id string, state any) error {
	return c.Call(ctx, OpEntitySet, EntitySet{ID: id, State: state}, nil)
}

// PlayMedia plays a video (MediaVideo) or audio (MediaAudio) from an http(s) address.
func (c *Client) PlayMedia(ctx context.Context, kind, url, title string) error {
	_, err := c.StartMedia(ctx, kind, url, title)
	return err
}

// PlayMediaAt plays a video starting at start into it (zero starts at the beginning).
func (c *Client) PlayMediaAt(ctx context.Context, kind, url, title string, start time.Duration) error {
	_, err := c.StartMediaAt(ctx, kind, url, title, start)
	return err
}

// StartMedia is PlayMedia, answering the id the media.state events of what it started carry.
func (c *Client) StartMedia(ctx context.Context, kind, url, title string) (string, error) {
	return c.StartMediaAt(ctx, kind, url, title, 0)
}

// StartMediaAt is StartMedia starting at start into a video (zero starts at the beginning).
func (c *Client) StartMediaAt(ctx context.Context, kind, url, title string, start time.Duration) (string, error) {
	var startMs int64
	if start < 0 {
		startMs = -1
	} else {
		startMs = start.Milliseconds()
	}
	var m MediaStarted
	err := c.Call(ctx, OpMediaPlay, MediaPlay{URL: url, Kind: kind, Title: title, StartMs: startMs}, &m)
	return m.Media, err
}

// StartMediaWith is StartMedia with everything a media.play may say (its Referer, say).
func (c *Client) StartMediaWith(ctx context.Context, p MediaPlay) (string, error) {
	var m MediaStarted
	err := c.Call(ctx, OpMediaPlay, p, &m)
	return m.Media, err
}

// MediaStatus is what the add-on's latest media is doing now: State MediaIdle when it has started none.
func (c *Client) MediaStatus(ctx context.Context) (MediaState, error) {
	var m MediaState
	err := c.Call(ctx, OpMediaStatus, None{}, &m)
	return m, err
}

// WatchMedia has media.state events, which say what the media the add-on started is doing, arrive on
// the channel it returns rather than on Events, decoded; it is closed when the connection ends. Like
// Events, an add-on that leaves it unread holds up everything the daemon sends, answers included, and
// is disconnected once the daemon's queue for it is full. Asked again, it returns the same channel
// while the connection is up, and a closed one once it has ended.
func (c *Client) WatchMedia() <-chan MediaState {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		ch := make(chan MediaState, 16)
		close(ch) // ended already: the dispatcher has closed what it held, and this one is none of its business
		return ch
	}
	if c.media == nil {
		c.media = make(chan MediaState, 16)
	}
	return c.media
}

// PauseMedia, ResumeMedia and StopMedia act on what the add-on is playing, and on nothing else.
func (c *Client) PauseMedia(ctx context.Context) error {
	return c.Call(ctx, OpMediaPause, None{}, nil)
}

func (c *Client) ResumeMedia(ctx context.Context) error {
	return c.Call(ctx, OpMediaResume, None{}, nil)
}

func (c *Client) StopMedia(ctx context.Context) error {
	return c.Call(ctx, OpMediaStop, None{}, nil)
}

// Decode reads an event's data into v (a CommandEvent for a command, say).
func (e Event) Decode(v any) error { return json.Unmarshal(e.Data, v) }

// The screen (stage 2), with the screen capability.

// SetScene sets the whole scene of the add-on's page or card (OnPage, OnCard). It is checked here
// first as the device checks it (ValidScene), so a scene the device would refuse is refused without
// sending it; the device checks again, and also that a progress's timer is the add-on's. The device
// draws the latest scene at most SceneUpdatesPerSecond times a second, so setting it faster costs
// nothing but the requests.
func (c *Client) SetScene(ctx context.Context, on string, root Block) error {
	if err := ValidScene(on, root, nil); err != nil {
		return err
	}
	return c.Call(ctx, OpSceneSet, SceneSet{On: on, Scene: root}, nil)
}

// SetCardForm sets the add-on's card in a form of CardForms: FormLine draws it as one line by the clock.
// It is checked here first as the device checks it (ValidSceneForm). Its patches keep the form; a
// SetScene of the card sets it back to none. A device from before card forms refuses it (bad_request): a
// version that calls it requires LevelCard1 in the catalog, so such a device skips that version.
func (c *Client) SetCardForm(ctx context.Context, form string, root Block) error {
	if err := ValidSceneForm(OnCard, form, root, nil); err != nil {
		return err
	}
	return c.Call(ctx, OpSceneSet, SceneSet{On: OnCard, Form: form, Scene: root}, nil)
}

// PatchScene replaces the block with this id in the page's or the card's scene, keeping the id.
func (c *Client) PatchScene(ctx context.Context, on, id string, with Block) error {
	return c.Call(ctx, OpScenePatch, ScenePatch{On: on, ID: id, Block: with}, nil)
}

// OpenScreen asks for the add-on's page to be brought up. It waits behind whatever is more pressing on
// the device, and screen.state says when it is in view.
func (c *Client) OpenScreen(ctx context.Context) error {
	return c.Call(ctx, OpScreenOpen, None{}, nil)
}

// HoldScreen brings the add-on's page up and holds the screen on it, in answer to Home Assistant
// calling one of the add-on's commands or switches: touches go only to its page and swipes go nowhere,
// until ReleaseScreen, CloseScreen, the add-on disconnecting, or the owner ending the hold with the
// volume buttons or on the setup page.
func (c *Client) HoldScreen(ctx context.Context) error {
	return c.Call(ctx, OpScreenHold, None{}, nil)
}

// ReleaseScreen lets the add-on's hold on the screen go, leaving its page as an ordinary open page;
// CloseScreen lets the hold go and puts the page away.
func (c *Client) ReleaseScreen(ctx context.Context) error {
	return c.Call(ctx, OpScreenRelease, None{}, nil)
}

// CloseScreen asks for the add-on's page to be put away.
func (c *Client) CloseScreen(ctx context.Context) error {
	return c.Call(ctx, OpScreenClose, None{}, nil)
}

// ClearCard takes the add-on's card away from over the clock.
func (c *Client) ClearCard(ctx context.Context) error {
	return c.Call(ctx, OpCardClear, None{}, nil)
}

// PutImage keeps a JPEG, a PNG or a WebP on the device under name, for an image block of that name
// (ImageNamed) to show; its header is checked here first as the device checks it. It answers how much
// of the add-on's MaxImageBudget its images take now. A put that would take more than the budget is
// refused (too_large): drop one first (DropImage).
func (c *Client) PutImage(ctx context.Context, name string, b []byte) (ImageBudget, error) {
	var out ImageBudget
	if !ValidName(name) {
		return out, Errorf(CodeBadRequest, "an image's name %q is not a name", name)
	}
	if err := ImageBytes(b); err != nil {
		return out, err
	}
	err := c.Call(ctx, OpImagePut, ImagePut{Name: name, Data: b}, &out)
	return out, err
}

// DropImage lets the image of that name go.
func (c *Client) DropImage(ctx context.Context, name string) (ImageBudget, error) {
	var out ImageBudget
	err := c.Call(ctx, OpImageDrop, ImageDrop{Name: name}, &out)
	return out, err
}

// PutTurnFrame gives the device one picture of the add-on's turn pack (turn.go), by name; its header
// is checked here first as the device checks it. It answers how much of MaxTurnBudget the add-on's
// frames take now.
func (c *Client) PutTurnFrame(ctx context.Context, name string, b []byte) (ImageBudget, error) {
	var out ImageBudget
	if !ValidName(name) {
		return out, Errorf(CodeBadRequest, "a turn frame's name %q is not a name", name)
	}
	if _, _, err := TurnFrameDimensions(b); err != nil {
		return out, err
	}
	err := c.Call(ctx, OpTurnFrame, TurnFrame{Name: name, Data: b}, &out)
	return out, err
}

// SetTurnPack gives the device the add-on's look for the turn screen, naming frames it has put
// (PutTurnFrame). It is checked here first as the device checks it, but for the frames' names.
func (c *Client) SetTurnPack(ctx context.Context, p TurnPack) error {
	if err := ValidTurnPack(&p, nil); err != nil {
		return err
	}
	return c.Call(ctx, OpTurnPack, p, nil)
}

// ClearTurnPack lets the add-on's pack and every frame it put go: turns look Classic until the next
// SetTurnPack.
func (c *Client) ClearTurnPack(ctx context.Context) error {
	return c.Call(ctx, OpTurnClear, None{}, nil)
}

// ScreenEvent is one of the screen's events, decoded: Event says which, and the field of that name is
// set (Touch for touch, Change for change, Swipe for swipe, State for screen.state; back carries nothing).
type ScreenEvent struct {
	Event  string
	Touch  TouchEvent
	Change ChangeEvent
	Swipe  SwipeEvent
	State  ScreenStateEvent
}

// screenEvent decodes a screen event, when it is one.
func screenEvent(name string, data json.RawMessage) (ScreenEvent, bool) {
	ev := ScreenEvent{Event: name}
	var err error
	switch name {
	case EventTouch:
		err = json.Unmarshal(data, &ev.Touch)
	case EventChange:
		err = json.Unmarshal(data, &ev.Change)
	case EventSwipe:
		err = json.Unmarshal(data, &ev.Swipe)
	case EventScreenState:
		err = json.Unmarshal(data, &ev.State)
	case EventBack:
	default:
		return ev, false
	}
	return ev, err == nil
}

// WatchScreen has touch, change, swipe, back and screen.state events arrive on the channel it returns rather
// than on Events, decoded; it is closed when the connection ends. As with WatchMedia, an add-on that
// leaves it unread holds up everything the daemon sends and is disconnected once the daemon's queue for
// it is full. Asked again, it returns the same channel while the connection is up, and a closed one
// once it has ended.
func (c *Client) WatchScreen() <-chan ScreenEvent {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		ch := make(chan ScreenEvent, 16)
		close(ch) // ended already: the dispatcher has closed what it held, and this one is none of its business
		return ch
	}
	if c.screen == nil {
		c.screen = make(chan ScreenEvent, 16)
	}
	return c.screen
}

// PanelTake asks the daemon to yield the whole display panel (DRM master or framebuffer) to this
// add-on, with calibrated touch, Back and 48 kHz stereo PCM audio while held.
func (c *Client) PanelTake(ctx context.Context) (PanelLease, error) {
	var out PanelLease
	err := c.Call(ctx, OpPanelTake, None{}, &out)
	return out, err
}

// PanelRelease gives the display panel back to the daemon after the add-on's display session has
// closed the panel devices.
func (c *Client) PanelRelease(ctx context.Context) error {
	return c.Call(ctx, OpPanelRelease, None{}, nil)
}

// PanelEvent is one of the panel's events, decoded: Event says which, and the field of that name is
// set (State for panel.state, Touch for panel.touch, Key for panel.key, Inputs for panel.input).
type PanelEvent struct {
	Event  string
	State  PanelState
	Touch  PanelTouch
	Key    PanelKey
	Inputs PanelInputs
}

func panelEvent(name string, data json.RawMessage) (PanelEvent, bool) {
	ev := PanelEvent{Event: name}
	var err error
	switch name {
	case EventPanelState:
		err = json.Unmarshal(data, &ev.State)
	case EventPanelTouch:
		err = json.Unmarshal(data, &ev.Touch)
	case EventPanelKey:
		err = json.Unmarshal(data, &ev.Key)
	case EventPanelInput:
		err = json.Unmarshal(data, &ev.Inputs)
	default:
		return ev, false
	}
	return ev, err == nil
}

// WatchPanel has panel.state, panel.touch and panel.key events arrive on the channel it returns rather
// than on Events, decoded; it is closed when the connection ends. Asked again, it returns the same
// channel while the connection is up, and a closed one once it has ended.
func (c *Client) WatchPanel() <-chan PanelEvent {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		ch := make(chan PanelEvent, 64)
		close(ch) // ended already: the dispatcher has closed what it held, and this one is none of its business
		return ch
	}
	if c.panel == nil {
		c.panel = make(chan PanelEvent, 64)
	}
	return c.panel
}

// VoiceStatus is the phase the device's voice is in now (VoiceIdle between turns), with the voice.events
// capability: for an add-on that connects in the middle of a turn. It never carries the words.
func (c *Client) VoiceStatus(ctx context.Context) (VoiceEvent, error) {
	var v VoiceEvent
	err := c.Call(ctx, OpVoiceStatus, None{}, &v)
	return v, err
}

// WatchVoice has voice events, which say what the device's voice is doing (and, with voice.transcripts,
// the words heard and the reply), arrive on the channel it returns rather than on Events, decoded, in the
// order the device went through them; it is closed when the connection ends. As with WatchMedia, an
// add-on that leaves it unread holds up everything the daemon sends and is disconnected once the
// daemon's queue for it is full. Asked again, it returns the same channel while the connection is
// up, and a closed one once it has ended.
func (c *Client) WatchVoice() <-chan VoiceEvent {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		ch := make(chan VoiceEvent, 16)
		close(ch) // ended already: the dispatcher has closed what it held, and this one is none of its business
		return ch
	}
	if c.voice == nil {
		c.voice = make(chan VoiceEvent, 16)
	}
	return c.voice
}

// Libraries (library1), with the library.read capability.

// LibraryStatus returns the current state of each library use the add-on's addon.json declares.
func (c *Client) LibraryStatus(ctx context.Context) ([]LibraryStatus, error) {
	var out LibraryStatuses
	err := c.Call(ctx, OpLibraryStatus, None{}, &out)
	return out.Uses, err
}

// LibraryList lists up to MaxLibraryList entries of path in the folder for use, starting after
// cursor ("" for the first page).
func (c *Client) LibraryList(ctx context.Context, use, path, cursor string) (LibraryList, error) {
	var out LibraryList
	err := c.Call(ctx, OpLibraryList, LibraryListArgs{Use: use, Path: path, Cursor: cursor}, &out)
	return out, err
}

// LibraryStat returns metadata for one file or folder in the folder for use.
func (c *Client) LibraryStat(ctx context.Context, use, path string) (LibraryEntry, error) {
	var out LibraryEntry
	err := c.Call(ctx, OpLibraryStat, LibraryPath{Use: use, Path: path}, &out)
	return out, err
}

// LibraryOpen opens a file in the folder for use and returns a handle for the data socket and the
// file's size. Keep asks the device to copy the file into its cache first.
func (c *Client) LibraryOpen(ctx context.Context, use, path string, keep bool) (LibraryHandle, error) {
	var out LibraryHandle
	err := c.Call(ctx, OpLibraryOpen, LibraryOpenArgs{Use: use, Path: path, Keep: keep}, &out)
	return out, err
}

// LibraryClose closes a file handle opened with LibraryOpen.
func (c *Client) LibraryClose(ctx context.Context, handle uint32) error {
	return c.Call(ctx, OpLibraryClose, LibraryCloseArgs{Handle: handle}, nil)
}

// LibraryForget lets a kept file go from the device's cache, and its read-only path with it.
func (c *Client) LibraryForget(ctx context.Context, use, path string) error {
	return c.Call(ctx, OpLibraryForget, LibraryPath{Use: use, Path: path}, nil)
}

// Building blocks, for a scene written in Go. Each is a Block with its type set; set the rest of its
// fields as wanted (an id to patch it by, a weight in a row).

// Column is children top to bottom.
func Column(children ...Block) Block { return Block{Type: BlockColumn, Children: children} }

// Row is children start to end.
func Row(children ...Block) Block { return Block{Type: BlockRow, Children: children} }

// Card is children on a card, marked with one of the theme's Accents, or none with "".
func Card(accent string, children ...Block) Block {
	return Block{Type: BlockCard, Accent: accent, Children: children}
}

// List is sections that scroll.
func List(sections ...Section) Block { return Block{Type: BlockList, Sections: sections} }

// Text is words in the body size.
func Text(words string) Block { return Block{Type: BlockText, Text: words} }

// Title is words in the title size.
func Title(words string) Block { return Block{Type: BlockText, Text: words, Size: SizeTitle} }

// Button is a button with an id, a label and an icon ("mdi:play", or "" for none).
func Button(id, label, icon string) Block {
	return Block{Type: BlockButton, ID: id, Label: label, Icon: icon}
}

// Chip is a chip with an id, a label and an icon ("" for none).
func Chip(id, label, icon string) Block {
	return Block{Type: BlockChip, ID: id, Label: label, Icon: icon}
}

// Toggle is an on and off switch beside its label, flipped by a tap (the change event).
func Toggle(id, label string, on bool) Block {
	return Block{Type: BlockToggle, ID: id, Label: label, On: on}
}

// Stepper is a stepper: a number from min to max in steps of step, its label and unit beside it (either
// may be ""), changed by its − and + (the change event).
func Stepper(id, label string, value, min, max, step float64, unit string) Block {
	return Block{Type: BlockStepper, ID: id, Label: label, Value: &value, Min: &min, Max: &max, Step: &step, Unit: unit}
}

// Dots are count page dots, the one at value (from 0) lit, a tap on another sending its number (the
// change event).
func Dots(id string, count, value int) Block {
	v := float64(value)
	return Block{Type: BlockDots, ID: id, Count: count, Value: &v}
}

// Progress is a bar at value, from 0 to 1.
func Progress(value float64) Block { return Block{Type: BlockProgress, Value: &value} }

// Countdown is a bar tied to one of the add-on's timers, by timer.start's id.
func Countdown(timer string) Block { return Block{Type: BlockProgress, Timer: timer} }

// Image is an image fetched from an http(s) address on the LAN or Home Assistant.
func Image(url string) Block { return Block{Type: BlockImage, URL: url} }

// ImageData is an image of these bytes, a JPEG, a PNG or a WebP.
func ImageData(b []byte) Block { return Block{Type: BlockImage, Data: b} }

// ImageNamed is the image the add-on put under name (PutImage).
func ImageNamed(name string) Block { return Block{Type: BlockImage, Name: name} }

// Divider is a rule between blocks; Spacer is room.
func Divider() Block { return Block{Type: BlockDivider} }
func Spacer() Block  { return Block{Type: BlockSpacer} }
