// Package portal is signing in to a network that wants it done on a web page: a hotel's, a campus's,
// some guest networks. The device has no browser, so it joins such a network and gets nowhere.
//
// It finds them first. After each join it asks checkURL for its 204; any other answer is a network that
// wants a sign-in, and the screen says so (feature/display). While one is wanted it asks again every few
// minutes, and while the device is online it goes on asking, every 20 minutes on a network that wanted
// one and hourly on any other, so a sign-in that runs out (many hotels end one after a day) is found and
// said the same way, even one from before a restart. A look with no answer waits longer each time, and
// none is made while Home Assistant is connected.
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
// but out the Wi-Fi link, and there only to the gateway, the name servers, the sign-in page and the
// internet: never into the tailnet, and not to the network's other devices. Only the first phone given
// an address gets past the fence (plan.firewall and lockRules have the rules).
//
// Which devices: the hotspot is Amazon's ap0 beside wlan0, which a Show 5 1st gen has (and the Show 5
// 2nd gen and Show 8 1st gen, on the same MT7668 chip). On MT7668 boards the Wi-Fi driver runs without
// its Wi-Fi Direct side by default (which nearby Apple devices' AirDrop flooded, #917) and switches it
// on when someone starts the hotspot, which takes about half a minute. Elsewhere it is offered wherever
// ap0 is there along with the tools, and taken back for the rest of the boot the first time it fails to
// come up, so a device whose ap0 does not work as an access point says what the network wants and how
// else to get on, without the button. The tablets, whose Wi-Fi is Android's, do without it entirely.
//
// An Echo Dot 3rd gen and an Echo Input have the same ap0 and no screen: a hold of the action button
// starts the hotspot there, and the Dot says its name and password aloud (device.go). An Echo Dot 2nd gen
// and an Echo 2nd gen do the same on their MT8163's p2p0, run by the wpa_supplicant already in the image
// in place of hostapd (apWay), on Amazon's 3.18 kernel with techo5-dot's fix for the panic a Wi-Fi 6 phone
// joining set off (here_dot.go). The Echo Dot 5th gen looks for a network that wants a sign-in and says
// so, without the hotspot.
package portal

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/feature/firstrun"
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
	// The looks between: while a sign-in is wanted, while the device is online on a network that wanted
	// one this boot (for a sign-in that runs out), and while it is online on any other, slowly: a hotel's
	// sign-in from before a restart runs out with no join to notice it by. None is made while Home
	// Assistant is connected, which says the network lets the device on.
	againSignIn = 2 * time.Minute
	againOnline = 20 * time.Minute
	againQuiet  = time.Hour

	// homeFresh is how long after a change of network or address Home Assistant seeming connected only
	// puts the look off by homeAgain: a connection made over the last network takes a minute or so to be
	// found dead, and a look put off by againQuiet then waited an hour on a network that wanted a sign-in
	// (the Echo Show 5 2nd gen, 2026-11-30).
	homeFresh = 3 * time.Minute
	homeAgain = 15 * time.Second
	// After a look that got no answer, the next waits firstUnknown, doubling to mostUnknown.
	firstUnknown = time.Minute
	mostUnknown  = time.Hour
	// guardEvery is how often a session checks its fence is whole.
	guardEvery = 15 * time.Second
	// shownFor is how long the screen says the device is online once the hotspot has stopped for it,
	// and how long it says one could not start.
	shownFor  = 15 * time.Second
	failedFor = 2 * time.Minute
	// wifiAPTimeout is how long wifiAPScript has to reload mt76x8_wlan, rejoin Wi-Fi and bring up ap0.
	// t5_wifi_p2p_on's worst case runs ~120-130 s (up to 11 s stopping wpa_supplicant/udhcpc, driver
	// reload, 45 s association + 25 s DHCP wait, and 20 s waiting for ap0), so 150 s avoids killing
	// it mid-reload.
	wifiAPTimeout = 150 * time.Second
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

// Stop is why a hotspot ended, for a device with no screen to say so (dot.go).
type Stop int

