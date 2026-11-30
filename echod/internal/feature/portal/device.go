package portal

import (
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/buttons"
)

// The sign-in on a device with no screen, an Echo Dot (dot.go puts it on the speaker, the ring and the
// action button). It has nothing to show a password on, so it says everything instead, in clips recorded
// once (tools/make-dot-prompts.py), as Improv's setup prompts are: no Home Assistant is there to speak
// for it on a network that wants a sign-in.
//
// When a network wants one, the Dot says so once for each finding, and on one that can open the
// hotspot, how to start it: a hold of the action button, the button's second-assistant and setup-page
// hold, which neither has anything to do on such a network (no Home Assistant reaches it, and a setup
// page open to a hotel's network is nobody's wish), so the hold is the sign-in's while one is wanted.
// Only the button starts it: like the Show's screen press, nothing from Home Assistant, the setup page
// or the tailnet does. A notice that falls in quiet hours waits for them to end.
//
// Once the hotspot is up the Dot says its name and its password, the password one digit at a time in
// four groups of four, and the ring pulses. A press of the action button says them again (after it stops
// an alarm or a timer ringing, which comes first); a hold stops the hotspot. It says when the device is
// online, when the ten minutes are up, and when the hotspot stopped, unless that falls in quiet hours
// with nobody having pressed the button just before. While it is up, every press of the action button
// is the sign-in's: none starts a turn, opens the setup page, lets a browser in or starts the radio.
//
// The password is said and never logged. Only to the Dot's own speaker: while a Bluetooth speaker plays
// its sound (it may be in another room, and the speaker layer has no way to send one sound to the codec
// while the rest goes to the sink), the readout says to turn Bluetooth off instead, and one that comes
// on while the password is being said cuts it short (dot.go). While it is said the microphones hand on
// silence (privacy.Hush), so no wake word, kept clip, pre-roll, baby monitor or call hears it.

// The clips, by name (tools/make-dot-prompts.py has what each says), and the two pauses between them.
const (
	clipOffer    = "offer"    // the network wants a sign-in; hold the button to sign in with a phone
	clipNotice   = "notice"   // the network wants a sign-in, which this device cannot open a hotspot for
	clipStarted  = "started"  // a network for the phone is up: join it, and sign in on the page
	clipName     = "name"     // "The network is T, E, C, H, O, five"
	clipDash     = "dash"     // the name's dash
	clipPassword = "password" // "The password is"
	clipAgain    = "again"    // press to hear it again, hold to stop
	clipOnline   = "online"   // signed in, online, the hotspot off
	clipTime     = "time"     // the ten minutes are up; hold to start again
	clipStopped  = "stopped"  // the hotspot is off
	clipFailed   = "failed"   // it could not start
	// clipBluetooth is said in the password's place while a Bluetooth speaker plays the Dot's sound,
	// which may be in another room: "Turn off Bluetooth to hear the password."
	clipBluetooth = "bluetooth"

	pauseShort = "," // between two digits, letters or words
	pauseLong  = "." // between groups, and between sentences
)

// charClip is the clip that says one character of a name or a password: a digit, or a letter a to f
// (the name's end is four hex digits of the Wi-Fi address). Empty for any other.
func charClip(r rune) string {
	switch {
	case r >= '0' && r <= '9', r >= 'a' && r <= 'f':
		return "c" + string(r)
	case r >= 'A' && r <= 'F':
		return "c" + string(r-'A'+'a')
	}
	return ""
}

// readout is what is said of a hotspot: its name, its password and how to hear them again; with the
// sentence that says one is up first when first is set, and the word to turn Bluetooth off in the
// password's place when withPassword is not.
func readout(name, password string, first, withPassword bool) []string {
	var out []string
	if first {
		out = append(out, clipStarted, pauseLong)
	}
	out = append(out, clipName)
	if _, end, ok := strings.Cut(name, "-"); ok {
		out = append(out, pauseShort, clipDash)
		for _, r := range end {
			if c := charClip(r); c != "" {
				out = append(out, pauseShort, c)
			}
		}
	}
	out = append(out, pauseLong)
	if !withPassword {
		return append(out, clipBluetooth, pauseLong, clipAgain)
	}
	out = append(out, clipPassword)
	for i, r := range password {
		switch {
		case i > 0 && i%4 == 0:
			out = append(out, pauseLong)
		default:
			out = append(out, pauseShort)
		}
		out = append(out, charClip(r))
	}
	return append(out, pauseLong, clipAgain)
}

