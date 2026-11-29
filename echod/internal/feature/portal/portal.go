// Package portal is signing in to a network that wants it done on a web page: a hotel's, a campus's,
// some guest networks. The device has no browser, so it joins such a network and gets nowhere.
//
// It finds them first. After each join, and every so often after, it asks checkURL for its 204; any
// other answer is a network that wants a sign-in, and the screen says so (feature/display). The look is
// made again later while the device is online, so a sign-in that runs out (many hotels end one after a
// day) is found and said the same way.
//
// On a device that can, the screen then offers to sign in with a phone. A press there, and only there,
// opens a hotspot of the device's own for ten minutes at most: a WPA2 network named TECHO5- and four
// digits of its Wi-Fi address, with a new password each time, shown only on the screen with a QR code
// that joins it. The device routes the phone out through its own Wi-Fi link, as a travel router does,
// so the phone's browser gets the network's page; the network sees only the device, so the sign-in on
// the phone lets the device on. The device passes no page through and sees nothing typed. The hotspot
// stops when the device is online, after ten minutes, on Cancel, when the Wi-Fi link moves to another
// network, and when anything of it fails; a restart starts without it. Nothing of it is written to the
// flash, logged beyond its start and stop, or told to Home Assistant.
//
// Nothing on the device is reachable from the hotspot but DHCP and DNS, and the hotspot leads nowhere
// but out the Wi-Fi link: never into the tailnet (plan.firewall has the rules).
//
// Which devices: the hotspot is Amazon's ap0 beside wlan0, which a Show 5 1st gen has (and the Show 8
// 1st gen, on the same chip). It is offered wherever ap0 is there along with the tools, and taken back
// for the rest of the boot the first time it fails to come up, so a device whose ap0 does not work as an
// access point says what the network wants and how else to get on, without the button. The Dots, which
// have neither ap0 nor a screen, and the tablets, whose Wi-Fi is Android's, do without it entirely.
package portal

import (
	"context"
	"errors"
	"log/slog"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hook"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wifi"
)

func init() {
	if !here() {
		return
	}
	component.Register(component.Network, Get(), component.Order(97))
}

const (
	// tick is how often the loop looks, at the link and at a session.
	tick = 5 * time.Second
	// lifetime is the longest a hotspot stays up.
	lifetime = 10 * time.Minute
	// settle is how long after a join before the first look: the address and the route come a moment
	// after the association.
	settle = 5 * time.Second
	// The looks between: while a sign-in is wanted, while the device is online (for a sign-in that runs
	// out), and after a look that got no answer.
	againSignIn  = 2 * time.Minute
	againOnline  = 20 * time.Minute
	againUnknown = time.Minute
	// guardEvery is how often a session checks its fence is whole.
	guardEvery = 15 * time.Second
	// shownFor is how long the screen says the device is online once the hotspot has stopped for it,
	// and how long it says one could not start.
	shownFor  = 15 * time.Second
	failedFor = 2 * time.Minute
)

// Phase is where a hotspot is.
type Phase int

const (
	Off Phase = iota
	// Starting is from the press until it is up, or has failed.
	Starting
	// Running is up, waiting for a phone to sign in.
	Running
	// Online is the network having let the device on: the hotspot has stopped, and the screen says so
	// for a moment.
	Online
	// Failed is a hotspot that could not start; nothing of it is left.
	Failed
)

// Hotspot is what the screen shows of one.
type Hotspot struct {
	Phase    Phase
	Name     string
	Password string // only for the screen: never logged, kept or sent anywhere
	Code     string // the QR code's text that joins it
	Until    time.Time
	Phones   int
}

// State is what the screen shows.
type State struct {
	// Detected is the network the device is on wanting a sign-in on a web page.
	Detected bool
	// Episode changes with each new finding, so a notice put away for one comes back for the next.
	Episode uint64
	// MAC is the Wi-Fi address, for a network that registers devices by it.
	MAC string
	// Capable is whether this device can open the hotspot.
	Capable bool
	Hotspot Hotspot
}