const (
	// StopOnline is the network having let the device on.
	StopOnline Stop = iota
	// StopTime is the ten minutes being up.
	StopTime
	// StopCanceled is the person at the device having stopped it.
	StopCanceled
	// StopFailed is a hotspot that could not start.
	StopFailed
	// StopOther is anything else: the link moving to another network, a process of it stopping, its
	// fence changed.
	StopOther
)

// Stopped fires once a hotspot has ended, or failed to start, with why.
var Stopped hook.Hook[Stop]

// link is the Wi-Fi link as a look sees it.
type link struct {
	network string // the network's name
	address string // the device's address on it
}

// Portal is the component.
type Portal struct {
	h     host
	ap    apWay // how this device opens its access point (deviceAP)
	check func(context.Context) answer
	link  func(context.Context) link
	// home is whether Home Assistant is connected to the device now: a network it reaches the device
	// over is one that lets the device on, whatever a look says, so it is never taken for a sign-in (a
	// router's own "no internet" page at home, say).
	home func() bool
	// hotspot is whether this device may open the hotspot at all (hotspotHere, the build's), kept per
	// portal so a test can say for one portal alone.
	hotspot func() bool
	// resolve is a name's IPv4 addresses, asked of servers (the device's own name servers).
	resolve func(ctx context.Context, name string, servers []string) []string
	mac     func() string
	wan     func() string
	now     func() time.Time
	// freq is the Wi-Fi link's frequency in MHz from the supplicant, for an image without iw.
	freq func(context.Context) int

	kick chan struct{}

	mu     sync.Mutex
	st     State
	failed bool // the hotspot failed to come up this boot
	// capable is what the last State found of capableLocked, for a press that must not wait on a look.
	capable bool
	// armedNow and upNow are what a press reads (armed), kept apart from mu, which a look at the tools
	// holds through commands that take seconds: whether a hold would start a hotspot, and whether one is
	// starting or up. publishLocked keeps them.
	armedNow, upNow atomic.Bool
	tools           int // hostapd, dnsmasq and the firewall's tools are in the image: 1, not: -1, not looked yet: 0
	radio           int // what the link's phy said: 0 not yet, -1 no access point, 1 one, 2 one of one channel
	// toolsAt and radioAt are when a look that found nothing was made: it is made again after relook,
	// so that a firewall busy at boot, or a radio not up yet, does not take the hotspot away for good.
	toolsAt, radioAt time.Time
	want             bool // a press asked for it
	cancel           bool // Cancel was pressed
	sess             *session
	sessNet          string // the network the session was opened on
	lost             int    // looks in a row that found the link on another network, or none
	guardAt          time.Time
	shownTill        time.Time // when an Online or Failed phase gives way to Off
	lastLink         link
	linkAt           time.Time // when lastLink became the link
	nextLook         time.Time
	foundOn          string          // the network of the last finding
	wasOnline        bool            // a look found the device online since that finding
	wanted           map[string]bool // the networks that wanted a sign-in this boot, by name
	unknowns         int             // looks in a row with no answer
	signInAt         string          // the host the last finding's redirect sent to, empty for none
	signInPort       int             // and the port its address named, or its scheme's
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
		h:       h,
		ap:      deviceAP(),
		hotspot: hotspotHere,
		check:   newChecker(checkURL),
		link: func(ctx context.Context) link {
			st := wifi.Current(ctx)
			if !st.Connected {
				return link{}
			}
			return link{network: st.SSID, address: st.Address}
		},
		home:    func() bool { return firstrun.HomeConnected() },
		resolve: resolveVia,
		mac:     wifi.MAC,
		freq:    func(ctx context.Context) int { return wifi.Current(ctx).Freq },
		wan:     layout.WifiInterface,
		now:     time.Now,
		kick:    make(chan struct{}, 1),
		wanted:  map[string]bool{},
	}
}

func (p *Portal) Name() string { return "portal" }

