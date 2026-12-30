// Package camstream serves the device's own camera over RTSP, so a recorder (Frigate, an NVR, go2rtc) can
// record it like any other camera: rtsp://<device>:8554/camera, with a login. A recorder that adds cameras
// by ONVIF finds the stream through onvif.go.
//
// Where the image carries techo5-h264 (lib/h264enc), the stream is H.264 (lib/rtph264), which every recorder
// takes, UniFi Protect too, which takes nothing else from an ONVIF camera: at most h264FPS pictures a second,
// a keyframe every keyEvery, each viewer started on a keyframe. Should the encoder fail, the stream goes back
// to JPEG for a while (h264Rest); a viewer then let go comes back to that.
//
// Without it the stream is JPEGs, carried as RTP/JPEG (lib/rtpjpeg), which ffmpeg
// and everything built on it reads. Each picture is encoded once, at most maxFPS a second, and sent to
// every viewer. On the 2nd gen Show 8 whose kernel has the MT8183's JPEG encoder (hardware/jpegenc), the
// encoder makes them instead of the cores, at most hwFPS a second (hwStream). RTP goes over the RTSP connection itself (TCP, interleaved): one port to let through, and
// nothing to lose on Wi-Fi.
//
// Off on a new device, and never on without a password: a camera that anybody on the network could watch
// is not one to leave lying around. Turning it off, saving a new login and closing the lens cover each end
// every connection; the mute button stops the camera, as it does everywhere. At most maxViewers watch at
// once.
package camstream

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/HuskerMinion/techo5/echod/internal/android/setup"
	"image"
	"image/color"
	"image/jpeg"
	"log/slog"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/security"
	"github.com/HuskerMinion/techo5/echod/internal/feature/web"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/camera"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/jpegenc"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/h264enc"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hook"
	"github.com/HuskerMinion/techo5/echod/internal/lib/rtph264"
	"github.com/HuskerMinion/techo5/echod/internal/lib/rtpjpeg"
)

func init() {
	component.Register(component.Network, Get(), component.Order(30))
}

const (
	// Port is where the camera is served.
	Port = "8554"

	// Path is the camera's address on it.
	Path = "/camera"

	// maxViewers is how many may watch at once, maxPending how many connections may be open that have not
	// logged in yet, and maxPendingFrom how many of those one address may have.
	maxViewers     = 2
	maxPending     = 4
	maxPendingFrom = 2

	// maxFPS is the most pictures a second the stream sends: enough for a recorder's detection, and a
	// JPEG encode each on a small CPU.
	maxFPS = 10

	// hwFPS is the same where the JPEG encoder makes the pictures (hwStream): half the sensor's rate. The
	// cores are left the half-size picture and its YUYV, so the stream goes at two to three times the
	// rate it reached with the encode on a core, for about the same CPU; the armv7 daemon reaches about
	// 10 a second. A picture at quality is about 56 KB of a lit room and 120 KB of a dark one.
	hwFPS = 15

	// quality is the JPEG quality of the stream: a recorder's picture, not a still.
	quality = 70

	// h264FPS is the most pictures a second the H.264 stream sends: the Show 5's sensor's own rate, so
	// every frame goes and none is left out. A rate under the sensor's leaves out some frames and not
	// others, and motion stutters: at 12 of 16 the gaps run 62, 62, 62, 125 ms. Development and encode
	// run side by side, about 41 and 45 ms an 800×600 picture on a Show 5's cores. A P-frame of a still
	// room is a few hundred bytes, so the rate costs little on the wire.
	h264FPS = 16

	// h264Pace is the most pictures a second the H.264 stream is let through, above h264FPS: the bound is
	// there for a camera much faster than the encode, not to thin the Show 5's.
	h264Pace = 20

	// keyEvery is how often the H.264 stream has a keyframe, in pictures: every two seconds, so a recorder
	// that joins, or loses a picture, waits no longer than that.
	keyEvery = 2 * h264FPS

	// h264Preprocess is openh264's background detection and adaptive quantization (h264enc.Settings), not
	// its denoising, which more than doubles the time a picture takes.
	h264Preprocess = 2 | 4

	// h264Rest is how long the stream stays JPEG after the encoder failed.
	h264Rest = 10 * time.Minute

	// h264Queue is how many access units may wait for a viewer: an H.264 picture cannot be skipped the
	// way a JPEG can, so a viewer that falls further behind is started again at the next keyframe.
	h264Queue = 8
)

// codec is what the stream is sent as.
type codec int

const (
	codecJPEG codec = iota
	codecH264
)

func (c codec) String() string {
	if c == codecH264 {
		return "H.264"
	}
	return "JPEG"
}

// media is a picture ready to go out as RTP: an rtpjpeg.Frame or an rtph264.Frame.
type media interface {
	Packets(seq *uint16, ts, ssrc uint32, mtu int) [][]byte
}

// encoder is a running H.264 encoder (h264enc.Encoder); replaced in tests.
type encoder interface {
	Encode(img image.Image, key bool) (au []byte, isKey bool, err error)
	Close()
}