const (
	// hushFor is how long a stop the person did not ask to hear of (a hold that went on to Bluetooth
	// pairing) is kept from being said.
	hushFor = 30 * time.Second
	// replyWithin is how soon after a press a stop is a reply to it, said even in quiet hours.
	replyWithin = 30 * time.Second
	// micsAfter is how long past the readout's end the microphones stay hushed: what was queued ahead
	// of it, and the room's echo.
	micsAfter = time.Second
	// saying is how long a readout is taken to run before it has been measured, so a second press made
	// while the first is being worked out does not start another.
	saying = time.Minute
)

// aloud is the sign-in on a device with no screen.
type aloud struct {
	p *Portal
	// say plays clips back to back and says how long they take; tone answers a hold at once, on for a
	// start and off for a stop; ring is the ring's pulse while a hotspot is up; quiet is the quiet hours.
	say   func(clips []string) time.Duration
	tone  func(on bool)
	ring  func(on bool)
	quiet func() bool
	now   func() time.Time
	// sinking is whether a Bluetooth speaker plays the device's sound now; guardSink watches for one
	// coming on in the d a password is being said, and cuts it short.
	sinking   func() bool
	guardSink func(d time.Duration)
	// hush cuts the microphones until release (privacy.Hush); after runs f in d (time.AfterFunc).
	hush  func() (release func())
	after func(d time.Duration, f func())
	// stopRing stops an alarm or a timer ringing, and says whether one was.
	stopRing func() bool
	// async runs what a press asks for off the buttons' reader, which must never wait on the portal.
	async func(f func())

	mu        sync.Mutex
	episode   uint64    // the finding last told of
	readFor   time.Time // the hotspot last read out, by its end
	busyTill  time.Time // when what is being said ends
	held      bool      // the hold now down started the hotspot
	hushTill  time.Time // a cancel before then is not said
	lastPress time.Time // the last press the sign-in took
	ringOn    bool
}

// spoken is the device's aloud, on a device that has one (dot.go).
var spoken atomic.Pointer[aloud]

// takesButton is whether the sign-in takes this event of the buttons, so nothing else acts on it: the
// voice assistant, the setup page, the radio (buttons.Claim). Always false on a device with a screen.
func takesButton(e buttons.Event) bool {
	a := spoken.Load()
	return a != nil && a.owns(e)
}

// owns is whether e is the sign-in's. It answers the same before and after button has acted on e (the
// listeners run in no set order): a hold that starts the hotspot finds it armed, and after, starting; a
// hold that stops it finds it up, and after, armed again. It reads only what the portal published, so it
// never waits.
func (a *aloud) owns(e buttons.Event) bool {
	if e.Name != buttons.Action {
		return false
	}
	armed, up := a.p.armed()
	switch e.Kind {
	case buttons.Hold:
		return armed || up
	case buttons.Tap, buttons.DoubleTap, buttons.TripleTap:
		return up
	}
	return false
}

// button is the action button, on the buttons' reader: it decides at once and leaves the work to async.
func (a *aloud) button(e buttons.Event) {
	if e.Name != buttons.Action {
		return
	}
	now := a.now()
	a.mu.Lock()
	held := a.held
	a.held = false // the hold that started a hotspot is over by any later event of the button
	if e.Kind == buttons.LongHold && held {
		// Held on past the hold, to Bluetooth pairing: the hotspot that hold started is not what was
		// wanted, and its stop is not said over the pairing's tone.
		a.hushTill = now.Add(hushFor)
	}
	a.mu.Unlock()
	if e.Kind == buttons.LongHold {
		if held {
			a.async(a.p.Cancel)
		}
		return
	}
	if !a.owns(e) {
		return
	}
	a.mu.Lock()
	a.lastPress = now
	a.mu.Unlock()
	armed, up := a.p.armed()
	switch {
	case e.Kind == buttons.Hold && up:
		a.tone(false)
		a.async(a.p.Cancel)
	case e.Kind == buttons.Hold && armed:
		a.mu.Lock()
		a.held = true
		a.mu.Unlock()
		a.tone(true)
		a.async(func() {
			if !a.p.StartFromButton() {
				a.mu.Lock()
				a.held = false
				a.mu.Unlock()
			}
		})
	case e.Kind == buttons.Tap:
		a.async(a.tapped)
	}
}