// Changed fires when anything in State does, for the screen to draw again.
var Changed hook.Hook[struct{}]

// link is the Wi-Fi link as a look sees it.
type link struct {
	network string // the network's name
	address string // the device's address on it
}

// Portal is the component.
type Portal struct {
	h     host
	check func(context.Context) verdict
	link  func(context.Context) link
	mac   func() string
	wan   func() string
	now   func() time.Time

	kick chan struct{}

	mu        sync.Mutex
	st        State
	failed    bool // the hotspot failed to come up this boot
	tools     int  // hostapd, dnsmasq and the firewall's tools are in the image: 1, not: -1, not looked yet: 0
	want      bool // a press asked for it
	cancel    bool // Cancel was pressed
	sess      *session
	sessNet   string // the network the session was opened on
	lost      int    // looks in a row that found the link on another network, or none
	guardAt   time.Time
	shownTill time.Time // when an Online or Failed phase gives way to Off
	lastLink  link
	nextLook  time.Time
	foundOn   string // the network of the last finding
	wasOnline bool   // a look found the device online since that finding
}

var (
	once     sync.Once
	instance *Portal
)

// Get is the component.
func Get() *Portal {
	once.Do(func() { instance = newPortal(realHost{}) })
	return instance
}

func newPortal(h host) *Portal {
	return &Portal{
		h:     h,
		check: newChecker(checkURL),
		link: func(ctx context.Context) link {
			st := wifi.Current(ctx)
			if !st.Connected {
				return link{}
			}
			return link{network: st.SSID, address: st.Address}
		},
		mac:  wifi.MAC,
		wan:  layout.WifiInterface,
		now:  time.Now,
		kick: make(chan struct{}, 1),
	}
}

func (p *Portal) Name() string { return "portal" }

// State is the state now.
func (p *Portal) State() State {
	p.mu.Lock()
	defer p.mu.Unlock()
	st := p.st
	st.Capable = p.capableLocked()
	return st
}

// capableLocked is whether a hotspot can be opened here: ap0 there, the tools in the image, and no
// failure to come up this boot.
func (p *Portal) capableLocked() bool {
	if p.failed {
		return false
	}
	if p.tools == 0 {
		// Once: what is in the image does not change, and the screen asks every frame.
		p.tools = -1
		if p.h.have("hostapd") && p.h.have("dnsmasq") && p.h.have(ipt) && p.h.have(ip6t) {
			p.tools = 1
		}
	}
	return p.tools == 1 && p.h.exists("/sys/class/net/"+apIface)
}

// StartFromScreen opens the hotspot. Only the press on the screen's Sign in button calls it: there is
// no entity, action or page anywhere else that does. It does nothing unless the network wants a sign-in
// and this device can, or one is already up; it reports whether it started one.
func (p *Portal) StartFromScreen() bool {
	p.mu.Lock()
	if !p.st.Detected || !p.capableLocked() || p.sess != nil || p.st.Hotspot.Phase == Starting || p.st.Hotspot.Phase == Running {
		p.mu.Unlock()
		return false
	}
	p.st.Hotspot = Hotspot{Phase: Starting}
	p.want, p.cancel = true, false
	p.mu.Unlock()
	p.poke()
	return true
}

// Cancel stops the hotspot, or one starting. The screen gives it up at once; the loop takes it down.
func (p *Portal) Cancel() {
	p.mu.Lock()
	if ph := p.st.Hotspot.Phase; ph == Starting || ph == Running {
		p.cancel, p.want = true, false
		p.st.Hotspot = Hotspot{}
	}
	p.mu.Unlock()
	p.poke()
}

// Dismiss puts away what the screen says after a hotspot: that the device is online, or that one could
// not start.
func (p *Portal) Dismiss() {
	p.mu.Lock()
	if ph := p.st.Hotspot.Phase; ph == Online || ph == Failed {
		p.st.Hotspot = Hotspot{}
	}
	p.mu.Unlock()
	Changed.Emit(struct{}{})
}