var errCodec = errors.New("the stream is being sent in another codec than the one described")

// frame is a camera frame: when the camera took it, and its picture, developed when called.
type frame struct {
	at      time.Time
	develop func() image.Image
}

// stamped is a picture ready to go out, with when the camera took it: its RTP timestamp, so a viewer
// plays the pictures as far apart as they were taken, however unevenly the encode hands them over.
type stamped struct {
	media
	at time.Time
}

var errFull = errors.New("as many viewers as the stream takes are watching")

// Feature is the switch, the server and the pictures they share.
type Feature struct {
	on        *esphome.Switch
	discovery *esphome.Switch
	// loginFromHA lets Home Assistant set the login (camera_credentials).
	loginFromHA *esphome.Switch

	// frames starts the camera and hands its pictures over until release, each still to be developed, so
	// one skipped costs nothing; replaced in tests.
	frames func() (<-chan frame, func(), error)
	// available is whether the device has a camera to stream; replaced in tests.
	available func() bool
	// h264OK is whether there is an H.264 encoder, and newEncoder starts one; replaced in tests.
	h264OK     func() bool
	newEncoder func(h264enc.Settings) (encoder, error)
	// wantKey asks the encoder for a keyframe, for a viewer that is waiting for one.
	wantKey atomic.Bool

	// Changed fires when somebody starts or stops watching.
	Changed hook.Hook[struct{}]

	wake   chan struct{}
	guard  guard
	nonces nonces

	// startMu keeps one viewer's start or stop of the camera from crossing another's, without holding mu
	// for the time a camera takes to start.
	startMu sync.Mutex

	mu      sync.Mutex
	ln      net.Listener
	conns   map[net.Conn]struct{}
	pending int                 // connections that have not logged in
	waiting map[string]int      // the same, by address
	since   map[net.Conn]waiter // each connection not logged in yet, and when it came
	subs    map[chan media]bool // each viewer, and whether it waits for a keyframe
	stopPic func()              // ends the pictures, while anybody watches
	codec   codec               // what the pictures are sent as, while anybody watches
	h264Off time.Time           // H.264 is not tried again before this, after the encoder failed
	params  h264Params          // the H.264 stream's parameter sets, for the SDP
	pages   int                 // camera web pages being sent (webpages.go)
	toHA    int                 // Home Assistant's camera entity being sent pictures (HomeAssistantWatching)
	pageGen uint64              // moves on when open page streams must end: a new login, the lens cover (PageGen)
}

var (
	once   sync.Once
	shared *Feature
)

// Get is the one.
func Get() *Feature {
	once.Do(func() { shared = build() })
	return shared
}

func build() *Feature {
	f := &Feature{
		on: &esphome.Switch{Base: esphome.Base{
			ObjectID: "camera_streaming", Name: "Camera streaming", Icon: "mdi:cctv", Category: esphome.CategoryConfig,
		}},
		frames:    cameraFrames,
		available: offered,
		wake:      make(chan struct{}, 1),
		conns:     map[net.Conn]struct{}{},
		waiting:   map[string]int{},
		since:     map[net.Conn]waiter{},
		subs:      map[chan media]bool{},
		h264OK:    h264enc.Available,
		newEncoder: func(s h264enc.Settings) (encoder, error) {
			e, err := h264enc.Start(s)
			if err != nil {
				return nil, err
			}
			return e, nil
		},
	}
	f.discovery = &esphome.Switch{
		Base: esphome.Base{ObjectID: "camera_discovery", Name: "Camera discovery (ONVIF)", Icon: "mdi:access-point-network",
			Category: esphome.CategoryConfig},
		OnCommand: func(on bool) {
			f.discovery.Set(on)
			if err := config.Set().CamStream().Discovery(on); err != nil {
				slog.Error("saving the camera's discovery failed", "err", err)
			}
			f.poke()
		},
	}
	f.loginFromHA = &esphome.Switch{
		Base: esphome.Base{ObjectID: "camera_login_from_ha", Name: "Camera login from Home Assistant", Icon: "mdi:key-chain",
			Category: esphome.CategoryConfig},
		OnCommand: func(on bool) {
			f.loginFromHA.Set(on)
			if err := config.Set().CamStream().LoginFromHA(on); err != nil {
				slog.Error("saving camera login from Home Assistant failed", "err", err)
			}
		},
	}
	f.on.OnCommand = func(on bool) {
		f.on.Set(on)
		if err := config.Set().CamStream().On(on); err != nil {
			slog.Error("saving camera streaming failed", "err", err)
		}
		panelCameraSwitch(on)
		f.poke()
	}
	return f
}

func (f *Feature) Name() string { return "camera streaming" }

// Entities are the switch, the discovery switch and the switch that lets Home Assistant set the login,
// on a device with a camera only.
func (f *Feature) Entities() []esphome.Entity {
	if !f.available() {
		return nil
	}
	return []esphome.Entity{f.on, f.discovery, f.loginFromHA}
}