// State is the state now.
func (p *Portal) State() State {
	p.mu.Lock()
	defer p.mu.Unlock()
	st := p.st
	st.Capable = p.capableLocked()
	p.capable = st.Capable
	p.publishLocked()
	return st
}

// capableLocked is whether a hotspot can be opened here: ap0 there (or reloadable through
// wifiAPScript while the MT7668 P2P-off override is in effect), the tools in the image, and no
// failure to come up this boot.
func (p *Portal) capableLocked() bool {
	if p.failed || !p.hotspot() {
		return false
	}
	if p.tools == 0 || (p.tools == -1 && p.now().Sub(p.toolsAt) >= relook) {
		// Once when found: what is in the image does not change, and the screen asks every frame.
		p.tools, p.toolsAt = -1, p.now()
		if p.h.have(p.apProgram()) && p.h.have("dnsmasq") && p.h.have(ipt) && p.h.have(ip6t) && p.tablesLocked() {
			p.tools = 1
		}
	}
	if p.tools != 1 {
		return false
	}
	if p.ap.supplicant {
		// p2p0, or the node that makes it.
		return p.h.exists("/sys/class/net/"+p.ap.iface) || p.h.exists(wmtWifi)
	}
	if p.h.exists("/sys/class/net/" + p.ap.iface) {
		return true
	}
	if p.h.exists(wifiCfgFile) {
		// MT7668 running with RegP2pIfAtProbe 0: ap0 comes back only by reloading the driver through
		// wifiAPScript, never by adding a virtual interface with iw (which panics the kernel).
		return p.ap.iface == defaultAP && p.h.exists(wifiAPScript)
	}
	return p.radioLocked() > 0
}

// needsWifiAP is whether ap0 is absent because boot.sh loaded mt76x8_wlan with RegP2pIfAtProbe 0
// (wifiCfgFile) and wifiAPScript must reload the driver before planning the hotspot.
func (p *Portal) needsWifiAP() bool {
	return !p.ap.supplicant && p.ap.iface == defaultAP &&
		!p.h.exists("/sys/class/net/"+p.ap.iface) &&
		p.h.exists(wifiAPScript) && p.h.exists(wifiCfgFile)
}

// apProgram is what runs the access point here: hostapd, or wpa_supplicant (apWay.supplicant).
func (p *Portal) apProgram() string {
	if p.ap.supplicant {
		return "wpa_supplicant"
	}
	return "hostapd"
}

// tablesLocked is whether the kernel has the firewall tables the hotspot's fence and routing are built
// in: nat for the masquerade and mangle for the guard. A kernel without them (the Show 8 2nd gen's and
// the Skylight's before v1.6.57) gets the notice and no button, rather than a button whose hotspot
// cannot start.
func (p *Portal) tablesLocked() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, t := range []string{"nat", "mangle"} {
		if _, err := p.h.run(ctx, ipt, "-w", "-t", t, "-S"); err != nil {
			return false
		}
	}
	return true
}