func (p *Portal) poke() {
	select {
	case p.kick <- struct{}{}:
	default:
	}
	Changed.Emit(struct{}{})
}

// Run looks at the link and the network, and keeps a hotspot while there is one. Its thread is its own
// for as long as it runs: the hotspot's processes are told to stop when the thread that started them
// goes (realHost.start), so it must be this one, kept until the daemon stops.
func (p *Portal) Run(ctx context.Context) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	cleanup(ctx, p.h)
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			p.end("the daemon is stopping", Off)
			return nil
		case <-t.C:
		case <-p.kick:
		}
		p.step(ctx)
	}
}

// step is one look.
func (p *Portal) step(ctx context.Context) {
	now := p.now()
	l := p.link(ctx)

	p.mu.Lock()
	want, canceled, sess := p.want, p.cancel, p.sess
	p.want, p.cancel = false, false
	if sess == nil && !p.shownTill.IsZero() && now.After(p.shownTill) {
		p.shownTill = time.Time{}
		if ph := p.st.Hotspot.Phase; ph == Online || ph == Failed {
			p.st.Hotspot = Hotspot{}
			defer Changed.Emit(struct{}{})
		}
	}
	p.mu.Unlock()

	if sess != nil {
		p.keep(ctx, now, l, canceled)
		return
	}
	if want && !canceled {
		p.open(ctx, now, l)
		return
	}
	p.detect(ctx, now, l)
}

// detect is the look at the network: from settle after each join, and then every so often.
func (p *Portal) detect(ctx context.Context, now time.Time, l link) {
	p.mu.Lock()
	if l != p.lastLink {
		// Another network, or another address on it: what was found of the last one holds no longer.
		p.lastLink = l
		p.nextLook = now.Add(settle)
		changed := p.st.Detected
		p.st.Detected = false
		p.mu.Unlock()
		if changed {
			Changed.Emit(struct{}{})
		}
		return
	}
	due := l.address != "" && !now.Before(p.nextLook)
	p.mu.Unlock()
	if !due {
		return
	}
	v := p.check(ctx)
	p.mu.Lock()
	was := p.st.Detected
	switch v {
	case online:
		p.st.Detected = false
		p.wasOnline = true
		p.nextLook = now.Add(againOnline)
	case signIn:
		// A new finding is a sign-in wanted on another network, or again after this one had let the device
		// on (a sign-in that ran out). The same network found again after a look at the link that came back
		// empty (a supplicant slow to answer) is the same finding, and its notice stays put away.
		if !was && (l.network != p.foundOn || p.wasOnline || p.st.Episode == 0) {
			p.st.Episode++
			p.st.MAC = p.mac()
			p.foundOn, p.wasOnline = l.network, false
		}
		p.st.Detected = true
		p.nextLook = now.Add(againSignIn)
	default:
		p.nextLook = now.Add(againUnknown)
	}
	is := p.st.Detected
	p.mu.Unlock()
	if is != was {
		if is {
			slog.Info("portal: this network wants a sign-in on a web page")
		} else {
			slog.Info("portal: this network lets the device on")
		}
		Changed.Emit(struct{}{})
	}
}

// open opens a hotspot for the press that asked for one.
func (p *Portal) open(ctx context.Context, now time.Time, l link) {
	pl, err := p.plan(ctx)
	var s *session
	if err == nil {
		s, err = openSession(ctx, p.h, pl)
	}
	p.mu.Lock()
	if err != nil {
		p.failed = true
		p.st.Hotspot = Hotspot{Phase: Failed}
		p.shownTill = now.Add(failedFor)
		p.mu.Unlock()
		slog.Warn("portal: the hotspot could not start; it is not offered again until a restart", "err", err)
		Changed.Emit(struct{}{})
		return
	}
	if p.cancel || p.st.Hotspot.Phase != Starting {
		// Canceled while it came up.
		p.cancel = false
		p.mu.Unlock()
		s.teardown()
		slog.Info("portal: hotspot stopped", "why", "canceled", "phones", 0)
		return
	}
	p.sess, p.sessNet, p.lost, p.guardAt = s, l.network, 0, now
	p.st.Hotspot = Hotspot{Phase: Running, Name: pl.ssid, Password: pl.password,
		Code: joinCode(pl.ssid, pl.password), Until: now.Add(lifetime)}
	p.mu.Unlock()
	slog.Info("portal: hotspot started", "channel", pl.channel, "for", lifetime)
	Changed.Emit(struct{}{})
}