// Actions: camera_credentials sets the stream's login from Home Assistant, by the setup page's rules
// (SetLogin), only with the Camera login from Home Assistant switch on (off by default) and only over a
// Home Assistant link encrypted with the device's key: a password sent in the clear is not one to trust.
func (f *Feature) Actions() []*esphome.Action {
	if !f.available() {
		return nil
	}
	return []*esphome.Action{{
		Name: "camera_credentials",
		Args: []esphome.Arg{{Name: "username", Type: esphome.ArgString}, {Name: "password", Type: esphome.ArgString}},
		Run: func(c esphome.Call) (any, error) {
			return nil, setCredentials(c.String("username"), c.String("password"))
		},
	}}
}

// setCredentials is camera_credentials, with what it asks of the device to be allowed.
var setCredentials = func(user, pass string) error {
	if !config.Get().CamStream.LoginFromHA {
		slog.Warn("camera streaming: login from Home Assistant refused: its switch is off")
		return errors.New("camera_credentials: turn on Camera login from Home Assistant first")
	}
	if !security.Encrypted() {
		slog.Warn("camera streaming: login refused while Home Assistant's link has no device key")
		return errors.New("camera_credentials: the device has no API encryption key; set one first")
	}
	user = strings.TrimSpace(user)
	if err := SetLogin(user, pass); err != nil {
		return fmt.Errorf("camera_credentials: %w", err)
	}
	slog.Info("camera streaming: login set from Home Assistant")
	return nil
}

func (f *Feature) Restore(c config.Config) {
	f.on.Set(c.CamStream.On)
	panelCameraSwitch(c.CamStream.On)
	f.discovery.Set(c.CamStream.Discovery)
	f.loginFromHA.Set(c.CamStream.LoginFromHA)
}

// poke has the listener looked at again, for a change to the switch.
func (f *Feature) poke() {
	select {
	case f.wake <- struct{}{}:
	default:
	}
	web.Wake() // the ONVIF services are on the web port, and come and go with the stream
}

// Poke is for the setup page once it has saved a login: whoever logged in with the old one is let go.
func Poke() {
	f := Get()
	f.dropAll()
	f.endPages()
	f.poke()
}

// PageGen is the generation a camera page stream started in; once it moves on, the stream ends: the
// login it came in with may be gone, or the lens cover closed.
func PageGen() uint64 {
	f := Get()
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.pageGen
}

func (f *Feature) endPages() {
	f.mu.Lock()
	f.pageGen++
	f.mu.Unlock()
}

// Offered is whether the device has a camera to stream, for the setup page.
func Offered() bool { return Get().available() }

// Watching is whether anybody is being sent the camera, over the stream or a camera page, for the screen.
func Watching() bool { return Get().watching() }

func (f *Feature) watching() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.subs) > 0 || f.pages > 0
}

// wanted is whether the camera is to be served: on, with a password, on a device with a camera.
func (f *Feature) wanted() bool {
	c := config.Get().CamStream
	return c.On && c.Pass != "" && f.available()
}

// Run keeps the port open while the camera is to be served, and shut while it is not.
func (f *Feature) Run(ctx context.Context) error {
	var stopDiscovery context.CancelFunc
	defer func() {
		if stopDiscovery != nil {
			stopDiscovery()
		}
	}()
	defer f.close()
	defer onCover(func() { f.dropAll(); f.endPages() })()
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	for {
		switch want := f.wanted(); {
		case want && f.listener() == nil:
			ln, err := net.Listen("tcp", ":"+Port)
			if err != nil {
				slog.Error("camera streaming: the port could not be opened", "err", err)
			} else {
				f.mu.Lock()
				f.ln = ln
				f.mu.Unlock()
				slog.Info("camera streaming: on", "port", Port)
				go f.serve(ln)
			}
		case !want && f.listener() != nil:
			f.close()
			slog.Info("camera streaming: off")
		}
		// WS-Discovery while the stream is served and its own switch is on.
		switch discover := f.listener() != nil && config.Get().CamStream.Discovery; {
		case discover && stopDiscovery == nil:
			dctx, cancel := context.WithCancel(ctx)
			stopDiscovery = cancel
			go f.discover(dctx)
			slog.Info("camera streaming: answering discovery")
		case !discover && stopDiscovery != nil:
			stopDiscovery()
			stopDiscovery = nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-f.wake:
		case <-tick.C:
		}
	}
}

func (f *Feature) listener() net.Listener {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ln
}

// close shuts the port and every connection made through it.
func (f *Feature) close() {
	f.mu.Lock()
	ln := f.ln
	f.ln = nil
	f.mu.Unlock()
	if ln != nil {
		_ = ln.Close()
	}
	f.dropAll()
}

// dropAll ends every connection; each session lets its pictures go as it ends.
func (f *Feature) dropAll() {
	f.mu.Lock()
	conns := make([]net.Conn, 0, len(f.conns))
	for c := range f.conns {
		conns = append(conns, c)
	}
	f.mu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
}

// away is web.AwayConn; a test sets its own, since nothing here can dial from a tailnet address.
var away = web.AwayConn