// radioLocked is what the Wi-Fi link's own radio (phy) can do: -1 no access point (so no ap0 can be
// made), 1 an access point, 2 an access point that shares the link's one channel. Only that phy is read:
// another one's combinations (the Show 5's ap0 and p2p0 are on phys of their own) say nothing of it.
func (p *Portal) radioLocked() int {
	if p.radio == 0 || (p.radio == -1 && p.now().Sub(p.radioAt) >= relook) {
		p.radio, p.radioAt = -1, p.now()
		name, err := p.h.read("/sys/class/net/" + p.wan() + "/phy80211/name")
		if err != nil {
			return p.radio
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if out, err := p.h.run(ctx, "iw", "phy", strings.TrimSpace(string(name)), "info"); err == nil {
			if ap, one := radioOf(out); ap && (one || sharesLinkChannel) {
				p.radio = 2
			} else if ap {
				p.radio = 1
			}
		}
	}
	return p.radio
}

// relook is how long a look at the tools or the radio that found nothing stands before it is made again.
const relook = time.Minute

// StartFromScreen opens the hotspot. Only the press on the screen's Sign in button calls it: there is
// no entity, action or page anywhere else that does. It does nothing unless the network wants a sign-in
// and this device can, or one is already up; it reports whether it started one.
func (p *Portal) StartFromScreen() bool { return p.startHere() }

// StartFromButton is StartFromScreen for a device with no screen: only a hold of its own action button
// calls it (dot.go), never anything from the network.
func (p *Portal) StartFromButton() bool { return p.startHere() }

// startHere is a start asked for by somebody at the device.
func (p *Portal) startHere() bool {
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
	p.changed()
}

// changed publishes what a press may read (armedNow, upNow) and tells the screen. Never called with mu
// held.
func (p *Portal) changed() {
	p.mu.Lock()
	p.publishLocked()
	p.mu.Unlock()
	Changed.Emit(struct{}{})
}

// publishLocked is publish with mu held.
func (p *Portal) publishLocked() {
	ph := p.st.Hotspot.Phase
	up := ph == Starting || ph == Running || p.sess != nil
	p.upNow.Store(up)
	p.armedNow.Store(!up && p.st.Detected && ph == Off && !p.failed && p.capable)
}

func (p *Portal) poke() {
	select {
	case p.kick <- struct{}{}:
	default:
	}
	p.changed()
}

// Run looks at the link and the network, and keeps a hotspot while there is one. Its thread is its own
// for as long as it runs: the hotspot's processes are told to stop when the thread that started them
// goes (realHost.start), so it must be this one, kept until the daemon stops.
func (p *Portal) Run(ctx context.Context) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	cleanup(p.h, p.ap.iface)
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			p.end(whyStopping, Off)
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
			defer p.changed()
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
		p.lastLink, p.linkAt = l, now
		p.nextLook = now.Add(settle)
		p.unknowns = 0
		p.signInAt, p.signInPort = "", 0 // a sign-in page learned on one network is never let through on another
		changed := p.st.Detected
		p.st.Detected = false
		p.mu.Unlock()
		if changed {
			p.changed()
		}
		return
	}
	due := l.address != "" && !p.nextLook.IsZero() && !now.Before(p.nextLook)
	p.mu.Unlock()
	if !due {
		return
	}
	if p.home() {
		// Home Assistant reaches the device over this network: it lets the device on, whatever a look
		// would say (a router's own "no internet" page at home, say), and no look is made.
		p.mu.Lock()
		p.nextLook = now.Add(againQuiet)
		if now.Sub(p.linkAt) < homeFresh {
			p.nextLook = now.Add(homeAgain)
		}
		changed := p.st.Detected
		p.st.Detected = false
		p.mu.Unlock()
		if changed {
			p.changed()
		}
		return
	}
	a := p.check(ctx)
	p.mu.Lock()
	was := p.st.Detected
	switch a.v {
	case online:
		p.st.Detected = false
		p.wasOnline = true
		p.unknowns = 0
		p.nextLook = now.Add(againQuiet)
		if p.wanted[l.network] {
			p.nextLook = now.Add(againOnline)
		}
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
		p.wanted[l.network] = true
		p.unknowns = 0
		if a.host != "" {
			p.signInAt, p.signInPort = a.host, a.port
		}
		p.nextLook = now.Add(againSignIn)
	default:
		p.nextLook = now.Add(backoff(p.unknowns))
		p.unknowns++
	}
	is := p.st.Detected
	p.mu.Unlock()
	if is != was {
		if is {
			slog.Info("portal: this network wants a sign-in on a web page")
		} else {
			slog.Info("portal: this network lets the device on")
		}
		p.changed()
	}
}

// backoff is the wait after the n+1th look in a row that got no answer.
func backoff(n int) time.Duration {
	d := firstUnknown
	for i := 0; i < n && d < mostUnknown; i++ {
		d *= 2
	}
	return min(d, mostUnknown)
}

