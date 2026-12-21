// Package setup is the device's own setup page: the few settings that are miserable to type on a
// five-inch screen, and the only way to configure a device that has no screen at all.
//
// It is off until somebody asks for it — from the device's settings screen, from Home Assistant, or
// on a Dot by holding the action button — and it turns itself off again seven minutes after the last
// request, or an hour after it was opened, whichever comes first. While it is off the path is not
// served and, with nothing else switched on, the port is not listening.
//
// Getting in is a press on the device rather than a password: a browser that asks is told to press
// the action button, the device says so too, and the press authorizes that one browser. It proves
// somebody is standing at the device, it cannot be read off a photograph, and it works on a Dot,
// which has no screen to show a code on. See docs/setup-page-design.md.
package setup

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"log/slog"
	"sync"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/feature/houseword"
	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
	"github.com/HuskerMinion/techo5/echod/internal/feature/web"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/buttons"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hook"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wifi"
)

func init() {
	component.Register(component.Network, Get(), component.Order(72))
}

const (
	// idle closes the page when nothing has been asked of it for this long; life is the longest it
	// stays open however busy it is.
	idle = 7 * time.Minute
	life = time.Hour

	// pressWait is how long a browser waiting to be let in has to be answered by a press on the
	// device, and holdOpen is how long the action button must be held to open the page on a device
	// with no screen to ask from. Three minutes, not one: an owner with a device rooms away, walking
	// slowly, did not reach it in time (#1059). The answer still has to come from the device itself or
	// from Home Assistant, so a longer wait lets nobody else in.
	pressWait = 3 * time.Minute
	holdOpen  = buttons.LongPress

	// pressGrace is how long after the page has taken a press it still says the press was its own.
	// The button's listeners run in no fixed order, so whoever asks whether a press belonged to the
	// page may well be asking after the page has already answered it and stopped waiting. Every
	// listener sees the same press in the same instant, so this only has to outlast that instant, and
	// has to be far short of anybody's next press.
	pressGrace = 50 * time.Millisecond

	// sessions is how many browsers may be let in at once. A setup page is used by one person at a
	// device; this is a bound, not a feature.
	sessions = 4

	// tries is how many times a browser may ask and not be answered by a press before asking is
	// refused for coolOff. Somebody at the device presses within pressWait; anything else is either
	// a mistake or a machine, and both can wait.
	tries   = 5
	coolOff = 10 * time.Minute
)

type Feature struct {
	sw *esphome.Switch

	mu sync.Mutex
	// openUntil is when the page closes for want of use, and openedAt when it was switched on, for
	// the hour it may stay open at the very most.
	openUntil time.Time
	openedAt  time.Time

	// heldOpen is whether the press being made right now is what opened the page, so that a press that
	// goes on to mean something else can take it back down (button).
	heldOpen bool

	// waiting is the browser asking to be let in: its nonce, and when it gives up. Only one at a
	// time, so a press can never let in a browser the presser did not mean.
	waiting    string
	waitingEnd time.Time

	// took is when a press was last taken by the page, so that the rest of the button's listeners can
	// be told the press was not theirs even though the waiting is already over by the time they ask.
	took time.Time

	// live are the sessions let in, by their cookie, each with when it was last used.
	live map[string]time.Time

	// unanswered counts the askings that no press answered, and shutUntil is when asking is allowed
	// again once there have been too many.
	unanswered int
	shutUntil  time.Time

	// Changed fires when the page opens or closes, or when a browser starts or stops waiting, so the
	// screen can say what is going on.
	Changed hook.Hook[struct{}]

	// remote is Remote setup (remote.go).
	remote remoteSetup

	// tailnetOnly is "Setup page over the tailnet only" (tailnetonly.go).
	tailnetOnly *esphome.Switch
	// replyPlayer is "Replies play on", the page's Replies play on as a Home Assistant entity (replyplayer.go).
	replyPlayer *esphome.Text
	// https is the setup page over HTTPS (webtls.go).
	https httpsEntities

	// rejected are the forms the device refused, by session, for the page they come back to (stash.go).
	rejected rejectedForms

	// vwOpen counts active vendor-wake WebSocket handlers ahead of upgrade so concurrent requests
	// cannot stack up before upload's job lock; vwCancels tracks each live upload by session token
	// so signing out or closing the page ends it right away.
	vwOpen    int
	vwNextID  uint64
	vwCancels map[string]map[uint64]context.CancelFunc
}

var (
	once   sync.Once
	shared *Feature
)