// serve takes connections until the listener is closed.
func (f *Feature) serve(ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		// Never one from away, over the tailnet: RTSP has its own listener, outside the web server's gate.
		if away(conn.RemoteAddr().String(), conn.LocalAddr().String()) || !f.admit(ln, conn, hostOf(conn.RemoteAddr())) {
			_ = conn.Close()
			continue
		}
		go f.session(conn)
	}
}

// waiter is a connection that has not logged in yet: where from, and since when.
type waiter struct {
	from string
	at   time.Time
}

// admit counts a new connection as one that has not logged in, unless its address has as many waiting
// as it may, its address is locked out, or the listener it came in on has been shut since. With every
// place taken, the connection that has waited longest is let go for it: a recorder logs in at once, so
// what has waited longest is what never meant to.
func (f *Feature) admit(ln net.Listener, conn net.Conn, from string) bool {
	if f.guard.refused(from) {
		return false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ln != ln || f.waiting[from] >= maxPendingFrom {
		return false
	}
	if f.pending >= maxPending {
		var oldest net.Conn
		var at time.Time
		for c, w := range f.since {
			if oldest == nil || w.at.Before(at) {
				oldest, at = c, w.at
			}
		}
		if oldest == nil {
			return false
		}
		f.unwait(oldest)
		_ = oldest.Close()
	}
	f.pending++
	f.waiting[from]++
	f.since[conn] = waiter{from: from, at: time.Now()}
	f.conns[conn] = struct{}{}
	return true
}

// loggedIn moves a connection from waiting to logged in.
func (f *Feature) loggedIn(conn net.Conn) {
	f.mu.Lock()
	f.unwait(conn)
	f.mu.Unlock()
}

// gone forgets a connection.
func (f *Feature) gone(conn net.Conn) {
	f.mu.Lock()
	delete(f.conns, conn)
	f.unwait(conn)
	f.mu.Unlock()
}

// unwait takes a connection off the waiting, once, if it is on it; f.mu is held.
func (f *Feature) unwait(conn net.Conn) {
	w, ok := f.since[conn]
	if !ok {
		return
	}
	delete(f.since, conn)
	f.pending--
	if f.waiting[w.from]--; f.waiting[w.from] <= 0 {
		delete(f.waiting, w.from)
	}
}

// subscribe hands a viewer the pictures, as c, starting the camera for the first one. A later viewer that
// was described another codec than the pictures are going out as is refused (errCodec).
func (f *Feature) subscribe(c codec) (<-chan media, func(), error) {
	f.startMu.Lock()
	defer f.startMu.Unlock()
	f.mu.Lock()
	n := len(f.subs)
	running := f.codec
	f.mu.Unlock()
	if n >= maxViewers {
		return nil, nil, errFull
	}
	if n > 0 && running != c {
		return nil, nil, errCodec
	}
	if n == 0 {
		wantYUV.Store(c == codecH264) // before the camera starts: it sizes the frame queue
		frames, release, err := f.frames()
		if err != nil {
			return nil, nil, err
		}
		stop := make(chan struct{})
		var once sync.Once
		f.mu.Lock()
		f.stopPic = func() { once.Do(func() { close(stop); release() }) }
		f.codec = c
		f.mu.Unlock()
		go f.pump(frames, stop, c)
	}
	queue := 1
	if c == codecH264 {
		queue = h264Queue
		f.wantKey.Store(true)
	}
	ch := make(chan media, queue)
	f.mu.Lock()
	f.subs[ch] = c == codecH264
	f.mu.Unlock()
	f.Changed.Emit(struct{}{})
	return ch, func() { f.unsubscribe(ch) }, nil
}

// unsubscribe lets a viewer go, and the camera with the last one.
func (f *Feature) unsubscribe(ch chan media) {
	f.startMu.Lock()
	defer f.startMu.Unlock()
	f.mu.Lock()
	if _, ok := f.subs[ch]; !ok {
		f.mu.Unlock()
		return
	}
	delete(f.subs, ch)
	close(ch)
	var stop func()
	if len(f.subs) == 0 {
		stop, f.stopPic = f.stopPic, nil
	}
	f.mu.Unlock()
	if stop != nil {
		stop()
	}
	f.Changed.Emit(struct{}{})
}

// pump encodes the camera's pictures, as c, at most fpsOf(c) a second, and hands each to every viewer.
// When the camera stops by itself, or the H.264 encoder fails, every viewer is let go. A frame that
// comes too soon is kept and sent when its time comes, so the last one always goes out: when the
// sensor stops for the mute, its last frame is the black one, and none follows it.
//
// A JPEG viewer that is behind gets the newest picture only. An H.264 viewer waits for a keyframe, at
// the start and whenever it falls h264Queue pictures behind: a P-frame without the ones before it is
// a smear until the next keyframe.
func (f *Feature) pump(frames <-chan frame, stop <-chan struct{}, c codec) {
	if c == codecH264 {
		// Every core stays on while the stream develops and encodes: the hotplug governor parks the
		// ones it thinks idle and wakes them late, and a picture waiting on one is late.
		if err := setup.HoldAll("camera stream", true); err != nil {
			slog.Debug("camera streaming: holding the cores", "err", err)
		}
		defer func() { _ = setup.HoldAll("camera stream", false) }()
	}
	interval := time.Second / time.Duration(fpsOf(c))
	if c == codecH264 {
		// Paced above the rate it says, so a sensor a shade faster than its nominal rate (the Show 5's runs
		// at 16.2) has none of its frames left out: each one left out is a stall.
		interval = time.Second / h264Pace
	}
	if layout.OnAndroid() {
		interval = time.Second / 15 // Android already encoded the frame; the daemon only packetizes it.
	}
	gaps.forget()
	paced.forget()
	st := &rateStats{}
	st.start(c)
	defer st.flush()
	// The H.264 encode runs beside the development (encodeLoop): the next frame is developed while the
	// helper encodes the last, so a picture takes the longer of the two, not their sum.
	var work chan shot
	var encDone chan struct{}
	if c == codecH264 {
		// Room for a couple of developed pictures, so an encode that runs long holds the next ones up
		// rather than having them left out: they go out late, stamped when they were taken.
		work, encDone = make(chan shot, 2), make(chan struct{})
		go f.encodeLoop(work, encDone, st)
		defer func() {
			close(work)
			<-encDone
		}()
	}
	var last time.Time
	var held frame
	var due <-chan time.Time
	for {
		var develop frame
		select {
		case <-stop:
			return
		case <-encDone: // nil, and never ready, for JPEG
			return // the encoder failed and let the viewers go
		case <-due:
			select {
			case <-stop: // both ready: stopping wins
				return
			default:
			}
			develop, held, due = held, frame{}, nil
		case next, ok := <-frames:
			if !ok {
				f.letAllGo()
				return
			}
			st.took()
			// A frame that comes a little early is taken, not held: the sensor's period is not exactly
			// the interval, and holding each one a fraction would leave one out every few seconds.
			if wait := interval - time.Since(last); wait > interval/4 {
				held = next // the newest waiting one
				if due == nil {
					due = time.After(wait)
				}
				continue
			}
			develop, held, due = next, frame{}, nil
		}
		last = time.Now()
		img := develop.develop()
		st.developed(time.Since(last))
		if img == nil {
			continue
		}
		if c == codecH264 {
			select {
			case work <- shot{img, develop.at}:
			case <-stop:
				return
			case <-encDone:
				return
			}
			continue
		}
		var b []byte
		var err error
		if raw, ok := img.(interface{ RawJPEG() []byte }); ok {
			b = raw.RawJPEG()
		} else {
			b, err = encode(eighths(img))
		}
		if err != nil {
			continue
		}
		jp, err := rtpjpeg.Parse(b)
		if err != nil {
			slog.Warn("camera streaming: a picture that cannot be sent", "err", err)
			continue
		}
		f.deliver(stamped{jp, develop.at}, true, codecJPEG)
		st.sentOne()
	}
}

// encodeLoop encodes the pictures that come on work and hands them out, until work closes. Should the
// encoder fail, it puts the stream back to JPEG and lets every viewer go. done closes as it returns.
func (f *Feature) encodeLoop(work <-chan shot, done chan<- struct{}, st *rateStats) {
	var enc encoder
	defer func() {
		if enc != nil {
			enc.Close()
		}
		close(done)
	}()
	fail := func(err error) {
		f.h264Failed(err)
		// Not on this goroutine: letting the last viewer go stops the pump, which waits for this loop.
		go f.letAllGo()
	}
	for sh := range work {
		img := sh.img
		if enc == nil {
			b := img.Bounds()
			var err error
			if enc, err = f.newEncoder(h264Settings(b.Dx(), b.Dy())); err != nil {
				fail(err)
				return
			}
		}
		t0 := time.Now()
		au, isKey, err := enc.Encode(img, f.wantKey.Swap(false))
		st.encoded(time.Since(t0), len(au))
		if y, ok := img.(*image.YCbCr); ok {
			recycle(y) // the helper has its copy
		}
		if err != nil {
			enc = nil // it ended itself
			fail(err)
			return
		}
		if len(au) == 0 {
			st.skipped()
			continue // skipped by the rate control
		}
		fr, err := rtph264.Parse(au)
		if err != nil {
			continue
		}
		if sps, pps := fr.ParamSets(); sps != nil && pps != nil {
			b := img.Bounds()
			f.mu.Lock()
			f.params = h264Params{w: b.Dx() &^ 1, h: b.Dy() &^ 1, sps: sps, pps: pps}
			f.mu.Unlock()
		}
		f.deliver(stamped{fr, sh.at}, isKey || fr.Key, codecH264)
		st.sentOne()
	}
}

// shot is a developed picture on its way to the encoder, with when the camera took it.
type shot struct {
	img image.Image
	at  time.Time
}

// gaps are the longest waits between frames over the rate log's minute: as the camera took them, and as
// they were handed to viewers. A stream that stutters has one of them well over its frame interval.
var gaps gapTracker

// paced are the same gaps as the pictures were written to viewers, after playoutDelay evened them out.
var paced gapTracker

type gapTracker struct {
	mu               sync.Mutex
	lastCap, lastOut time.Time
	capWorst         time.Duration
	outWorst         time.Duration
	capLong, outLong int // gaps over 100 ms
}

// longGap is a wait between frames that a viewer sees as a stall at 16 a second.
const longGap = 100 * time.Millisecond

func (g *gapTracker) capture(at time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.lastCap.IsZero() {
		d := at.Sub(g.lastCap)
		g.capWorst = max(g.capWorst, d)
		if d > longGap {
			g.capLong++
		}
	}
	g.lastCap = at
}

func (g *gapTracker) out(now time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.lastOut.IsZero() {
		d := now.Sub(g.lastOut)
		g.outWorst = max(g.outWorst, d)
		if d > longGap {
			g.outLong++
		}
	}
	g.lastOut = now
}

// take is the gaps since the last take, and starts them again.
func (g *gapTracker) take() (capWorst, outWorst time.Duration, capLong, outLong int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	capWorst, outWorst, capLong, outLong = g.capWorst, g.outWorst, g.capLong, g.outLong
	g.capWorst, g.outWorst, g.capLong, g.outLong = 0, 0, 0, 0
	return
}

// forget starts the next stream afresh: the gap between two streams is not a stall.
func (g *gapTracker) forget() {
	g.mu.Lock()
	g.lastCap, g.lastOut = time.Time{}, time.Time{}
	g.mu.Unlock()
	g.take()
}

// deliver hands a picture to every viewer. A JPEG viewer that is behind gets the newest only. An H.264
// viewer waiting for a keyframe gets nothing until one; one that falls h264Queue behind waits for the
// next, which it asks for.
func (f *Feature) deliver(pic media, key bool, c codec) {
	gaps.out(time.Now())
	f.mu.Lock()
	defer f.mu.Unlock()
	for ch, waiting := range f.subs {
		if waiting {
			if !key {
				continue
			}
			f.subs[ch] = false
		}
		if c == codecH264 {
			select {
			case ch <- pic:
			default: // too far behind: it starts again at a keyframe
				f.subs[ch] = true
				f.wantKey.Store(true)
			}
			continue
		}
		select {
		case <-ch: // behind: the older picture goes
		default:
		}
		ch <- pic
	}
}

// rateStats are what the stream did over the last statsEvery, logged then, so a stream that falls short
// of its rate says why: the camera offering too few frames, developing them, or encoding them. The pump
// and the encoder each count their part.
type rateStats struct {
	mu                 sync.Mutex
	c                  codec
	since              time.Time
	seen0              int64 // cameraSeen at the start
	staleAt            int64 // camera.StaleSlots at the last log
	taken, sent, skips int
	devN, encN         int
	devTime, encTime   time.Duration
	devWorst, encWorst time.Duration
	bytes              int
}

// statsEvery is how often a running stream logs its rate.
const statsEvery = time.Minute

// frameQueue is how many camera frames may wait for the H.264 stream: a quarter of a second of them.
const frameQueue = 4

// recycle hands a YCbCr picture back to the camera, once encoded; replaced in tests.
var recycle = camera.RecycleYCbCr

// wantYUV is whether the stream's pictures go to the H.264 encoder, which takes YCbCr (cameraFrames).
var wantYUV atomic.Bool

// cameraSeen counts the frames the camera has handed the stream, skipped ones too.
var cameraSeen atomic.Int64

func (s *rateStats) start(c codec) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reset(c)
	s.staleAt = camera.StaleSlots()
}