// plan is a new hotspot's settings, from the device as it is now.
func (p *Portal) plan(ctx context.Context) (plan, error) {
	wan := p.wan()
	taken := p.h.nets()
	if out, err := p.h.run(ctx, "ip", "-4", "route", "show", "table", "all"); err == nil {
		taken = append(taken, routes(out)...)
	}
	sub, err := pickSubnet(taken)
	if err != nil {
		return plan{}, err
	}
	freq := 0
	if out, err := p.h.run(ctx, "iw", "dev", wan, "link"); err == nil {
		freq = linkFreq(out)
	}
	resolv, _ := p.h.read("/etc/resolv.conf")
	def, _ := p.h.run(ctx, "ip", "-4", "route", "show", "default")
	up := nameServers(string(resolv), def)
	if len(up) == 0 {
		return plan{}, errNoNameServer
	}
	pw, err := newPassword()
	if err != nil {
		return plan{}, err
	}
	return plan{ssid: ssidFor(p.mac()), password: pw, channel: channelFor(freq), subnet: sub, wan: wan,
		upstream: up, route: true}, nil
}

var errNoNameServer = errors.New("portal: the device has no name server to pass the phones' questions to")

// keep is a look at a session: whether it is to stop, and why.
func (p *Portal) keep(ctx context.Context, now time.Time, l link, canceled bool) {
	p.mu.Lock()
	s, until, sessNet := p.sess, p.st.Hotspot.Until, p.sessNet
	if l.network != sessNet {
		p.lost++
	} else {
		p.lost = 0
	}
	lost := p.lost
	guard := now.Sub(p.guardAt) >= guardEvery
	if guard {
		p.guardAt = now
	}
	p.mu.Unlock()

	why, next := "", Off
	switch {
	case canceled:
		why = "canceled"
	case !now.Before(until):
		why = "ten minutes"
	case s.gone():
		why = "a process of it stopped"
	case lost >= 2:
		// Twice, so a supplicant slow to answer once is not a network changed.
		why = "the Wi-Fi link changed network"
	}
	if why == "" && guard {
		if err := s.guard(ctx); err != nil {
			why = err.Error()
		}
	}
	if why == "" && p.check(ctx) == online {
		why, next = "online", Online
	}
	phones := s.phones()
	p.mu.Lock()
	changed := p.st.Hotspot.Phones != phones && p.st.Hotspot.Phase == Running
	if changed {
		p.st.Hotspot.Phones = phones
	}
	p.mu.Unlock()
	if why != "" {
		p.end(why, next)
		return
	}
	if changed {
		Changed.Emit(struct{}{})
	}
}

// end takes the session down, and says which phase follows it.
func (p *Portal) end(why string, next Phase) {
	p.mu.Lock()
	s := p.sess
	p.sess = nil
	p.mu.Unlock()
	if s == nil {
		return
	}
	phones := s.phones()
	s.teardown()
	p.mu.Lock()
	switch next {
	case Online:
		p.st.Detected = false
		p.wasOnline = true
		p.nextLook = p.now().Add(againOnline)
		p.st.Hotspot = Hotspot{Phase: Online, Phones: phones}
		p.shownTill = p.now().Add(shownFor)
	default:
		p.st.Hotspot = Hotspot{}
	}
	p.mu.Unlock()
	if next == Online {
		slog.Info("portal: online; hotspot stopped", "phones", phones)
	} else {
		slog.Info("portal: hotspot stopped", "why", strings.TrimPrefix(why, "portal: "), "phones", phones)
	}
	Changed.Emit(struct{}{})
}
