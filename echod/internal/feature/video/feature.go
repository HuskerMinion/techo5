//go:build !dot && !panel

package video

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hook"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
)

func init() {
	if Here {
		component.Register(component.Device, Get(), component.Order(39))
	}
	media.KeepWhileHeld(TrackName)
}

// askFor is how long the screen asks before a DLNA video is taken as not wanted.
const askFor = 30 * time.Second

// pausedFor is how long a video may stay paused before it is stopped.
const pausedFor = 30 * time.Minute

// notNowFor is how long an address the screen said Not now to is refused without asking again, so a
// controller that retries does not keep the question on the screen.
const notNowFor = 10 * time.Minute

// Feature is the video player.
type Feature struct {
	on, dlna     *esphome.Switch
	state, title *esphome.TextSensor
	// lastErr is the Video error sensor: why the last video could not be played, empty once one plays.
	lastErr *esphome.TextSensor

	// Changed fires when there is something new to show or say: a video starting, its first frame,
	// a pause, its end, a question. Listeners must not block.
	Changed hook.Hook[struct{}]

	mu     sync.Mutex
	scr    Screen
	panelW int
	panelH int
	seq    uint64
	cur    *session
	ask    *ask
	wait   *streamWait // an add-on's video waiting for the stream after a seek (StopForSeek); under mu
	// lastStream is the add-on stream that last ended while it was the one up, for a StopForSeek that
	// comes just after (its input closed first, it can end by itself before). Under mu.
	lastStream *streamWait
	notNow     map[string]time.Time
	covered    bool
	heldByUs   bool // paused because something covered the video, so uncovering carries it on
	unwatched  bool // something is over the picture that leaves it playing (Unwatched): its frames are let go
	letting    bool // letGo is running: one at a time
	ended      uint64
	failed     uint64
	err        string
	errAt      time.Time

	// publish is a nudge to the goroutine that tells Home Assistant.
	publish chan struct{}

	// freeTimer hands a video's memory back once video has stopped (memory.go).
	freeTimer *time.Timer
	freeAfter time.Duration // tests: in place of freeAfter
	freeOS    func()        // tests: in place of debug.FreeOSMemory
	// capped says a hand-back set an idle memory limit, capPrev the limit before it and capGCs the
	// collections done when it was set; under mu. setMemLimit: tests, in place of debug.SetMemoryLimit.
	// capLimit is the limit set, capGen counts the limits set and lifted, capCheck measures again
	// (checkIdleLimit). Tests: capEvery in place of idleCheckEvery, needNow in place of the measure.
	capped      bool
	capPrev     int64
	capLimit    int64
	capGCs      uint64
	capGen      uint64
	capCheck    *time.Timer
	capEvery    time.Duration
	needNow     func() int64
	setMemLimit func(int64) int64

	// runs counts the sessions still running, stopped or not, for the tests to wait out.
	runs sync.WaitGroup
}

// ask is a DLNA video waiting on the screen's answer.
type ask struct {
	id    uint64
	req   Request
	until time.Time
}

var (
	once   sync.Once
	shared *Feature
)

// Get is the video player.
func Get() *Feature {
	once.Do(func() { shared = build() })
	return shared
}

func build() *Feature {
	f := &Feature{notNow: map[string]time.Time{}, publish: make(chan struct{}, 1)}
	f.on = &esphome.Switch{
		Base:      esphome.Base{ObjectID: "video", Name: "Video", Icon: "mdi:television-play", Category: esphome.CategoryConfig},
		OnCommand: f.SetOn,
	}
	f.dlna = &esphome.Switch{
		Base:      esphome.Base{ObjectID: "dlna_video", Name: "DLNA video", Icon: "mdi:cast", Category: esphome.CategoryConfig},
		OnCommand: f.SetDLNA,
	}
	f.state = &esphome.TextSensor{Base: esphome.Base{ObjectID: "video_state", Name: "Video state", Icon: "mdi:television-play"}}
	f.lastErr = &esphome.TextSensor{Base: esphome.Base{ObjectID: "video_error", Name: "Video error", Icon: "mdi:television-off"}}
	f.lastErr.Set("")
	f.title = &esphome.TextSensor{Base: esphome.Base{ObjectID: "video_title", Name: "Video title", Icon: "mdi:filmstrip"}}
	f.state.Set(string(Idle))
	f.title.Set("")
	f.Changed.Listen(func(struct{}) {
		select {
		case f.publish <- struct{}{}:
		default:
		}
	})
	safe.Go("video state", f.tell)
	return f
}