// reset starts the counts again; s.mu is held.
func (s *rateStats) reset(c codec) {
	s.c, s.since, s.seen0 = c, time.Now(), cameraSeen.Load()
	s.taken, s.sent, s.skips, s.devN, s.encN, s.bytes = 0, 0, 0, 0, 0, 0
	s.devTime, s.encTime, s.devWorst, s.encWorst = 0, 0, 0, 0
}

func (s *rateStats) skipped() {
	s.mu.Lock()
	s.skips++
	s.mu.Unlock()
}

func (s *rateStats) took() {
	s.mu.Lock()
	s.taken++
	s.mu.Unlock()
}

func (s *rateStats) developed(d time.Duration) {
	s.mu.Lock()
	s.devN++
	s.devTime += d
	s.devWorst = max(s.devWorst, d)
	s.mu.Unlock()
}

func (s *rateStats) encoded(d time.Duration, n int) {
	s.mu.Lock()
	s.encN++
	s.encTime += d
	s.encWorst = max(s.encWorst, d)
	s.bytes += n
	s.mu.Unlock()
}

// sentOne counts a picture handed out, and logs once statsEvery has passed.
func (s *rateStats) sentOne() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sent++
	if time.Since(s.since) >= statsEvery {
		s.log()
	}
}

func (s *rateStats) flush() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.log()
}

