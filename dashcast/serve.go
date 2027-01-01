package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"
	"log/slog"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

// The conversation with a device, inside the encrypted connection secure.go makes: the device opens
// with one line of JSON, a hello; after that it sends a line per touch. What comes back is messages framed as a 4-byte big-endian length, then a
// kind byte and its payload:
//
//	kindPicture  2-byte x, 2-byte y, then a JPEG to draw with its top left there
//	kindProblem  a sentence for the screen to show: the key was wrong, the page would not load
//	kindHalf     2-byte x, 2-byte y, then a JPEG at half size, to draw doubled with its top left there
//	kindPages    a JSON list of the web pages' names (pages.go), the one answer to a hello asking for it
//	kindKeyboard JSON: a text field on the page got focus ({"up":true,"kind","value","label"}) or lost it
//	             ({"up":false}), for the device to put its keyboard up or away (field.go)
//	kindAlive    nothing: the server is still there, sent every aliveEvery whatever else is (keepAlive).
//	             A device from before it takes it for a kind it does not know, and does nothing with it.
//
// A line from the device is a touch ({"t":"tap"|"down"|"move"|"up","x","y"}), or typing for the field
// with focus: {"t":"text","s":"what was typed"} or {"t":"key","k":"Backspace"|"Enter"|"done"}. A
// dashcast from before typing takes those for touches of no kind, and does nothing with them.
//
// The first picture is the whole screen; after it, only what changed. While most of the screen is
// changing - a page scrolling - the pictures go at half size, a quarter of the work for a device to
// decode, and once it stops the same places follow at full size.
const (
	kindPicture  = 1
	kindProblem  = 2
	kindHalf     = 3
	kindPages    = 4
	kindKeyboard = 5
	kindAlive    = 6
)

// aliveEvery is how often a device is told the server is still there. A page that does not change
// sends no pictures, for hours, and a device could not tell that from a connection that had died with
// its socket open: it kept the last picture up and went on taking taps for it. With this it knows
// within a few of them missed. A variable for the tests.
var aliveEvery = 5 * time.Second

// keepAlive tells the device the server is there until the session ends. A device that takes nothing
// for as long as a write may wait is gone: lost ends the session then, and the tab is parked.
func keepAlive(ctx context.Context, out *sender, lost func()) {
	t := time.NewTicker(aliveEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if out.send(kindAlive) != nil {
				lost()
				return
			}
		}
	}
}

// soft is how much of the screen has to change in one frame before it goes at half size, and
// settle how long after the last such frame the full-size pictures follow.
const (
	soft   = 0.35
	settle = 250 * time.Millisecond
)

type hello struct {
	Name string `json:"name"` // for the log
	W    int    `json:"w"`
	H    int    `json:"h"`
	Path string `json:"path"` // the dashboard, as in Home Assistant's own address bar: /lovelace/0

	// Kiosk is the page without Home Assistant's top bar (browser.go, kioskScript).
	Kiosk bool `json:"kiosk,omitempty"`

	// Page is one of the web pages the server lists, by name (pages.go), in place of a dashboard.
	Page string `json:"page,omitempty"`
	// List asks for the web pages' names, and nothing else.
	List bool `json:"list,omitempty"`
}

type touchMsg struct {
	T string `json:"t"` // tap, down, move, up; or text, key (field.go)
	X int    `json:"x"`
	Y int    `json:"y"`
	S string `json:"s,omitempty"` // text: what was typed
	K string `json:"k,omitempty"` // key: Backspace, Enter, or done
}

// fieldEvery is the least time between two words to the device about the page's field (field.go).
const fieldEvery = 100 * time.Millisecond

// quality is the pictures' JPEG quality: text on a dashboard wants it high, and the pictures are
// small, since mostly only what changed is sent.
const quality = 85

// lineMax is the longest line a device may send, and maxSessions how many screens are served at once.
const (
	lineMax     = 4096
	maxSessions = 8
)

// sessions is how many screens are being served.
var sessions atomic.Int32