func (f *Feature) Name() string { return "video" }

func (f *Feature) Entities() []esphome.Entity {
	return []esphome.Entity{f.on, f.dlna, f.state, f.title, f.lastErr}
}

func (f *Feature) Restore(c config.Config) {
	f.on.Set(c.Video.On)
	f.dlna.Set(c.Video.DLNA)
	slog.Info("restored", "what", "video", "on", c.Video.On, "dlna", c.Video.DLNA, "allowed", len(c.Video.Allowed),
		"decoder", Installed())
}

// tell keeps Home Assistant's two sensors up to date. A video's sound can be paused from outside it
// (Home Assistant's media player, the screen's music controls), which says nothing here: while a video
// is up its state is looked at every second as well, and a change is told to everyone (Changed).
func (f *Feature) tell() {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var last Phase
	var pausedID uint64
	var pausedAt time.Time
	for {
		select {
		case <-f.publish:
		case now := <-tick.C:
			st := f.State()
			if st.Stream {
				st = State{Phase: Idle}
			}
			// A video left paused this long is over, as a paused track is (media.stoppedFor): the
			// decoder and its frames are not kept waiting forever.
			switch {
			case st.Phase != Paused:
				pausedID = 0
			case st.ID != pausedID:
				pausedID, pausedAt = st.ID, now
			case now.Sub(pausedAt) > pausedFor:
				slog.Info("video: paused too long; stopped", "id", st.ID, "after", pausedFor)
				pausedID = 0
				f.StopID(st.ID)
			}
			if st.Phase == last || (!st.Active() && last == Idle) {
				continue
			}
			f.Changed.Emit(struct{}{})
		}
		st := f.State()
		if st.Stream {
			// Add-on video.stream reports its own state over the add-on API, not via HA's video sensors.
			st = State{Phase: Idle}
		}
		last = st.Phase
		f.state.Set(string(st.Phase))
		if st.Phase == Playing {
			f.lastErr.Set("")
		}
		title := st.Title
		if title == "" {
			title = st.Host
		}
		if !st.Active() {
			title = ""
		}
		f.title.Set(title)
	}
}

// SetOn is the Video switch, from Home Assistant or the setup page. Off stops what is playing.
func (f *Feature) SetOn(on bool) {
	if err := config.Set().Video().On(on); err != nil {
		slog.Error("saving a setting failed", "setting", "video", "err", err)
		f.on.Set(!on)
		return
	}
	f.on.Set(on)
	slog.Info("setting changed", "setting", "video", "using", on)
	if !on {
		f.Stop()
		closeGuardIdle() // live cameras may still want it
	}
	f.Changed.Emit(struct{}{})
}

// SetDLNA is the DLNA video switch. Off stops a DLNA video that is playing.
func (f *Feature) SetDLNA(on bool) {
	if err := config.Set().Video().DLNA(on); err != nil {
		slog.Error("saving a setting failed", "setting", "dlna_video", "err", err)
		f.dlna.Set(!on)
		return
	}
	f.dlna.Set(on)
	slog.Info("setting changed", "setting", "dlna_video", "using", on)
	if !on {
		if st := f.State(); st.Active() && st.Origin == FromDLNA {
			f.Stop()
		}
	}
	f.Changed.Emit(struct{}{})
}

// UseScreen is the display saying what the picture is for: the canvas, and the panel a frame fills.
func (f *Feature) UseScreen(s Screen, panelW, panelH int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.scr, f.panelW, f.panelH = s, panelW, panelH
}