// open opens a hotspot for the press that asked for one.
func (p *Portal) open(ctx context.Context, now time.Time, l link) {
	var (
		pl   plan
		s    *session
		err  error
		held bool
	)
	if p.needsWifiAP() {
		// Hold the keeper flag before reloading the driver (wifi-ap.sh holds its own lock too) so
		// nothing interferes while wlan0 drops and rejoins (~30 s).
		p.h.hold(true)
		held = true
		slog.Info("portal: reloading Wi-Fi driver to enable ap0 for hotspot")
		apCtx, cancel := context.WithTimeout(ctx, wifiAPTimeout)
		_, err = p.h.run(apCtx, wifiAPScript)
		cancel()
		if err != nil {
			err = fmt.Errorf("portal: enabling ap0: %w", err)
		} else if !p.h.exists("/sys/class/net/" + p.ap.iface) {
			err = errors.New("portal: wifi-ap.sh succeeded but ap0 is still missing")
		}
		if err == nil {
			// The driver was reloaded: discard any cached phy state and keep lastLink in step if
			// wlan0 rejoined the same network with a new address so detection survives the blip.
			cur := p.link(ctx)
			p.mu.Lock()
			p.radio = 0
			if cur.network != "" && cur.network == l.network && cur.address != "" {
				p.lastLink = cur
			}
			canceled := p.cancel || p.st.Hotspot.Phase != Starting
			if canceled {
				p.cancel = false
			}
			p.mu.Unlock()
			if canceled {
				p.h.hold(false)
				slog.Info("portal: hotspot stopped", "why", "canceled", "phones", 0)
				Stopped.Emit(StopCanceled)
				return
			}
		}
	}
	if err == nil {
		pl, err = p.plan(ctx)
	}
	if err == nil {
		s, err = openSession(ctx, p.h, pl)
	} else if held {
		p.h.hold(false)
	}
	if held {
		// The driver reload took its half minute: what follows is timed from now, not from the press.
		now = p.now()
	}
	p.mu.Lock()
	if err != nil {
		// The network's channel or its name servers are this network's, not the radio's: the next network
		// may do. Only a hotspot that would not come up stops it being offered.
		network := errors.Is(err, errChannel) || errors.Is(err, errNoNameServer)
		p.failed = p.failed || !network
		p.st.Hotspot = Hotspot{Phase: Failed}
		p.shownTill = now.Add(failedFor)
		p.mu.Unlock()
		if network {
			slog.Warn("portal: the hotspot could not start on this network", "err", err)
		} else {
			slog.Warn("portal: the hotspot could not start; it is not offered again until a restart", "err", err)
		}
		p.changed()
		Stopped.Emit(StopFailed)
		return
	}
	if p.cancel || p.st.Hotspot.Phase != Starting {
		// Canceled while it came up.
		p.cancel = false
		p.mu.Unlock()
		s.teardown()
		slog.Info("portal: hotspot stopped", "why", "canceled", "phones", 0)
		Stopped.Emit(StopCanceled)
		return
	}
	p.sess, p.sessNet, p.lost, p.guardAt = s, l.network, 0, now
	p.st.Hotspot = Hotspot{Phase: Running, Name: pl.ssid, Password: pl.password,
		Code: joinCode(pl.ssid, pl.password), Until: now.Add(lifetime)}
	p.mu.Unlock()
	slog.Info("portal: hotspot started", "channel", pl.channel, "for", lifetime)
	p.changed()
}