// log says the counts and starts them again; s.mu is held.
func (s *rateStats) log() {
	secs := time.Since(s.since).Seconds()
	if secs < 1 || s.taken == 0 {
		return
	}
	capWorst, outWorst, capLong, outLong := gaps.take()
	stale := camera.StaleSlots()
	staleNew := stale - s.staleAt
	s.staleAt = stale
	_, pacedWorst, _, pacedLong := paced.take()
	avg := func(t time.Duration, n int) time.Duration {
		if n == 0 {
			return 0
		}
		return (t / time.Duration(n)).Round(100 * time.Microsecond)
	}
	slog.Info("camera streaming: rate", "codec", s.c,
		"camera_fps", fmt.Sprintf("%.1f", float64(cameraSeen.Load()-s.seen0)/secs),
		"taken_fps", fmt.Sprintf("%.1f", float64(s.taken)/secs), "sent_fps", fmt.Sprintf("%.1f", float64(s.sent)/secs), "skipped", s.skips,
		"develop", avg(s.devTime, s.devN), "develop_worst", s.devWorst.Round(time.Millisecond),
		"encode", avg(s.encTime, s.encN), "encode_worst", s.encWorst.Round(time.Millisecond),
		"kbit_s", int(float64(s.bytes)*8/1000/secs),
		"stale_frames_left_out", staleNew,
		"capture_gap_worst", capWorst.Round(time.Millisecond), "capture_gaps_over_100ms", capLong,
		"encoded_gap_worst", outWorst.Round(time.Millisecond), "encoded_gaps_over_100ms", outLong,
		"sent_gap_worst", pacedWorst.Round(time.Millisecond), "sent_gaps_over_100ms", pacedLong)
	s.reset(s.c)
}