// unproven is how many connections may be in their handshake at once. Before the key has been shown
// a connection is anybody on the network, each holding memory and time for up to ten seconds, so a
// few at a time is plenty and the rest are closed at once rather than let pile up.
var unproven = make(chan struct{}, maxSessions)

// failures keeps the log from filling with one line per failed handshake when something keeps trying.
var failures struct {
	sync.Mutex
	last  time.Time
	count int
}

func failedHandshake(from net.Addr, err error) {
	failures.Lock()
	defer failures.Unlock()
	failures.count++
	if time.Since(failures.last) < time.Minute {
		return
	}
	slog.Warn("a device failed the handshake: a wrong key, or not a TECHO5 device", "from", from, "err", err, "failed", failures.count)
	failures.last, failures.count = time.Now(), 0
}

func serve(ctx context.Context, b *browser, g *guard, cfg config, raw net.Conn) {
	defer raw.Close()
	select {
	case unproven <- struct{}{}:
	default:
		failedHandshake(raw.RemoteAddr(), errors.New("too many connections in their handshake"))
		return
	}
	_ = raw.SetReadDeadline(time.Now().Add(10 * time.Second))
	// The key is proved by the handshake, so a device that gets past it has the key.
	c, err := serverHandshake(raw, cfg.key)
	<-unproven
	if err != nil {
		failedHandshake(raw.RemoteAddr(), err)
		return
	}
	// Lines are small - a hello, a touch - and are read with a small limit, so a device cannot send
	// one that never ends.
	lines := bufio.NewScanner(c)
	lines.Buffer(make([]byte, 0, 1024), lineMax)
	if !lines.Scan() {
		return
	}
	var h hello
	if json.Unmarshal(lines.Bytes(), &h) != nil {
		return
	}
	_ = c.SetReadDeadline(time.Time{})
	out := &sender{c: c}

	if h.List {
		names, _ := json.Marshal(pageNames(cfg.pages))
		_ = out.send(kindPages, names)
		return
	}
	if h.W <= 0 || h.H <= 0 || h.W > 4096 || h.H > 4096 {
		return
	}
	// A web page by its name, from the list the server's owner made, or a dashboard.
	var web webPage
	if h.Page != "" {
		// A name that could be no page's is not said back: it is somebody else's words.
		if !pageName(strings.TrimSpace(h.Page)) {
			slog.Warn("a device asked for a web page by no name a page can have", "name", h.Name, "page", fmt.Sprintf("%.40q", h.Page))
			out.problem("That is not the name of a web page.")
			return
		}
		p, ok := findPage(cfg.pages, h.Page)
		if !ok {
			slog.Warn("a device asked for a web page that is not listed", "name", h.Name, "page", h.Page)
			out.problem("The dashboard server has no web page called " + strings.TrimSpace(h.Page) + ".")
			return
		}
		web = p
	} else {
		if !strings.HasPrefix(h.Path, "/") {
			h.Path = "/" + h.Path
		}
		// Dashboards only: see guard.go.
		switch ok, err := g.allows(ctx, h.Path); {
		case err != nil:
			slog.Warn("could not ask Home Assistant what its dashboards are", "err", err)
			out.problem("Can't reach Home Assistant to check the dashboard.")
			return
		case !ok:
			slog.Warn("a device asked for a page that is not a dashboard", "name", h.Name, "path", h.Path)
			out.problem("That page is not a dashboard, so it is not shown.")
			return
		}
	}
	allowed, _ := g.panels(ctx)
	// Each screen is a browser tab of a couple of hundred megabytes, so there is a limit to them.
	if n := sessions.Add(1); n > maxSessions {
		sessions.Add(-1)
		slog.Warn("too many screens at once", "name", h.Name, "most", maxSessions)
		out.problem("The dashboard server is showing as many screens as it can.")
		return
	}
	defer sessions.Add(-1)
	slog.Info("device connected", "name", h.Name, "from", c.RemoteAddr(), "size", [2]int{h.W, h.H}, "path", h.Path, "page", web.name)
	defer slog.Info("device gone", "name", h.Name)

	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// From here on, through a tab that is slow to open as well.
	go keepAlive(sctx, out, cancel)

	// The tab: this screen's parked one if it left a moment ago (warm.go), or a new one. It outlives
	// the session, so it is opened against the server's context, not this connection's.
	key := fmt.Sprintf("%s|%dx%d|%s|%t|%s", h.Name, h.W, h.H, h.Path, h.Kiosk, web.name)
	w := warm.take(key)
	reused := w != nil
	if !reused {
		var tab context.Context
		var closeTab func()
		var err error
		if web.name != "" {
			tab, closeTab, err = b.openPage(ctx, web, h.W, h.H, cfg.zoom)
		} else {
			tab, closeTab, err = b.open(ctx, h.Path, h.W, h.H, cfg.zoom, allowed, h.Kiosk)
		}
		if err != nil {
			slog.Warn("opening the dashboard failed", "name", h.Name, "err", err)
			out.problem("The dashboard would not open: " + err.Error())
			return
		}
		w = newWarmTab(tab, closeTab, key)
	} else {
		slog.Info("dashboard picked up where it was left", "name", h.Name)
	}
	// Parked when this session ends, for the screen to come back to.
	defer warm.park(w)
	tab := w.ctx

	d := &differ{}
	w.watch(func(f *page.EventScreencastFrame) {
		go func() {
			// Acknowledged once handled, which is what paces Chrome: it sends the next frame only
			// after this one is acknowledged, so a slow device holds frames back rather than queuing
			// them - and the acknowledgment waits longer the longer nothing has changed (idle).
			changed := false
			defer func() {
				time.Sleep(d.pace(changed))
				_ = chromedp.Run(tab, page.ScreencastFrameAck(f.SessionID))
			}()
			raw, err := base64.StdEncoding.DecodeString(f.Data)
			if err != nil {
				return
			}
			// A page that redraws without changing sends the same picture again and again, byte for
			// byte: that is found without decoding it.
			if d.same(raw) {
				return
			}
			img, err := png.Decode(bytes.NewReader(raw))
			if err != nil {
				return
			}
			patches := d.changes(img)
			changed = len(patches) > 0
			if err := d.send(patches, out); err != nil {
				cancel()
			}
		}()
	})
	// A tab picked up again shows what it already shows at once: Chrome only sends a frame when
	// something is drawn, and a page left standing may draw nothing new for a while.
	if reused {
		var shot []byte
		ctx, cancelShot := context.WithTimeout(tab, tabAnswer)
		err := chromedp.Run(ctx, chromedp.ActionFunc(func(ctx context.Context) error {
			var err error
			shot, err = page.CaptureScreenshot().WithFormat(page.CaptureScreenshotFormatPng).Do(ctx)
			return err
		}))
		cancelShot()
		if errors.Is(err, context.DeadlineExceeded) {
			// A picture of a page that should have one at once: the tab is stuck. The device
			// connects again, and gets a new one.
			slog.Warn("a parked dashboard did not answer; closing it", "name", h.Name)
			w.markStuck()
			return
		}
		if err == nil {
			if img, err := png.Decode(bytes.NewReader(shot)); err == nil {
				_ = d.send(d.changes(img), out)
			}
		}
	}
	// PNG from Chrome rather than JPEG: lossless, so two frames of an unchanged page are the same
	// bytes and what changed can be found exactly. The JPEG is made here, of the changed part only.
	if err := chromedp.Run(tab, page.StartScreencast().WithFormat(page.ScreencastFormatPng).
		WithMaxWidth(int64(h.W)).WithMaxHeight(int64(h.H))); err != nil {
		out.problem("The dashboard would not stream: " + err.Error())
		return
	}

	go func() {
		<-sctx.Done()
		c.Close()
	}()
	// A field getting or losing focus is told to the device by one goroutine, as the tab's listener must
	// not wait on the network: only the latest word, and at most fieldEvery apart. Any script on the
	// page can call the binding, and one calling it in a loop must not keep the device redrawing, nor
	// have the last word - the field let go of - dropped behind the rest.
	var fieldMu sync.Mutex
	var latest *field
	poked := make(chan struct{}, 1)
	w.watchField(func(f field) {
		fieldMu.Lock()
		latest = &f
		fieldMu.Unlock()
		select {
		case poked <- struct{}{}:
		default:
		}
	})
	go func() {
		for {
			select {
			case <-sctx.Done():
				return
			case <-poked:
			}
			fieldMu.Lock()
			f := latest
			latest = nil
			fieldMu.Unlock()
			if f == nil {
				continue
			}
			b, _ := json.Marshal(f)
			if out.send(kindKeyboard, b) != nil {
				cancel()
				return
			}
			select {
			case <-sctx.Done():
				return
			case <-time.After(fieldEvery):
			}
		}
	}()
	if web.name != "" {
		go keepOnPage(sctx, tab, web, h.Name)
	} else {
		go keepOnDashboards(sctx, tab, b.cfg.ha+h.Path, g, h.Name)
	}
	late := 0
	for lines.Scan() {
		var t touchMsg
		if json.Unmarshal(lines.Bytes(), &t) != nil {
			continue
		}
		// A tab that does not take touches is stuck, and every touch after one would wait behind it,
		// unread (#112): the session ends, and the device connects again to a new tab. Two late in a
		// row, not one: a Pi loading another screen's heavy dashboard can keep Chrome busy past
		// tabAnswer once, and closing this tab for it would only load it again.
		ctx, cancelTouch := context.WithTimeout(tab, tabAnswer)
		err := chromedp.Run(ctx, chromedp.ActionFunc(func(ctx context.Context) error { return touch(ctx, t) }))
		cancelTouch()
		if errors.Is(err, context.DeadlineExceeded) {
			// The late touch is called off, so the page is not left with a finger held down when
			// it was a press, and that has the same time to be taken.
			ctx, cancelOff := context.WithTimeout(tab, tabAnswer)
			err := chromedp.Run(ctx, input.DispatchTouchEvent(input.TouchCancel, []*input.TouchPoint{}))
			cancelOff()
			if late++; late >= 2 || errors.Is(err, context.DeadlineExceeded) {
				slog.Warn("touches were not taken; closing the dashboard", "name", h.Name)
				w.markStuck()
				return
			}
			slog.Warn("a touch was not taken in time", "name", h.Name)
			continue
		}
		late = 0
		if err != nil {
			slog.Warn("touch", "err", err)
		}
	}
}