// Play starts a video, in place of whatever video was up. A DLNA video from an address the screen
// has not allowed asks first, and starts if it is allowed.
func (f *Feature) Play(req Request) (uint64, error) {
	c := config.Get().Video
	if !c.On || (req.Origin == FromDLNA && !c.DLNA) {
		return 0, ErrOff
	}
	if !Installed() {
		return 0, ErrNotInstalled
	}
	u, err := CheckURL(req.URL)
	if err != nil {
		return 0, err
	}
	if ownHost(u.Hostname()) {
		return 0, errors.New("the device does not fetch from itself")
	}
	req.URL = u.String()
	f.mu.Lock()
	if f.panelW == 0 {
		f.mu.Unlock()
		return 0, errors.New("the screen is not up")
	}
	if (f.cur != nil && f.cur.stream) || f.wait != nil {
		// An add-on's hardware video.stream owns the GPU over a suspended panel lease, and so does one
		// waiting for its stream after a seek (f.wait); external HA/DLNA playback must not replace it
		// and leave the new video hidden behind the compositor.
		f.mu.Unlock()
		return 0, ErrBusy
	}
	f.seq++
	id := f.seq
	// A controller on the device itself (FromDevice) is not asked about, as play_video is not.
	device := req.Origin == FromDLNA && FromDevice(req.From)
	if req.Origin == FromDLNA && !device && !c.IsAllowed(req.From, time.Now()) {
		if until, ok := f.notNow[req.From]; ok && time.Now().Before(until) {
			f.mu.Unlock()
			return 0, ErrDeclined
		}
		if f.ask != nil && f.ask.req.From != req.From {
			f.mu.Unlock()
			return 0, ErrBusy
		}
		f.ask = &ask{id: id, req: req, until: time.Now().Add(askFor)}
		f.mu.Unlock()
		slog.Info("video: asking on the screen", "id", id, "from", req.From, "host", u.Hostname())
		time.AfterFunc(askFor, func() { f.Answer(id, false) })
		f.Changed.Emit(struct{}{})
		return id, nil
	}
	f.mu.Unlock()
	if req.Origin == FromDLNA && !device {
		// Its thirty days start again. The device's own address is never one of the allowed: it is
		// not a phone the setup page would list.
		if err := config.Set().Video().Allow(req.From, time.Now()); err != nil {
			slog.Warn("video: remembering the address failed", "err", err)
		}
	}
	f.begin(id, req)
	return id, nil
}

// begin starts session id, ending whatever was playing.
func (f *Feature) begin(id uint64, req Request) {
	uu, err := CheckURL(req.URL)
	if err != nil {
		return
	}
	f.mu.Lock()
	// Asked again here, under the lock SetOn's stop takes too: an Allow tapped after Video went off, or
	// a start that crossed the switch, plays nothing.
	if c := config.Get().Video; !c.On || (req.Origin == FromDLNA && !c.DLNA) {
		f.mu.Unlock()
		slog.Info("video: not started: videos were turned off", "id", id)
		return
	}
	if (f.cur != nil && f.cur.stream) || f.wait != nil {
		f.mu.Unlock()
		slog.Info("video: not started: an add-on video stream is active", "id", id)
		return
	}
	old := f.cur
	s := newSession(id, req, uu, f.scr, f.panelW, f.panelH)
	s.fallback = f.fallbackSW
	s.ended, s.changed = f.sessionEnded, func() { f.Changed.Emit(struct{}{}) }
	// Whatever covered the last video is told again for this one by the next frame.
	f.cur, f.ask, f.heldByUs, f.covered, f.unwatched, f.wait = s, nil, false, false, false, nil
	f.liftIdleLimit()
	insecure := config.Get().Diag.InsecureTLS
	f.mu.Unlock()
	if old != nil {
		old.stop(true)
	}
	// An add-on's is said at Debug: it may start videos as often as its limit lets it, and the log is on
	// the flash.
	level := slog.LevelInfo
	if req.Origin == FromAddon {
		level = slog.LevelDebug
	}
	slog.Log(context.TODO(), level, "video: starting", "id", id, "url", Redacted(uu), "origin", req.Origin, "from", req.From)
	f.Changed.Emit(struct{}{})
	f.runs.Add(1)
	safe.Go("video", func() {
		defer f.runs.Done()
		s.run(insecure)
	})
}

// sessionEnded is a session over, by itself, by failing, or stopped.
func (f *Feature) sessionEnded(s *session, err error, itself bool) {
	var place *streamWait
	if s.stream {
		place = s.waitFor(0, nil) // before f.mu: s.mu is never taken under it
	}
	f.mu.Lock()
	current := f.cur == s
	if current {
		f.cur, f.heldByUs = nil, false
		if place != nil {
			f.lastStream = place
		}
	}
	// A session a seek replaced shares its id with the one in its place: its end is not that one's,
	// whether it ran out or failed just as it was replaced.
	replaced := !current && f.cur != nil && f.cur.id == s.id
	if replaced {
		err, itself = nil, false
	}
	if !s.stream {
		if itself {
			f.ended = s.id
		}
		if err != nil {
			f.failed, f.err, f.errAt = s.id, err.Error(), time.Now()
		}
	}
	f.mu.Unlock()
	if err != nil && !s.stream {
		// What the screen says too: a video that fails once it has started fails here, not as the
		// action's answer, which was given when it started. Add-on streams report errors via
		// streamOnEnd rather than TECHO5's error screen or HA video_error sensor.
		f.lastErr.Set(clip(err.Error(), 250))
	}
	shown, dropped, _ := s.numbers()
	switch {
	case err != nil && s.req.Origin == FromAddon:
		slog.Debug("video: could not be played", "id", s.id, "err", err)
	case err != nil:
		// The decoder's words can carry the address, query and all.
		msg := err.Error()
		if s.u != nil {
			msg = strings.ReplaceAll(msg, s.u.String(), Redacted(s.u))
		}
		slog.Warn("video: could not be played", "id", s.id, "err", msg)
	default:
		slog.Log(context.TODO(), s.level(), "video: over", "id", s.id, "by itself", itself, "shown", shown, "dropped", dropped)
	}
	if s.streamOnEnd != nil {
		s.streamOnEnd(s.id, err, itself)
	}
	if current {
		f.Changed.Emit(struct{}{})
	}
	f.scheduleFree()
}