// letAllGo lets every viewer go.
func (f *Feature) letAllGo() {
	f.mu.Lock()
	subs := make([]chan media, 0, len(f.subs))
	for ch := range f.subs {
		subs = append(subs, ch)
	}
	f.mu.Unlock()
	for _, ch := range subs {
		f.unsubscribe(ch)
	}
}

// h264Failed puts the stream back to JPEG for h264Rest.
func (f *Feature) h264Failed(err error) {
	slog.Warn("camera streaming: the H.264 encoder failed; streaming JPEG for a while", "err", err, "for", h264Rest)
	f.mu.Lock()
	f.h264Off = time.Now().Add(h264Rest)
	f.mu.Unlock()
}

// streamCodec is what the stream is sent as: as it is going out while anybody watches, else as the
// next viewer would get it.
func (f *Feature) streamCodec() codec {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stopPic != nil {
		return f.codec
	}
	return f.pick()
}

// pick is the codec a stream starting now goes out as; f.mu is held.
func (f *Feature) pick() codec {
	if layout.OnAndroid() || f.h264OK == nil || !f.h264OK() || time.Now().Before(f.h264Off) {
		return codecJPEG
	}
	return codecH264
}

// fpsOf is the most pictures a second a stream in c sends, and says it sends (ONVIF).
func fpsOf(c codec) int {
	if c == codecH264 {
		return h264FPS
	}
	return streamFPS()
}

// h264Kbps is the bitrate a w×h H.264 stream aims at: 1.5 Mbit/s at 800×600, from 300 kbit/s to 4 Mbit/s.
func h264Kbps(w, h int) int {
	return min(max(w*h/320, 300), 4000)
}

func h264Settings(w, h int) h264enc.Settings {
	return h264enc.Settings{FPS: h264FPS, Kbps: h264Kbps(w, h), KeyEvery: keyEvery, Preprocess: h264Preprocess}
}

// h264Params are the H.264 stream's parameter sets, at the size they were made for.
type h264Params struct {
	w, h     int
	sps, pps []byte
}

// fmtp is the SDP's H.264 parameters: the parameter sets the stream last had, else those of a gray
// picture at the stream's size, encoded once for them. A viewer that is told none takes them from the
// stream, as every keyframe carries them.
func (f *Feature) fmtp() string {
	f.mu.Lock()
	p := f.params
	f.mu.Unlock()
	if p.sps == nil {
		w, h := size()
		if w >= 16 && h >= 16 {
			p = f.probeParams(w, h)
			if p.sps != nil {
				f.mu.Lock()
				if f.params.sps == nil {
					f.params = p
				}
				f.mu.Unlock()
			}
		}
	}
	return rtph264.FMTP(p.sps, p.pps)
}

// probeParams encodes one gray w×h picture for its parameter sets.
func (f *Feature) probeParams(w, h int) h264Params {
	enc, err := f.newEncoder(h264Settings(w, h))
	if err != nil {
		return h264Params{}
	}
	defer enc.Close()
	img := image.NewYCbCr(image.Rect(0, 0, w&^1, h&^1), image.YCbCrSubsampleRatio420)
	for _, p := range [][]byte{img.Y, img.Cb, img.Cr} {
		for i := range p {
			p[i] = 128
		}
	}
	au, _, err := enc.Encode(img, true)
	if err != nil {
		return h264Params{}
	}
	fr, err := rtph264.Parse(au)
	if err != nil {
		return h264Params{}
	}
	sps, pps := fr.ParamSets()
	return h264Params{w: w &^ 1, h: h &^ 1, sps: sps, pps: pps}
}