// touch replays one of the device's touches on the page, or its typing in the field with focus.
func touch(ctx context.Context, t touchMsg) error {
	at := []*input.TouchPoint{{X: float64(t.X), Y: float64(t.Y)}}
	switch t.T {
	case "tap":
		if err := input.DispatchTouchEvent(input.TouchStart, at).Do(ctx); err != nil {
			return err
		}
		return input.DispatchTouchEvent(input.TouchEnd, []*input.TouchPoint{}).Do(ctx)
	case "down":
		return input.DispatchTouchEvent(input.TouchStart, at).Do(ctx)
	case "move":
		return input.DispatchTouchEvent(input.TouchMove, at).Do(ctx)
	case "up":
		return input.DispatchTouchEvent(input.TouchEnd, []*input.TouchPoint{}).Do(ctx)
	case "text":
		return typeText(ctx, t.S)
	case "key":
		return pressKey(ctx, t.K)
	}
	return nil
}

// sender writes messages to one device; frames arrive from several goroutines.
type sender struct {
	mu sync.Mutex
	c  net.Conn
}

func (s *sender) send(kind byte, payload ...[]byte) error {
	n := 1
	for _, p := range payload {
		n += len(p)
	}
	msg := make([]byte, 4, 4+n)
	binary.BigEndian.PutUint32(msg, uint32(n))
	msg = append(msg, kind)
	for _, p := range payload {
		msg = append(msg, p...)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = s.c.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_, err := s.c.Write(msg)
	return err
}

func (s *sender) problem(text string) { _ = s.send(kindProblem, []byte(text)) }

func (s *sender) picture(at image.Point, img image.Image) error {
	return s.jpeg(kindPicture, at, img)
}

// half sends img at half its size, to be drawn doubled.
func (s *sender) half(at image.Point, img image.Image) error {
	return s.jpeg(kindHalf, at, shrink(img))
}

func (s *sender) jpeg(kind byte, at image.Point, img image.Image) error {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		return err
	}
	var pos [4]byte
	binary.BigEndian.PutUint16(pos[0:], uint16(at.X))
	binary.BigEndian.PutUint16(pos[2:], uint16(at.Y))
	return s.send(kind, pos[:], buf.Bytes())
}