// Answer is the screen's answer to the question about video id: Allow remembers the address and plays
// it, Not now leaves it and refuses that address for a minute.
func (f *Feature) Answer(id uint64, allow bool) {
	f.mu.Lock()
	a := f.ask
	if a == nil || a.id != id {
		f.mu.Unlock()
		return
	}
	f.ask = nil
	if !allow {
		f.notNow[a.req.From] = time.Now().Add(notNowFor)
		for addr, until := range f.notNow {
			if time.Now().After(until) {
				delete(f.notNow, addr)
			}
		}
	}
	f.mu.Unlock()
	slog.Info("video: the screen answered", "id", id, "from", a.req.From, "allow", allow)
	if !allow {
		f.Changed.Emit(struct{}{})
		return
	}
	if err := config.Set().Video().Allow(a.req.From, time.Now()); err != nil {
		slog.Warn("video: remembering the address failed", "err", err)
	}
	f.begin(a.id, a.req)
}

// Asking is the question on the screen, if there is one: the video's id, who is asking, and its title.
func (f *Feature) Asking() (id uint64, from, title string, ok bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ask == nil {
		return 0, "", "", false
	}
	host := ""
	if u, err := CheckURL(f.ask.req.URL); err == nil {
		host = u.Hostname()
	}
	title = f.ask.req.Title
	if title == "" {
		title = host
	}
	return f.ask.id, f.ask.req.From, title, true
}

// Stop ends the video, and any question about one. An add-on's hardware video.stream is owned by
// the add-on's panel lease and is only stopped via StopID.
func (f *Feature) Stop() {
	f.mu.Lock()
	var s, browse *session
	var changed bool
	if f.cur != nil && !f.cur.stream {
		s = f.cur
		f.cur, f.heldByUs = nil, false
		changed = true
	} else if f.cur != nil && f.cur.streamControl != nil {
		// Stop on an add-on stream's controls: the add-on's own screen comes back (StreamBrowse).
		browse = f.cur
	}
	w := f.wait
	if f.cur != nil {
		w = nil
	}
	if f.ask != nil {
		f.ask = nil
		changed = true
	}
	f.mu.Unlock()
	if browse != nil {
		browse.streamCommand(StreamCommand{Action: StreamBrowse})
	} else if w != nil {
		w.command(StreamCommand{Action: StreamBrowse})
	}
	if s != nil {
		slog.Info("video: stopped", "id", s.id)
		s.stop(true)
	}
	if changed {
		f.Changed.Emit(struct{}{})
	}
}

// StopID ends video id if it is still the one up: a controller stopping its own video does not stop the
// next one somebody else started.
func (f *Feature) StopID(id uint64) {
	if id == 0 {
		return // no controller's video: never "whatever is up"
	}
	f.mu.Lock()
	var s *session
	var changed bool
	if f.cur != nil && f.cur.id == id {
		s = f.cur
		f.cur, f.heldByUs = nil, false
		changed = true
	}
	if f.ask != nil && f.ask.id == id {
		f.ask = nil
		changed = true
	}
	waitEnded := false
	if f.wait != nil && f.wait.id == id {
		f.wait = nil
		changed, waitEnded = true, true
	}
	f.mu.Unlock()
	if s != nil {
		slog.Info("video: stopped", "id", s.id)
		s.stop(true)
	}
	if waitEnded && s == nil {
		f.scheduleFree() // the hand-back skipped while the seek waited: video is over now
	}
	if changed {
		f.Changed.Emit(struct{}{})
	}
}