func Get() *Feature {
	once.Do(func() {
		shared = build()
		buttons.Get().Events.Listen(shared.button)
		// The press that lets a browser in is not also a question for the assistant. A screen consumes
		// it in the "let it in?" card it is a tap on; a device with no screen has only the button, so the
		// conversation has to be told that this press is already spoken for.
		voice.OwnsPress(shared.TookPress)
		web.Handle("/setup", "Setup", shared.On, shared.serve)
		web.Handle("/setup/", "", shared.On, shared.serve)
		// A page that closed itself under a browser says so to that browser (locked.go).
		web.Closed("/setup", shared.closedPage)
		web.Closed("/setup/", shared.closedPage)
		// The press is the whole port's authorization, not only this page's: a screenshot is one
		// thing to let the network have and driving the screen from it is another.
		web.Guard(shared.letInRequest)
		shared.wireRemote()
		shared.wireHTTPS()
	})
	return shared
}

// build is the feature on its own, without the hardware and the web port wired to it, so a test can
// have one.
func build() *Feature {
	f := &Feature{live: map[string]time.Time{}}
	f.sw = &esphome.Switch{
		Base: esphome.Base{
			ObjectID: "setup_page",
			Name:     "Setup page",
			Icon:     "mdi:tools",
			Category: esphome.CategoryConfig,
		},
		OnCommand: func(on bool) {
			if on {
				f.Open()
				return
			}
			f.Close()
		},
	}
	f.buildRemote()
	f.buildTailnetOnly()
	f.buildHTTPS()
	f.buildReplyPlayer()
	return f
}

func (f *Feature) Name() string { return "setup page" }

func (f *Feature) Entities() []esphome.Entity {
	// Let in from Home Assistant and Setup page asking work in the device's own home on every device;
	// Remote setup is the tailnet's, and a device with no Tailscale has nothing to offer it over.
	if !hasTailnet() {
		return []esphome.Entity{f.sw, f.remote.btn, f.remote.asking, f.https.sw, f.https.state, f.replyPlayer}
	}
	return []esphome.Entity{f.sw, f.remote.sw, f.tailnetOnly, f.remote.btn, f.remote.asking, f.https.sw, f.https.state, f.replyPlayer}
}

// On is whether the page is being served at all.
func (f *Feature) On() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.on(time.Now())
}

func (f *Feature) on(now time.Time) bool {
	return now.Before(f.openUntil) && now.Before(f.openedAt.Add(life))
}

// Open puts the page up. Asking again while it is up puts the idle time back to the start, so a
// switch flicked twice does not shorten it.
func (f *Feature) Open() {
	now := time.Now()
	f.mu.Lock()
	fresh := !f.on(now)
	var cancels []context.CancelFunc
	if fresh {
		f.openedAt = now
		// A page that ran out on its own is closed by Run's next look, up to a tick later: opened again
		// before then, it is still a new page, and the browsers let into the old one are not in this one.
		clear(f.live)
		cancels = f.cancelAllVendorWakeLocked()
		f.waiting, f.waitingEnd = "", time.Time{}
		slog.Info("setup page open", "idle", idle, "at most", life)
	}
	f.openUntil = now.Add(idle)
	f.mu.Unlock()
	callCancels(cancels)
	if fresh {
		// A page opened anew is this house's, whatever it was the last time it was up (remote.go), and
		// nothing the last one asked for is kept for it.
		f.remoteOff()
		discardTakes("the setup page closed")
	}

	f.sw.Set(true)
	web.Wake()
	f.Changed.Emit(struct{}{})
}

// Close takes it down and forgets every session with it.
func (f *Feature) Close() {
	f.mu.Lock()
	was := f.on(time.Now())
	f.openUntil, f.openedAt = time.Time{}, time.Time{}
	f.waiting, f.waitingEnd = "", time.Time{}
	f.heldOpen = false
	clear(f.live)
	cancels := f.cancelAllVendorWakeLocked()
	f.mu.Unlock()
	callCancels(cancels)
	f.rejected.drop("") // what was typed belongs to the sessions, and goes with them
	alsoOnSaid.drop("")

	if was {
		slog.Info("setup page closed")
	}
	// Takes of a word belong to the page that asked for them, and nothing outlives it.
	discardTakes("the setup page closed")
	f.remoteOff()
	f.showAsking()
	f.sw.Set(false)
	web.Wake()
	f.Changed.Emit(struct{}{})
}

// leave ends one browser's session, at its own asking (done.go). The page stays up for anybody else who
// was let in, and closes by itself as ever.
func (f *Feature) leave(token string) {
	f.mu.Lock()
	delete(f.live, token)
	delete(f.remote.sessions, token)
	cancels := f.cancelVendorWakeTokenLocked(token)
	f.mu.Unlock()
	callCancels(cancels)
	f.rejected.drop(token)
	alsoOnSaid.drop(token)
}