// shrink is img at half size, each pixel the average of the four it stands for.
func shrink(img image.Image) *image.RGBA {
	b := img.Bounds()
	src := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(src, src.Rect, img, b.Min, draw.Src)
	w, h := b.Dx()/2, b.Dy()/2
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i, j := src.PixOffset(2*x, 2*y), src.PixOffset(2*x, 2*y+1)
			o := out.PixOffset(x, y)
			for c := 0; c < 4; c++ {
				sum := int(src.Pix[i+c]) + int(src.Pix[i+4+c]) + int(src.Pix[j+c]) + int(src.Pix[j+4+c])
				out.Pix[o+c] = uint8((sum + 2) / 4)
			}
		}
	}
	return out
}

// differ remembers the last frame and says what in the next one is different.
type differ struct {
	mu   sync.Mutex
	last *image.RGBA

	// lastRaw is the last frame as Chrome sent it, and still how many frames in a row have changed
	// nothing on the screen.
	lastRaw []byte
	still   int

	// blurred is what went at half size and is still owed at full size, and sharpen the timer that
	// will send it once the screen settles.
	blurred []image.Rectangle
	sharpen *time.Timer
}

// Pacing: after a frame that changed something, the next is asked for almost at once, so a page
// that moves - scrolling, a card opening - moves smoothly. After each frame that changed nothing the
// wait doubles, up to idlePace: a page that only thinks it is changing (a chart redrawing itself,
// an animation off the screen) costs next to nothing, and a real change still shows within a second.
const (
	busyPace = 40 * time.Millisecond
	idlePace = time.Second
)