// offered is a camera whose Android or Linux capture path is available.
func offered() bool { return camera.Available() }

// cameraFrames starts the camera and hands its pictures over, the newest only.
func cameraFrames() (<-chan frame, func(), error) {
	release, err := camera.Get().Acquire()
	if err != nil {
		return nil, nil, err
	}
	// The H.264 stream takes every frame, so a few may wait while a development or an encode runs long:
	// one left out is a stall. The JPEG stream takes the newest only.
	queue := 1
	if wantYUV.Load() {
		queue = frameQueue
	}
	out := make(chan frame, queue)
	stop := camera.Get().Frames.Listen(func(fr *camera.Frame) {
		cameraSeen.Add(1)
		at := fr.At
		if at.IsZero() {
			at = time.Now()
		}
		gaps.capture(at)
		develop := func() image.Image {
			if raw, ok := any(fr).(interface{ RawJPEG() []byte }); ok && len(raw.RawJPEG()) > 0 {
				return panelJPEGImage{frame: fr, jpeg: raw.RawJPEG()}
			}
			// The H.264 encoder takes 4:2:0 YCbCr as it is: where the camera develops straight to it,
			// no RGBA picture is made, nor converted again in the helper.
			if wantYUV.Load() {
				if y, ok := any(fr).(interface{ YCbCr() *image.YCbCr }); ok {
					if img := y.YCbCr(); img != nil {
						return img
					}
					return nil
				}
			}
			if img := fr.Image(); img != nil {
				return img
			}
			return nil // a typed nil would not compare as nil
		}
		// The stream is slower than the sensor: skip, never queue, but keep the newest (the black
		// frame of a sensor that stopped is the last one; see camera.ListenLatest).
		for {
			select {
			case out <- frame{at: at, develop: develop}:
				return
			default:
			}
			select {
			case <-out:
			default:
			}
		}
	})
	return out, func() { stop(); release() }, nil
}

// panelJPEGImage lets RTP/JPEG send Android's already encoded preview frame. Its
// image methods decode only when another consumer actually needs pixels.
type panelJPEGImage struct {
	frame *camera.Frame
	jpeg  []byte
}

func (p panelJPEGImage) RawJPEG() []byte         { return p.jpeg }
func (p panelJPEGImage) ColorModel() color.Model { return color.RGBAModel }
func (p panelJPEGImage) Bounds() image.Rectangle {
	if img := p.frame.Image(); img != nil {
		return img.Bounds()
	}
	return image.Rectangle{}
}
func (p panelJPEGImage) At(x, y int) color.Color {
	if img := p.frame.Image(); img != nil {
		return img.At(x, y)
	}
	return color.Black
}

// hwStream is whether the stream's JPEGs are made by the 2nd gen Show 8's JPEG encoder: its mainline
// kernel, with the encoder there (mtk-jpeg-enc). No other board looks for it.
var hwStream = layout.AthenaMainline() && jpegenc.Available()

// streamFPS is the most pictures a second the stream sends, and says it sends (ONVIF).
func streamFPS() int {
	if hwStream {
		return hwFPS
	}
	return maxFPS
}

// hwFailed is when the encoder last failed a picture, so a failing encoder is logged now and then, not
// for every picture.
var hwFailed atomic.Int64

// encode is a picture as the stream's JPEG: by the JPEG encoder where hwStream, else, or if it fails
// the picture, on a core.
func encode(img image.Image) ([]byte, error) {
	if rgba, ok := img.(*image.RGBA); ok && hwStream && jpegenc.Fits(rgba.Bounds()) {
		b, err := jpegenc.Encode(rgba, quality)
		if err == nil {
			return b, nil
		}
		// Refused while jpegenc backs off after a failure: that failure was logged.
		if now := time.Now().UnixNano(); !errors.Is(err, jpegenc.ErrBackingOff) && now-hwFailed.Load() > int64(time.Minute) {
			hwFailed.Store(now)
			slog.Warn("camera streaming: hardware jpeg failed, encoding on a core", "err", err)
		}
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: quality}); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// eighths is a picture cropped to a size RTP/JPEG can say: a multiple of 8 across and down.
func eighths(img image.Image) image.Image {
	b := img.Bounds()
	w, h := b.Dx()&^7, b.Dy()&^7
	if w == b.Dx() && h == b.Dy() {
		return img
	}
	if sub, ok := img.(interface {
		SubImage(image.Rectangle) image.Image
	}); ok {
		return sub.SubImage(image.Rect(b.Min.X, b.Min.Y, b.Min.X+w, b.Min.Y+h))
	}
	return img
}

// hostOf is an address without its port.
func hostOf(a net.Addr) string {
	if a == nil {
		return ""
	}
	h, _, err := net.SplitHostPort(a.String())
	if err != nil {
		return a.String()
	}
	return h
}