// Seek moves video id to to, if it is still the one up. Before its decoder has started (still asking
// on the screen, still finding out what the video is) that is only where it starts; after, the decoder
// is started again there in a new session under the same id, which knows the video already and so goes
// straight to decoding: the page stays up, saying it is loading until the first frame from there, and
// a video paused stays paused. A video that says no length (a live stream) cannot be moved through
// (ErrNotSeekable).
func (f *Feature) Seek(id uint64, to time.Duration) error {
	to = max(to, 0)
	f.mu.Lock()
	if f.ask != nil && f.ask.id == id {
		f.ask.req.Start = to
		f.mu.Unlock()
		return nil
	}
	s, w := f.cur, f.wait
	if s == nil && w != nil && w.id == id {
		// Still waiting for the stream after the last seek: the add-on's player moves on from there.
		if w.control == nil || w.dur <= 0 {
			f.mu.Unlock()
			return ErrNotSeekable
		}
		to = shortOfEnd(to, w.dur)
		w.pos = to
		f.mu.Unlock()
		if !w.command(StreamCommand{Action: StreamSeek, To: to}) {
			return ErrNotSeekable
		}
		f.Changed.Emit(struct{}{})
		return nil
	}
	f.mu.Unlock()
	if s != nil && s.id == id && s.stream {
		// An add-on stream moves in the add-on's player, which then streams from the new place.
		s.mu.Lock()
		dur := s.info.Duration
		s.mu.Unlock()
		if s.streamControl == nil || dur <= 0 {
			return ErrNotSeekable
		}
		if !s.streamCommand(StreamCommand{Action: StreamSeek, To: shortOfEnd(to, dur)}) {
			return ErrNotSeekable
		}
		return nil
	}
	if s == nil || s.id != id || s.stream {
		return ErrNotSeekable
	}
	s.mu.Lock()
	if !s.decoding {
		if s.probed && s.info.Duration <= 0 {
			s.mu.Unlock()
			return ErrNotSeekable
		}
		if s.probed {
			to = shortOfEnd(to, s.info.Duration)
		}
		s.req.Start = to
		s.mu.Unlock()
		return nil
	}
	info, aspect := s.info, s.aspect
	s.mu.Unlock()
	if info.Duration <= 0 {
		return ErrNotSeekable
	}
	return f.restart(s, shortOfEnd(to, info.Duration), aspect, "moving")
}

// restart starts the decoder of session s again from to, taking the screen the way aspect says, in a
// new session under the same id in its place, which knows the video already and so goes straight to
// decoding: the page stays up, saying it is loading until the first frame from there, and a video
// paused stays paused. Only for a video whose decoder has started and that says how long it runs.
func (f *Feature) restart(s *session, to time.Duration, aspect Aspect, why string) error {
	s.mu.Lock()
	info, req := s.info, s.req
	s.mu.Unlock()
	req.Start = to
	paused := s.paused()

	f.mu.Lock()
	if f.cur != s {
		// Stopped or replaced meanwhile: the seek or the change was for a video that is gone.
		f.mu.Unlock()
		return ErrNotSeekable
	}
	ns := newSession(s.id, req, s.u, f.scr, f.panelW, f.panelH)
	ns.fallback, ns.noHW = f.fallbackSW, s.noHW
	ns.info, ns.rate, ns.sound, ns.probed = info, FrameRate(info.FPS), info.AudioIndex >= 0, true
	ns.aspect = aspect
	// Paused, it starts paused: a pause held before the sound comes is handed to its track when it
	// does (soundSource.begin), as one from before a first start is. What covered the video still
	// covers it, so covered and heldByUs stay as they are.
	ns.wallPaused = paused
	ns.ended, ns.changed = f.sessionEnded, func() { f.Changed.Emit(struct{}{}) }
	f.cur = ns
	insecure := config.Get().Diag.InsecureTLS
	f.mu.Unlock()
	slog.Info("video: "+why, "id", s.id, "to", req.Start.Round(time.Second), "aspect", aspect, "paused", paused)
	// The old one goes first, its sound with it, before the new one can start a track of its own.
	s.stop(true)
	f.Changed.Emit(struct{}{})
	f.runs.Add(1)
	safe.Go("video", func() {
		defer f.runs.Done()
		ns.run(insecure)
	})
	return nil
}