// plan is a new hotspot's settings, from the device as it is now.
func (p *Portal) plan(ctx context.Context) (plan, error) {
	wan := p.wan()
	taken := p.h.nets(p.ap.iface)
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
	} else if p.freq != nil {
		// No iw in the image (the Dots'): the supplicant says what frequency the link is on.
		freq = p.freq(ctx)
	}
	def, _ := p.h.run(ctx, "ip", "-4", "route", "show", "default")
	gw := defaultGateway(def, wan)
	// The Wi-Fi link's own subnets: where the network's other devices are.
	var lan []string
	if out, err := p.h.run(ctx, "ip", "-4", "route", "show", "dev", wan, "scope", "link"); err == nil {
		for _, n := range routes(out) {
			lan = append(lan, n.String())
		}
	}
	resolv, _ := p.h.read("/etc/resolv.conf")
	var up []string
	for _, ns := range nameServers(string(resolv), gw) {
		if out, err := p.h.run(ctx, "ip", "-4", "route", "get", ns); err == nil && throughLink(out, wan) {
			up = append(up, ns)
		}
	}
	if len(up) == 0 {
		return plan{}, errNoNameServer
	}
	if _, err := lookupUser(p.h); err != nil {
		return plan{}, err
	}
	pw, err := newPassword()
	if speaksPassword() {
		pw, err = newPasswordOf(spokenChars, spokenLen)
	}
	if err != nil {
		return plan{}, err
	}
	p.mu.Lock()
	at, port := p.signInAt, p.signInPort
	one := p.radioLocked() == 2
	p.mu.Unlock()
	ch, band5, ok := channelOn(freq, one)
	if !ok {
		return plan{}, errChannel
	}
	pl := plan{signInHost: at, signInPort: port, ssid: ssidFor(p.mac()), password: pw, channel: ch, band5: band5, subnet: sub, wan: wan,
		upstream: up, wanGateway: gw, lan: lan, signIn: p.signInAddrs(ctx, at, port, up),
		dnsUser: dnsUser, dnsGroup: dnsGroup, route: true, ap: p.ap.iface, supplicant: p.ap.supplicant}
	switch {
	case p.h.exists("/sys/class/net/" + p.ap.iface):
	case p.ap.supplicant:
		pl.wakeP2P = true
	case p.h.exists(wifiCfgFile):
		return plan{}, errors.New("portal: ap0 is missing while the MT7668 P2P-off override is active")
	default:
		pl.makeAP, pl.apMAC = true, apMACFor(p.mac())
		if pl.apMAC == "" {
			return plan{}, errors.New("portal: no Wi-Fi address to make the access point's from")
		}
	}
	return pl, nil
}

// dnsUser and dnsGroup are who dnsmasq runs as (tools/linux/mkrootfs.sh makes them): a user that owns
// nothing but the leases, and the group these kernels give a network socket only to.
const (
	dnsUser  = "techo5-dns"
	dnsGroup = "inet"
)

// lookupUser is dnsmasq's user, there on the image or an error: without it there is no dnsmasq that is
// not root, so no hotspot.
func lookupUser(h host) (int, error) {
	users, err := h.read("/etc/passwd")
	if err != nil {
		return 0, err
	}
	groups, err := h.read("/etc/group")
	if err != nil {
		return 0, err
	}
	if _, err := lookupID(string(groups), dnsGroup); err != nil {
		return 0, err
	}
	return lookupID(string(users), dnsUser)
}

// signInAddrs is the addresses of the host a redirect sent the look to, with the tcp ports the phones
// may reach each on: the host itself when it is an address, else its name asked of the device's name
// servers, as a phone on the hotspot would ask them. Never the device's own addresses, loopback or
// link-local: whatever a redirect or a page names, it does not open those to the phones. One of those
// name servers is the sign-in page's only on the port its address named (signInPorts): portals are
// often served from the box that answers DNS (Omada's controller), and the phones ask the hotspot's own.
func (p *Portal) signInAddrs(ctx context.Context, host string, port int, servers []string) []signInDest {
	if host == "" || port < 1 || port > 65535 {
		return nil
	}
	var ips []string
	if ip := net.ParseIP(host); ip != nil {
		if ip.To4() == nil {
			return nil
		}
		ips = []string{ip.To4().String()}
	} else {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		ips = p.resolve(ctx, host, servers)
	}
	own := p.h.nets(p.ap.iface)
	var out []signInDest
	for _, s := range ips {
		if !signInAddr(s, own) {
			continue
		}
		if ports := signInPorts(port, nameServer(s, servers)); len(ports) > 0 {
			out = append(out, signInDest{ip: net.ParseIP(s).To4().String(), ports: ports})
		}
	}
	if len(out) > maxSignIn {
		out = out[:maxSignIn]
	}
	return out
}

