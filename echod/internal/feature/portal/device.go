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
// four groups of four, and the ring pulses. A press of the action button says them again; a hold stops
// the hotspot. It says when the device is online, when the ten minutes are up, and when the hotspot
// stopped. While it is up, every press of the action button is the sign-in's: none starts a turn, opens
// the setup page, lets a browser in or starts the radio. The password is said and never logged.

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
// sentence that says one is up first when first is set.
func readout(name, password string, first bool) []string {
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
	out = append(out, pauseLong, clipPassword)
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

// hushFor is how long a stop the person did not ask to hear of (a hold that went on to Bluetooth
// pairing) is kept from being said.
const hushFor = 30 * time.Second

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

	mu       sync.Mutex
	episode  uint64    // the finding last told of
	readFor  time.Time // the hotspot last read out, by its end
	busyTill time.Time // when what is being said ends
	held     bool      // the hold now down started the hotspot
	hushTill time.Time // a cancel before then is not said
	ringOn   bool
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
// hold that stops it finds it up, and after, armed again.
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

// button is the action button.
func (a *aloud) button(e buttons.Event) {
	if e.Name != buttons.Action {
		return
	}
	a.mu.Lock()
	held := a.held
	if e.Kind != buttons.LongHold {
		a.held = false
	}
	a.mu.Unlock()
	if e.Kind == buttons.LongHold {
		// Held on past the hold, to Bluetooth pairing: the hotspot that hold started is not what was wanted,
		// and its stop is not said over the pairing's tone.
		if held {
			a.mu.Lock()
			a.held = false
			a.hushTill = a.now().Add(hushFor)
			a.mu.Unlock()
			a.p.Cancel()
		}
		return
	}
	if !a.owns(e) {
		return
	}
	armed, up := a.p.armed()
	switch {
	case e.Kind == buttons.Hold && up:
		a.tone(false)
		a.p.Cancel()
	case e.Kind == buttons.Hold && armed:
		if a.p.StartFromButton() {
			a.mu.Lock()
			a.held = true
			a.mu.Unlock()
			a.tone(true)
		}
	case e.Kind == buttons.Tap:
		h := a.p.State().Hotspot
		if h.Phase != Running {
			return
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.now().Before(a.busyTill) {
			return // still saying it
		}
		a.sayLocked(readout(h.Name, h.Password, false))
	}
}

// changed is a look at the state: the notice for a new finding, the readout for a hotspot just up, and
// the ring.
func (a *aloud) changed() {
	st := a.p.State()
	a.mu.Lock()
	defer a.mu.Unlock()
	up := st.Hotspot.Phase == Starting || st.Hotspot.Phase == Running
	if up != a.ringOn {
		a.ringOn = up
		a.ring(up)
	}
	if st.Detected && st.Episode != a.episode && st.Hotspot.Phase == Off && !a.quiet() {
		// Once for each finding, said by the device of itself: not in quiet hours, after them.
		a.episode = st.Episode
		if st.Capable {
			a.sayLocked([]string{clipOffer})
		} else {
			a.sayLocked([]string{clipNotice})
		}
	}
	if st.Hotspot.Phase == Running && !st.Hotspot.Until.Equal(a.readFor) {
		// The person who held the button for it is waiting for this: not held back by quiet hours.
		a.readFor = st.Hotspot.Until
		a.episode = st.Episode
		a.sayLocked(readout(st.Hotspot.Name, st.Hotspot.Password, true))
	}
}

// stopped says why a hotspot ended.
func (a *aloud) stopped(why Stop) {
	a.mu.Lock()
	defer a.mu.Unlock()
	clip := clipStopped
	switch why {
	case StopOnline:
		clip = clipOnline
	case StopTime:
		clip = clipTime
	case StopFailed:
		clip = clipFailed
	case StopCanceled:
		if a.now().Before(a.hushTill) {
			a.hushTill = time.Time{}
			return
		}
	}
	a.sayLocked([]string{clip})
}

func (a *aloud) sayLocked(clips []string) {
	d := a.say(clips)
	a.busyTill = a.now().Add(d)
}

// armed is whether a hold of the button would start a hotspot now (a sign-in wanted, the device able,
// none up), and up whether one is starting or running. It asks nothing of the device: whether it can is
// as the last State found it (the notice that offered the hold came from one), so a press is never held
// up by a look at the tools or the radio.
func (p *Portal) armed() (armed, up bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	ph := p.st.Hotspot.Phase
	up = ph == Starting || ph == Running || p.sess != nil
	armed = !up && p.st.Detected && ph == Off && !p.failed && p.capable
	return armed, up
}