// fallbackSW replaces session s, whose hardware decoder failed after its picture had begun, with one
// that decodes on the cores from where s was, as restart does for a seek: under the same id, the page
// staying up as it is, a pause kept, and nothing said of an error. The new session is kept off the
// hardware decoder (noHW), so it cannot fail the same way again. A live video, which cannot be moved
// through, starts from its start again.
func (f *Feature) fallbackSW(s *session) bool {
	s.mu.Lock()
	info, req, aspect := s.info, s.req, s.aspect
	s.mu.Unlock()
	_, _, started := s.numbers()
	req.Start = 0
	if info.Duration > 0 {
		req.Start = shortOfEnd(s.position(started), info.Duration)
	}
	paused := s.paused()

	f.mu.Lock()
	if f.cur != s {
		f.mu.Unlock()
		return false
	}
	ns := newSession(s.id, req, s.u, f.scr, f.panelW, f.panelH)
	ns.info, ns.rate, ns.sound, ns.probed = info, FrameRate(info.FPS), info.AudioIndex >= 0, true
	ns.aspect, ns.wallPaused, ns.noHW = aspect, paused, true
	ns.ended, ns.changed, ns.fallback = f.sessionEnded, func() { f.Changed.Emit(struct{}{}) }, f.fallbackSW
	f.cur = ns
	insecure := config.Get().Diag.InsecureTLS
	f.mu.Unlock()
	slog.Warn("video: continuing on the cores", "id", s.id, "from", req.Start.Round(time.Second), "paused", paused)
	s.stop(true)
	f.Changed.Emit(struct{}{})
	f.runs.Add(1)
	safe.Go("video", func() {
		defer f.runs.Done()
		ns.run(insecure)
	})
	return true
}

// HWPresentFailed is the screen saying it could not show a frame the hardware decoder made (the GPU is not
// drawing, or refused it): the video goes on on the cores.
func (f *Feature) HWPresentFailed(fr *Frame) {
	if fr == nil || fr.owner == nil {
		return
	}
	fr.owner.hwPresentFailed()
}

// Refit takes video id on to the next way of taking the screen (Aspect.Next), if it is still the one
// up, and says which way that is. The way is the decoder's to make, so a video already decoding is
// started again where it is, as a seek there would be (restart): which is why only a video that can be
// moved through (Seekable) can be refitted once it has started. A live stream, or a continuous
// transcode, says no length, and starting one again would start it from wherever its server starts
// it, not from the place on the screen (ErrNotSeekable). Before its decoder has started the way is only
// what it starts with. A new video starts at AspectFit again: the way is the video's, not a setting.
func (f *Feature) Refit(id uint64) (Aspect, error) {
	f.mu.Lock()
	s := f.cur
	f.mu.Unlock()
	if s == nil || s.id != id || s.stream {
		return AspectFit, ErrNotSeekable
	}
	s.mu.Lock()
	next := s.aspect.Next()
	if !s.decoding {
		s.aspect = next
		s.mu.Unlock()
		slog.Info("video: refitted before it starts", "id", id, "aspect", next)
		f.Changed.Emit(struct{}{})
		return next, nil
	}
	dur := s.info.Duration
	s.mu.Unlock()
	if dur <= 0 {
		return s.aspect0(), ErrNotSeekable
	}
	_, _, started := s.numbers()
	if err := f.restart(s, shortOfEnd(s.position(started), dur), next, "refitted"); err != nil {
		return s.aspect0(), err
	}
	return next, nil
}

// Refittable is whether video id's way of taking the screen can be changed (Refit) now, and whether
// that is known yet: as Seekable, which is what a change once it has started needs.
func (f *Feature) Refittable(id uint64) (ok, known bool) { return f.Seekable(id) }

// endRoom is how far short of a video's end a seek to (or past) the end lands: the decoder started at
// the very end has no frame to show, which is a video that failed, and one started past it starts the
// video again from its beginning.
const endRoom = time.Second

// shortOfEnd is to, no nearer the end of a video dur long than endRoom.
func shortOfEnd(to, dur time.Duration) time.Duration {
	return max(min(to, dur-endRoom), 0)
}