// used puts the idle time back to the start: typing on the page keeps it open.
func (f *Feature) used() {
	now := time.Now()
	f.mu.Lock()
	if f.on(now) {
		f.openUntil = now.Add(idle)
		// Somebody is on the page, so the press that opened it meant this after all.
		f.heldOpen = false
	}
	f.mu.Unlock()
}

// Waiting is whether a browser is asking to be let in, for the screen to say so and for the light
// ring to pulse on a device with no screen.
func (f *Feature) Waiting() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.waiting != "" && time.Now().Before(f.waitingEnd)
}

// TookPress reports whether the press being handled now belongs to the setup page rather than to
// whatever the action button usually does. Everything else listening to that button asks this before
// acting: a press made to let a browser in is not also a question for the assistant, and on a device
// with no screen there is nothing else to tell the button so.
//
// It is true while a browser is waiting and for pressGrace after the press was taken, because the
// listeners run in no fixed order and this may be asked either side of the page answering. A recording
// of takes asked for on the page waits for a press the same way, and says the same (feature/takes).
func (f *Feature) TookPress() bool {
	if takesTookPress() || firstRunTakesPress() || houseword.Get().TookPress() {
		return true
	}
	now := time.Now()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.waiting != "" && now.Before(f.waitingEnd) {
		return true
	}
	return !f.took.IsZero() && now.Sub(f.took) < pressGrace
}

// button is the action button: a hold opens the page on a device that has no other way to ask, and a
// tap answers a browser that is waiting to be let in, or else starts the takes the page asked for.
//
// A longer hold on the Dot is Bluetooth pairing, and every one of those passes through this hold on
// its way there. Opening the page for somebody who was reaching for pairing puts a device on the
// network that nobody asked to put there, so the page is taken down again when the same press turns
// out to have been the longer one. Only a press that opened it is undone: a page already up, or one
// opened any other way, is left alone.
//
// None of it while the press is taken by something else for the while (buttons.Claim): on a Dot on a
// network that wants a sign-in, the hold and the taps are the sign-in's, and a tap that let a browser
// in, or a hold that opened the page to a hotel's network, would be a press meant for something else.
func (f *Feature) button(e buttons.Event) {
	if e.Name == buttons.SetupHold {
		// A device with no action button (the Echo Pop) holds both volume keys for it: the action
		// button's hold while the page is closed, and its tap, which lets a browser in, once it is open.
		kind := buttons.Hold
		if f.On() {
			kind = buttons.Tap
		}
		e = buttons.Event{Name: buttons.Action, Kind: kind}
	}
	if e.Name != buttons.Action || buttons.Claimed(e) {
		return
	}
	switch e.Kind {
	case buttons.Hold:
		if !f.On() {
			slog.Info("setup page opened by holding the action button")
			f.Open()
			f.mu.Lock()
			f.heldOpen = true
			f.mu.Unlock()
		}
	case buttons.LongHold:
		f.mu.Lock()
		held := f.heldOpen
		f.heldOpen = false
		f.mu.Unlock()
		if held {
			slog.Info("setup page closed again: the press went on to be something else")
			f.Close()
		}
	case buttons.Tap:
		if f.press() {
			return
		}
		// An offer of the house word waiting for an answer here: the press allows it, behind a browser
		// waiting to be let in, as the screen's page is (feature/houseword).
		if houseword.Get().Press() {
			return
		}
		if firstRunTakesPress() {
			// First run still to do, with nothing connected: the press is first run's, as the ring's
			// orange says (led.Splash), and nothing that would answer it otherwise does (TookPress). It
			// opens the page the way a hold does, once the device is on a network: before that the page
			// cannot be reached, and the press is Improv's, which hears every press itself while it is
			// offering (feature/improv), to let the phone in.
			if !f.On() {
				go f.openWhenOnline()
			}
			return
		}
		takesPressed()
	}
}

// press lets in the browser that is waiting, if one is. It answers whoever was already asking rather
// than the next to ask: a press cannot be saved up.
func (f *Feature) press() bool { return f.pressFor("") }

// pressFor is press for the browser asking (Asking) when the press began, or for whoever is asking
// for "": a press that took a while, a PIN typed first, lets in only the browser it was made for.
func (f *Feature) pressFor(asking string) bool {
	ok := f.admit(asking, "a press on the device")
	f.showAsking()
	return ok
}