// tapped is a press while a hotspot is up: an alarm or a timer ringing is stopped first, as a press
// stops one anywhere else; otherwise the name and the password are said again, unless they are being
// said now.
func (a *aloud) tapped() {
	if a.stopRing() {
		return
	}
	h := a.p.State().Hotspot
	if h.Phase != Running {
		return
	}
	a.mu.Lock()
	if a.now().Before(a.busyTill) {
		a.mu.Unlock()
		return // still saying it
	}
	a.busyTill = a.now().Add(saying)
	a.mu.Unlock()
	a.read(h, false)
}

// read says a hotspot's name and password, the password only to the device's own speaker and with the
// microphones hushed for as long as it is said.
func (a *aloud) read(h Hotspot, first bool) {
	with := !a.sinking()
	var release func()
	if with {
		release = a.hush()
	}
	d := a.say(readout(h.Name, h.Password, first, with))
	a.mu.Lock()
	a.busyTill = a.now().Add(d)
	a.mu.Unlock()
	if with {
		a.guardSink(d)
		a.after(d+micsAfter, release)
	}
}

// changed is a look at the state: the notice for a new finding, the readout for a hotspot just up, and
// the ring.
func (a *aloud) changed() {
	st := a.p.State()
	a.mu.Lock()
	up := st.Hotspot.Phase == Starting || st.Hotspot.Phase == Running
	ring := up != a.ringOn
	a.ringOn = up
	notice := ""
	if st.Detected && st.Episode != a.episode && st.Hotspot.Phase == Off && !a.quiet() {
		// Once for each finding, said by the device of itself: not in quiet hours, after them.
		a.episode = st.Episode
		notice = clipNotice
		if st.Capable {
			notice = clipOffer
		}
	}
	readNow := st.Hotspot.Phase == Running && !st.Hotspot.Until.Equal(a.readFor)
	if readNow {
		// The person who held the button for it is waiting for this: not held back by quiet hours.
		a.readFor = st.Hotspot.Until
		a.episode = st.Episode
		a.busyTill = a.now().Add(saying)
	}
	a.mu.Unlock()
	if ring {
		a.ring(up)
	}
	if notice != "" {
		d := a.say([]string{notice})
		a.mu.Lock()
		a.busyTill = a.now().Add(d)
		a.mu.Unlock()
	}
	if readNow {
		a.read(st.Hotspot, true)
	}
}

// stopped says why a hotspot ended: in quiet hours only as the reply to a press just made.
func (a *aloud) stopped(why Stop) {
	now := a.now()
	a.mu.Lock()
	hushed := now.Before(a.hushTill)
	// Whatever ends the hotspot a hold gone on to pairing took back, the hush ends with it: a cancel or
	// a start that failed is not said, and a later stop is.
	a.hushTill = time.Time{}
	replied := now.Sub(a.lastPress) < replyWithin
	a.mu.Unlock()
	if hushed && (why == StopCanceled || why == StopFailed) {
		return
	}
	if !replied && a.quiet() {
		return
	}
	clip := clipStopped
	switch why {
	case StopOnline:
		clip = clipOnline
	case StopTime:
		clip = clipTime
	case StopFailed:
		clip = clipFailed
	}
	d := a.say([]string{clip})
	a.mu.Lock()
	a.busyTill = now.Add(d)
	a.mu.Unlock()
}

// armed is whether a hold of the button would start a hotspot now (a sign-in wanted, the device able,
// none up), and up whether one is starting or running. It takes no lock: a press reads what the portal
// last published (publishLocked), so the button's reader never waits on a look at the tools or the radio.
func (p *Portal) armed() (armed, up bool) { return p.armedNow.Load(), p.upNow.Load() }