// Seekable is whether video id can be moved through (Seek), and whether that is known yet: not while
// the screen asks about it or the player is still finding out what it is. A video that is not the one
// up is known not to be.
func (f *Feature) Seekable(id uint64) (ok, known bool) {
	f.mu.Lock()
	if f.ask != nil && f.ask.id == id {
		f.mu.Unlock()
		return false, false
	}
	s, w := f.cur, f.wait
	if s == nil && w != nil && w.id == id {
		// Waiting for the stream after a seek: it moves on in the add-on's player (Seek).
		ok := w.control != nil && w.dur > 0
		f.mu.Unlock()
		return ok, true
	}
	f.mu.Unlock()
	if s == nil || s.id != id {
		return false, true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.probed {
		return false, false
	}
	if s.stream && s.streamControl == nil {
		return false, true
	}
	return s.info.Duration > 0, true
}

// Home is Home on the controls of an add-on's video whose add-on takes them: the add-on's own home
// screen comes back (StreamHome). Nothing for any other video.
func (f *Feature) Home() {
	f.mu.Lock()
	s, w := f.cur, f.wait
	f.mu.Unlock()
	if s != nil && s.stream {
		s.streamCommand(StreamCommand{Action: StreamHome})
	} else if s == nil && w != nil {
		w.command(StreamCommand{Action: StreamHome})
	}
}

// Pause and Resume hold the video where it is and carry it on; Toggle does whichever it is not doing.
func (f *Feature) Pause()  { f.setPaused(true) }
func (f *Feature) Resume() { f.setPaused(false) }

func (f *Feature) Toggle() {
	if st := f.State(); st.Phase == Paused {
		f.Resume()
	} else {
		f.Pause()
	}
}

func (f *Feature) setPaused(on bool) {
	f.mu.Lock()
	s := f.cur
	if w := f.wait; s == nil && w != nil {
		// Waiting for the stream after a seek: the add-on's player pauses or plays on where it is going.
		f.mu.Unlock()
		action := StreamPlay
		if on {
			action = StreamPause
		}
		if w.command(StreamCommand{Action: action}) {
			f.mu.Lock()
			if f.wait == w {
				w.paused = on
			}
			f.mu.Unlock()
			f.Changed.Emit(struct{}{})
		}
		return
	}
	if s != nil && s.stream {
		f.mu.Unlock()
		action := StreamPlay
		if on {
			action = StreamPause
		}
		if s.streamCommand(StreamCommand{Action: action}) && s.holdExtClock(on) {
			// Shown at once (the controls' icon, the picture held), before the add-on's next clock
			// report says so: a second tap meanwhile undoes the first rather than repeating it.
			f.Changed.Emit(struct{}{})
		}
		return
	}
	f.heldByUs = false
	f.mu.Unlock()
	if s != nil {
		s.setPaused(on)
	}
}

// Covered is the display saying something is over the video (a call, a ring, a turn, a camera): the
// video pauses under it, and carries on when it is gone if it was playing when it came.
func (f *Feature) Covered(on bool) {
	f.mu.Lock()
	if on == f.covered {
		f.mu.Unlock()
		return
	}
	f.covered = on
	s := f.cur
	held := f.heldByUs
	f.mu.Unlock()
	if s == nil || s.stream {
		return
	}
	switch {
	case on && !s.paused():
		slog.Info("video: covered; paused under it", "id", s.id)
		s.setPaused(true)
		f.mu.Lock()
		f.heldByUs = true
		f.mu.Unlock()
	case !on && held:
		slog.Info("video: uncovered; going on", "id", s.id)
		f.mu.Lock()
		f.heldByUs = false
		f.mu.Unlock()
		s.setPaused(false)
	}
}

// Running is whether a video is up and going: playing or loading, or paused only because something
// covered it (Covered), as the listening screen of a turn does. It is what a stop said to the device
// can mean, where a video somebody paused is not: the stop word only acts while the device is doing
// something, and a turn opened over a playing video pauses it before the "stop" in it is heard.
func (f *Feature) Running() bool {
	f.mu.Lock()
	s, held := f.cur, f.heldByUs
	f.mu.Unlock()
	return s != nil && !s.stream && (held || !s.paused())
}

// State is the player now.
func (f *Feature) State() State {
	f.mu.Lock()
	s, a, w := f.cur, f.ask, f.wait
	if w != nil {
		c := *w
		w = &c
	}
	st := State{Phase: Idle, Ended: f.ended, Failed: f.failed, Err: f.err, ErrAt: f.errAt}
	if a != nil {
		st.AskID = a.id
	}
	f.mu.Unlock()
	switch {
	case s != nil:
		st.ID, st.Title, st.Origin, st.From, st.Host, st.Stream = s.id, s.req.Title, s.req.Origin, s.req.From, Host(s.u), s.stream
		st.Controls = s.stream && s.streamControl != nil
		shown, dropped, started := s.numbers()
		st.Shown, st.Dropped, st.Frames = shown, dropped, started
		s.mu.Lock()
		st.Dur, st.Aspect = s.info.Duration, s.aspect
		s.mu.Unlock()
		st.Phase = Loading
		// Where it is, and while it is still loading (after a seek) where it is going to start.
		st.Pos = s.position(started)
		if started {
			st.Phase = Playing
			if s.paused() {
				st.Phase = Paused
			}
		}
	case a == nil && w != nil:
		st.ID, st.Title, st.Origin, st.From, st.Phase = w.id, w.title, w.origin, w.from, Loading
		st.Stream, st.Controls, st.Waiting = true, w.control != nil, true
		st.Pos, st.Dur = w.pos, w.dur
		if w.paused {
			st.Phase = Paused // still with no picture (Frames): the controls say it is loading
		}
	case a != nil:
		st.ID, st.Title, st.Origin, st.From, st.Phase = a.id, a.req.Title, a.req.Origin, a.req.From, Asking
		if u, err := CheckURL(a.req.URL); err == nil {
			st.Host = u.Hostname()
		}
	}
	return st
}

// Unwatched is the display saying something is over the picture that leaves the video playing (the
// settings sheet): its sound goes on, and its frames are let go as they fall due, as nothing shows
// them. Left in the queue they would fill it, and the decoder, which makes the picture and the sound
// together, would stop for room, the sound with it. It lasts until said otherwise or the video ends.
func (f *Feature) Unwatched(on bool) {
	f.mu.Lock()
	f.unwatched = on
	start := on && !f.letting
	if start {
		f.letting = true
	}
	f.mu.Unlock()
	if start {
		go f.letGo()
	}
}

// letGoRuns is how many letGo loops are running, for the tests.
var letGoRuns atomic.Int32

// letGo takes the frames as they fall due and gives them back at once, while the video is unwatched.
// Only one runs: Unwatched(true) again while it sleeps finds it still running (letting) and leaves it.
// The video ending (stopped, over, failed) ends it, and Unwatched with it: the screen may not draw
// again to say so (it went off with the settings open).
func (f *Feature) letGo() {
	letGoRuns.Add(1)
	defer letGoRuns.Add(-1)
	for {
		f.mu.Lock()
		if !f.unwatched || f.cur == nil {
			f.unwatched, f.letting = false, false
			f.mu.Unlock()
			return
		}
		f.mu.Unlock()
		fr, wait, ok := f.Next()
		switch {
		case fr != nil:
			f.Done(fr)
		case !ok:
			time.Sleep(50 * time.Millisecond) // not started yet, or over: looked at again
		default:
			time.Sleep(min(max(wait, 2*time.Millisecond), 100*time.Millisecond))
		}
	}
}

// Next is the frame due on the screen now, or how long until one is; ok is false with no picture to
// show. The screen hands each frame back with Done once the next is up.
func (f *Feature) Next() (fr *Frame, wait time.Duration, ok bool) {
	f.mu.Lock()
	s := f.cur
	f.mu.Unlock()
	if s == nil {
		return nil, 0, false
	}
	if _, _, started := s.numbers(); !started {
		return nil, 0, false
	}
	fr, wait = s.next()
	if fr != nil {
		fr.owner = s
	}
	return fr, wait, true
}

// Done takes a frame back.
func (f *Feature) Done(fr *Frame) {
	if fr == nil || fr.owner == nil {
		return
	}
	fr.owner.done(fr)
}

// The package's own calls, which the DLNA renderer and the setup page use on every device.

func Play(req Request) (uint64, error)       { return Get().Play(req) }
func Stop()                                  { Get().Stop() }
func StopID(id uint64)                       { Get().StopID(id) }
func Pause()                                 { Get().Pause() }
func Resume()                                { Get().Resume() }
func Seek(id uint64, to time.Duration) error { return Get().Seek(id, to) }
func Seekable(id uint64) (ok, known bool)    { return Get().Seekable(id) }
func Refit(id uint64) (Aspect, error)        { return Get().Refit(id) }
func Refittable(id uint64) (ok, known bool)  { return Get().Refittable(id) }
func Current() State                         { return Get().State() }
func Running() bool                          { return Get().Running() }
func SetOn(on bool)                          { Get().SetOn(on) }
func SetDLNA(on bool)                        { Get().SetDLNA(on) }
func Listen(fn func())                       { Get().Changed.Listen(func(struct{}) { fn() }) }

// DLNAOn is whether the DLNA renderer takes videos now.
func DLNAOn() bool {
	c := config.Get().Video
	return c.On && c.DLNA && Installed()
}