// admit lets in the browser asking, as pressFor says, and by says who did it, for the log.
func (f *Feature) admit(asking, by string) bool {
	now := time.Now()
	var evictedCancels []context.CancelFunc
	f.mu.Lock()
	if !f.on(now) || f.waiting == "" || now.After(f.waitingEnd) || (asking != "" && f.waiting != asking) {
		f.mu.Unlock()
		return false
	}
	if by == byHA && f.remote.away && f.waiting == f.remote.token && !f.remote.on.Load() && !web.TailnetOnlyActive() {
		f.mu.Unlock()
		return false // a browser from away, and Remote setup went off on the way here (remote.go)
	}
	if len(f.live) >= sessions {
		// Forget the oldest rather than refuse: the newest press is the one somebody just made.
		oldest, at := "", time.Time{}
		for k, t := range f.live {
			if at.IsZero() || t.Before(at) {
				oldest, at = k, t
			}
		}
		delete(f.live, oldest)
		evictedCancels = f.cancelVendorWakeTokenLocked(oldest)
		f.rejected.drop(oldest) // and what it typed
		alsoOnSaid.drop(oldest)
	}
	f.live[f.waiting] = now
	f.keepRemote(f.waiting)
	f.waiting, f.waitingEnd = "", time.Time{}
	f.took = now
	f.unanswered = 0 // a press clears the run
	slog.Info("setup page: a browser was let in", "by", by)
	f.mu.Unlock()
	callCancels(evictedCancels)
	return true
}

// Answer is the press on a device whose press is a tap: yes lets the browser in, no sends it away
// at once rather than leaving it to time out. Refusing counts like any unanswered asking, so a
// browser that keeps asking and keeps being refused runs into the same cool-off.
func (f *Feature) Answer(allow bool) bool {
	if allow {
		return f.press()
	}
	return f.refuse()
}

// Asking names the browser asking to be let in now, or "" when none is: to answer it later with
// AllowAsking.
func (f *Feature) Asking() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.waiting == "" || time.Now().After(f.waitingEnd) {
		return ""
	}
	return f.waiting
}

// asking is whether this cookie is the browser the device is asking about now.
func (f *Feature) asking(token string) bool {
	return token != "" && sameToken(token, f.Asking())
}

// AllowAsking lets in the browser Asking named, if it is still the one asking.
func (f *Feature) AllowAsking(asking string) bool {
	if asking == "" {
		return false
	}
	return f.pressFor(asking)
}

func (f *Feature) refuse() bool {
	f.mu.Lock()
	had := f.waiting != ""
	f.waiting, f.waitingEnd = "", time.Time{}
	f.mu.Unlock()
	f.showAsking()
	if had {
		slog.Info("setup page: a browser was refused at the device")
		f.Changed.Emit(struct{}{})
	}
	return had
}

// await starts a browser waiting to be let in and hands back the cookie it will hold if the press
// comes. Only one browser waits at a time: a second is refused, so that whoever presses knows which
// browser they are letting in. Asking over and over without a press stops being allowed for a while.
func (f *Feature) await() (token string, ok bool) { return f.awaitFrom("", false) }

// awaitFrom is await for a browser asking from an address, and away whether over the tailnet: noted
// with the asking itself, for Home Assistant's let in (remote.go).
func (f *Feature) awaitFrom(from string, away bool) (token string, ok bool) {
	now := time.Now()
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.on(now) || now.Before(f.shutUntil) {
		return "", false
	}
	if f.waiting != "" && now.Before(f.waitingEnd) {
		return "", false
	}
	// Every asking counts until a press clears the run, so a browser cannot sit there asking.
	f.unanswered++
	if f.unanswered >= tries {
		f.shutUntil = now.Add(coolOff)
		f.waiting, f.waitingEnd = "", time.Time{}
		slog.Warn("setup page: too many askings with no press; not asking again for a while",
			"tries", f.unanswered, "for", coolOff)
		return "", false
	}
	f.waiting, f.waitingEnd = newToken(), now.Add(pressWait)
	f.remote.token, f.remote.from, f.remote.away = f.waiting, from, away
	return f.waiting, true
}

// ShutOut is whether asking is refused for the moment, for the page to say why.
func (f *Feature) ShutOut() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return time.Now().Before(f.shutUntil)
}

// letIn is whether this cookie is a session that has been let in, and keeps it alive.
func (f *Feature) letIn(token string) bool {
	if token == "" {
		return false
	}
	now := time.Now()
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.on(now) {
		return false
	}
	if _, ok := f.live[token]; !ok {
		return false
	}
	f.live[token] = now
	return true
}

func newToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// online is whether the device has an address to be reached at (a variable for the tests).
var online = func() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return wifi.Current(ctx).Address != ""
}

// openWhenOnline opens the page for a press during first run if the device is on a network. Off the
// button's goroutine: reading the address asks the supplicant.
func (f *Feature) openWhenOnline() {
	if !online() {
		slog.Info("a press during first run, with no network: left to Improv")
		return
	}
	slog.Info("setup page opened by a press during first run")
	f.Open()
}