// pace is how long to wait before asking for the next frame.
func (d *differ) pace(changed bool) time.Duration {
	d.mu.Lock()
	defer d.mu.Unlock()
	if changed {
		d.still = 0
		return busyPace
	}
	d.still = min(d.still+1, 16)
	return min(busyPace<<d.still, idlePace)
}

// same is whether a frame is the last one again, byte for byte, keeping it for the next if not.
func (d *differ) same(raw []byte) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if bytes.Equal(raw, d.lastRaw) {
		return true
	}
	d.lastRaw = raw
	return false
}

// send sends a frame's changes: at full size, or at half size while most of the screen is moving.
func (d *differ) send(patches []patch, out *sender) error {
	d.mu.Lock()
	full := d.last.Rect
	d.mu.Unlock()
	area := 0
	for _, p := range patches {
		area += p.img.Bounds().Dx() * p.img.Bounds().Dy()
	}
	moving := len(patches) > 0 && float64(area) > soft*float64(full.Dx()*full.Dy())
	for _, p := range patches {
		if !moving {
			if err := out.picture(p.at, p.img); err != nil {
				return err
			}
			continue
		}
		// Even edges, so the doubled picture lands on the pixels it came from.
		r := image.Rectangle{Min: p.at, Max: p.at.Add(p.img.Bounds().Size())}
		r = image.Rect(r.Min.X&^1, r.Min.Y&^1, min((r.Max.X+1)&^1, full.Max.X), min((r.Max.Y+1)&^1, full.Max.Y))
		d.mu.Lock()
		img := d.last.SubImage(r)
		d.blurred = merge(d.blurred, r)
		d.mu.Unlock()
		if err := out.half(r.Min, img); err != nil {
			return err
		}
	}
	if moving {
		d.mu.Lock()
		if d.sharpen != nil {
			d.sharpen.Stop()
		}
		d.sharpen = time.AfterFunc(settle, func() { d.sharpenNow(out) })
		d.mu.Unlock()
	}
	return nil
}