// signInPorts is the tcp ports a sign-in page's address is reached on, from the port its address named
// (port): that one, and for an address that is not one of the device's name servers 80 and 443 too, as
// portals bounce between http and https on the same host. A name server's is that port alone, which is
// never 53.
func signInPorts(port int, server bool) []int {
	if server {
		if port == 53 {
			return nil
		}
		return []int{port}
	}
	out := []int{port}
	for _, p := range []int{80, 443} {
		if p != port {
			out = append(out, p)
		}
	}
	return out
}

// nameServer is whether s is one of servers.
func nameServer(s string, servers []string) bool {
	ip := net.ParseIP(s)
	for _, srv := range servers {
		if ip.Equal(net.ParseIP(srv)) {
			return true
		}
	}
	return false
}

// signInAddr is whether the phones may be let through to s as a sign-in page's address at all: an IPv4
// address, not one of own (the device's), and not loopback, link-local, multicast, unspecified or
// broadcast.
func signInAddr(s string, own []*net.IPNet) bool {
	ip := net.ParseIP(s).To4()
	if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsMulticast() || ip.IsUnspecified() ||
		ip.Equal(net.IPv4bcast) {
		return false
	}
	for _, n := range own {
		if ip.Equal(n.IP) {
			return false
		}
	}
	return true
}

// resolveVia is name's IPv4 addresses, asked of the first of servers that answers.
func resolveVia(ctx context.Context, name string, servers []string) []string {
	for _, srv := range servers {
		r := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, network, net.JoinHostPort(srv, "53"))
		}}
		ips, err := r.LookupIP(ctx, "ip4", name)
		if err != nil {
			continue
		}
		var out []string
		for _, ip := range ips {
			out = append(out, ip.String())
		}
		return out
	}
	return nil
}

var errChannel = errors.New("portal: the Wi-Fi link is on a channel this radio cannot open a hotspot on")

var errNoNameServer = errors.New("portal: the device has no name server to pass the phones' questions to")

// keep is a look at a session: whether it is to stop, and why.
func (p *Portal) keep(ctx context.Context, now time.Time, l link, canceled bool) {
	p.mu.Lock()
	s, until, sessNet := p.sess, p.st.Hotspot.Until, p.sessNet
	if p.cancel {
		// A Cancel since step looked: it cleared Until, so it is not the time running out.
		canceled, p.cancel = true, false
	}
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
		why = whyCanceled
	case !now.Before(until):
		why = whyTime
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
	if why == "" {
		if err := s.lockTo(ctx); err != nil {
			why = err.Error()
		}
	}
	if why == "" {
		switch a := p.check(ctx); {
		case a.v == online:
			why, next = "online", Online
		case a.host != "" && !a.page && !s.seenHost(a.host, a.port):
			// A redirect to another host than before, or to the same on another port (Omada's http page
			// handing on to its https one): the phones may reach it there too. A host only a page
			// names is taken from the look that found the sign-in, not again at every look during the
			// session: a page is a weaker word than a redirect, and the less it is heeded the less it
			// can open.
			if err := s.allow(ctx, p.signInAddrs(ctx, a.host, a.port, s.pl.upstream)); err != nil {
				why = err.Error()
			}
		}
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
		p.changed()
	}
}

// The two stops that are said apart from the rest (Stop).
const (
	whyCanceled = "canceled"
	whyTime     = "ten minutes"
	// whyStopping is the daemon stopping, which nothing says aloud.
	whyStopping = "the daemon is stopping"
)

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
	stop := StopOther
	if next == Online {
		stop = StopOnline
		slog.Info("portal: online; hotspot stopped", "phones", phones)
	} else {
		switch why {
		case whyCanceled:
			stop = StopCanceled
		case whyTime:
			stop = StopTime
		}
		slog.Info("portal: hotspot stopped", "why", strings.TrimPrefix(why, "portal: "), "phones", phones)
	}
	p.changed()
	if why != whyStopping {
		Stopped.Emit(stop)
	}
}