// sharpenNow sends at full size what went at half, now the screen has stopped moving.
func (d *differ) sharpenNow(out *sender) {
	d.mu.Lock()
	rects := d.blurred
	d.blurred = nil
	last := d.last
	d.mu.Unlock()
	for _, r := range rects {
		if out.picture(r.Min, last.SubImage(r)) != nil {
			return
		}
	}
}

type patch struct {
	at  image.Point
	img image.Image
}

// tile is the grain changes are found at: fine enough that a clock ticking is a small picture,
// coarse enough that comparing is cheap.
const tile = 16

// changes is the parts of img that differ from the last frame, as few rectangles as cover them:
// the whole frame the first time, and nothing when nothing changed. Changes far apart - the clock
// at the top, a sensor at the bottom - go as separate pictures rather than one that spans both.
func (d *differ) changes(img image.Image) []patch {
	b := img.Bounds()
	cur := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(cur, cur.Rect, img, b.Min, draw.Src)

	d.mu.Lock()
	defer d.mu.Unlock()
	prev := d.last
	d.last = cur
	if prev == nil || prev.Rect != cur.Rect {
		return []patch{{at: image.Point{}, img: cur}}
	}

	var rects []image.Rectangle
	for ty := 0; ty < cur.Rect.Dy(); ty += tile {
		for tx := 0; tx < cur.Rect.Dx(); tx += tile {
			r := image.Rect(tx, ty, min(tx+tile, cur.Rect.Dx()), min(ty+tile, cur.Rect.Dy()))
			if !same(prev, cur, r) {
				rects = merge(rects, r)
			}
		}
	}
	out := make([]patch, 0, len(rects))
	for _, r := range rects {
		out = append(out, patch{at: r.Min, img: cur.SubImage(r)})
	}
	return out
}

func same(a, b *image.RGBA, r image.Rectangle) bool {
	for y := r.Min.Y; y < r.Max.Y; y++ {
		i := a.PixOffset(r.Min.X, y)
		j := i + r.Dx()*4
		if !bytes.Equal(a.Pix[i:j], b.Pix[i:j]) {
			return false
		}
	}
	return true
}

// merge adds r to the rectangles, joining it to any it touches or comes near, so a changed region
// arrives as one picture and unrelated ones stay apart.
func merge(rects []image.Rectangle, r image.Rectangle) []image.Rectangle {
	for {
		joined := false
		for i, have := range rects {
			if have.Inset(-tile).Overlaps(r) {
				r = r.Union(have)
				rects = append(rects[:i], rects[i+1:]...)
				joined = true
				break
			}
		}
		if !joined {
			return append(rects, r)
		}
	}
}

// keepOnDashboards looks at where the page is every second, and takes it back to its dashboard if it
// has got anywhere else: the page's own guard (browser.go) stops the frontend going there, and this
// is for whatever gets past it.
func keepOnDashboards(ctx context.Context, tab context.Context, home string, g *guard, name string) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		var where struct {
			Origin string `json:"origin"`
			Path   string `json:"path"`
		}
		if err := chromedp.Run(tab, chromedp.Evaluate(`({origin: location.origin, path: location.pathname})`, &where)); err != nil {
			continue
		}
		if where.Origin == haOrigin(g.cfg.ha) {
			if ok, err := g.allows(ctx, where.Path); err != nil || ok {
				continue
			}
		}
		path := where.Origin + where.Path
		slog.Warn("the page left the dashboards; taking it back", "name", name, "was", path)
		_ = chromedp.Run(tab, chromedp.Navigate(home))
	}
}
