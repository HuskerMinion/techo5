package streaming

import (
	"context"
	"encoding/binary"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/lib/netguard"
	"github.com/HuskerMinion/techo5/echod/internal/lib/tlsskip"
)

// dacpRemote is the way back to the phone playing over AirPlay: DACP, the remote control a sender
// serves for its receivers. The session brings the sender's DACP-ID and an Active-Remote token, which
// shairport-sync passes on with the metadata (daid, acre); the sender announces itself as
// iTunes_Ctrl_<DACP-ID> (_dacp._tcp), found through avahi; and it takes GET /ctrl-int/1/<command> with
// the token. This is AirPlay as shairport-sync receives it (classic, not AirPlay 2).
//
// An AirPlay 2 session names no DACP-ID or token (shairport-sync sends no daid or acre for one: 5.6.3
// on a Raspberry Pi, and 5.6.1 on an Echo Dot 2nd gen), so
// its sender is reached through shairport-sync instead, which holds the session's own channel back to
// it: its remote control on the system bus (askShairport). Only while the AirPlay 2 receiver runs and
// a session is open, since once the session has ended there is nothing for shairport-sync to send it
// on; DACP still comes first wherever a session gave the way to it.
//
// Each session that plays names its sender afresh (take), from what it gave as it was set up and
// nothing else: one from a sender that gives no DACP-ID or token leaves none to ask, rather than the
// last one, which may be playing somewhere else by now. An iPhone ends the session each time it pauses
// and starts another to play again, with the same DACP-ID and token, so what is known of it is kept
// across a pause, for airplayKeptFor at most (airplaySession), and dropped when it has gone.
type dacpRemote struct {
	mu     sync.Mutex
	id     string        // DACP-ID
	token  string        // Active-Remote
	client netip.Addr    // the sender's address as the session gave it (clip)
	port   uint16        // its DACP port, as shairport-sync found it (dapo)
	portOf string        // the DACP-ID port was found for, kept with it when the sender goes (take)
	took   uint64        // counts the sessions taken (take), for forgetIf
	ap2    bool          // the receiver running is the AirPlay 2 one (airplay2Runs)
	live   bool          // a session is open: taken, and not ended (end) or let go of (forget) since
	paus   chan struct{} // closed as the sender next says it has paused, or its session ends (pauseHeard)
}

// airplayRemote is the AirPlay receiver's way back to its sender; there is one receiver.
var airplayRemote = &dacpRemote{}

// dacpSender is what a session says of its sender as it is set up, each part empty where the sender
// gave none.
type dacpSender struct {
	id, token string     // DACP-ID and Active-Remote (daid, acre)
	client    netip.Addr // where the session came from (clip), if a sender could be there (senderAddr)
	from      netip.Addr // where it came from as it was given (clientAddr), link-local or not: not for asking, for telling it from another's (disc)
}

// take makes s, the sender of a session starting to play, the one commands go to, whole: what it did
// not give is not taken from the last sender. It says whether s is another sender than the last:
// another DACP-ID, none, or one let go of since (forget).
//
// The port found for a DACP-ID (dapo) outlasts its sender: shairport-sync looks it up once, and not
// again for a phone that comes back after it had gone, or after a session that named none. Only
// another DACP-ID drops it, and shairport-sync then looks that one's up.
func (d *dacpRemote) take(s dacpSender) (another bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	another = s.id == "" || s.id != d.id
	if s.id != "" && s.id != d.portOf {
		d.port, d.portOf = 0, ""
	}
	d.id, d.token, d.client = s.id, s.token, s.client
	d.took++
	d.live = true
	return another
}

// airplay2Runs says whether the receiver running is the AirPlay 2 one, whose sender shairport-sync's
// remote control reaches (askShairport), rather than the classic one.
func (d *dacpRemote) airplay2Runs(on bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.ap2 = on
}

// end is the session ending (airplaySession.ended): what is known of its sender is kept for a pause as
// it is (take), but shairport-sync has no session left to send a command on.
func (d *dacpRemote) end() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.live = false
	d.heardLocked()
}

// pauseHeard is closed as the sender next says it has paused (senderPaused), or its session ends: what a
// pause asked through shairport-sync waits on (askShairportPause).
func (d *dacpRemote) pauseHeard() <-chan struct{} {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.paus == nil {
		d.paus = make(chan struct{})
	}
	return d.paus
}

// senderPaused is the sender saying it has paused (caps 2, or AirPlay 2's paus).
func (d *dacpRemote) senderPaused() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.heardLocked()
}

func (d *dacpRemote) heardLocked() {
	if d.paus != nil {
		close(d.paus)
		d.paus = nil
	}
}

// sessions counts the sessions taken so far, for forgetIf.
func (d *dacpRemote) sessions() uint64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.took
}

// setPort takes the DACP port as shairport-sync sends it, four bytes, most significant first: for the
// sender taken, which shairport-sync looks up once it plays, or, with none, for the last one it looked
// up (portOf), whose service avahi saw again. Coming with neither, it is passed over.
func (d *dacpRemote) setPort(b []byte) {
	if len(b) != 4 {
		return
	}
	p := binary.BigEndian.Uint32(b)
	d.mu.Lock()
	defer d.mu.Unlock()
	switch {
	case p == 0 || p > 0xffff:
	case d.id != "":
		d.port, d.portOf = uint16(p), d.id
	case d.portOf != "":
		d.port = uint16(p)
	}
}

// forget drops the sender: it has gone, and nothing from here reaches it any more. The port found for
// its DACP-ID stays with it (take).
func (d *dacpRemote) forget() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.id, d.token, d.client = "", "", netip.Addr{}
	d.live = false
	d.heardLocked()
}

// forgetIf drops the sender unless a session has been taken since sessions said n, and says whether it
// did: in one hold of mu, so the sender of a session starting just then is not the one dropped.
func (d *dacpRemote) forgetIf(n uint64) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.took != n {
		return false
	}
	d.id, d.token, d.client = "", "", netip.Addr{}
	return true
}

// dacpCommands are DACP's words for the controls the device has.
var dacpCommands = map[media.Transport]string{
	media.TransportPlay:     "play",
	media.TransportPause:    "pause",
	media.TransportToggle:   "playpause",
	media.TransportNext:     "nextitem",
	media.TransportPrevious: "previtem",
}

// control binds t, as it is given, to the sender taken then (take): what it gives back asks that sender
// for t when its turn comes (media's senderQueue), and says whether it took it. It is media's
// ReceiverControl for AirPlay.
func (d *dacpRemote) control(t media.Transport) func() bool {
	d.mu.Lock()
	of, session := d.id, d.took
	d.mu.Unlock()
	return func() bool { return d.ask(t, of, session) }
}

// ask asks the sender for t, and says whether it took it: false with no sender to ask, or one that
// cannot be reached within dacpAskTimeout. A command given for one sender (of, its DACP-ID) and still
// waiting when another has been taken, behind an ask of a phone slow to answer, is not passed on to
// the new one, which plays a song of its own: it is let go of as taken, and the track here left as it
// is. An AirPlay 2 sender names no DACP-ID to tell it from the next by, so a command for one goes
// through shairport-sync only while the session it was given in (session, as sessions counts them) is
// still the one open.
func (d *dacpRemote) ask(t media.Transport, of string, session uint64) bool {
	cmd, ok := dacpCommands[t]
	if !ok {
		return false
	}
	d.mu.Lock()
	id, token, client, port := d.id, d.token, d.client, d.port
	viaShairport, same := d.ap2 && d.live, d.took == session
	d.mu.Unlock()
	if id != of || ((id == "" || token == "") && viaShairport && !same) {
		slog.Info("streaming: a command given for the last AirPlay sender is not passed to the next", "command", cmd)
		return true
	}
	if id == "" || token == "" {
		if viaShairport && t == media.TransportPause {
			return d.askShairportPause()
		}
		if viaShairport {
			return askShairport(t)
		}
		slog.Info("streaming: no AirPlay sender to ask", "command", cmd)
		return false
	}
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), dacpAskTimeout)
	defer cancel()
	// Where the sender is: as avahi finds it, and else as the session gave it. The session's address is
	// often an IPv6 link-local one, which cannot be reached without knowing the interface; avahi's IPv4
	// one can.
	var tried []string
	rctx, rcancel := context.WithTimeout(ctx, dacpResolveTimeout)
	host, err := dacpResolve(rctx, id)
	rcancel()
	if err == nil {
		tried = append(tried, host)
	} else {
		slog.Warn("streaming: finding the AirPlay sender's remote control failed", "err", err)
	}
	if client.IsValid() && port != 0 && !client.IsLinkLocalUnicast() {
		if hp := netip.AddrPortFrom(client, port).String(); len(tried) == 0 || tried[0] != hp {
			tried = append(tried, hp)
		}
	}
	for _, hp := range tried {
		err := dacpSend(ctx, hp, cmd, token)
		if err == nil {
			slog.Info("streaming: told the AirPlay sender", "command", cmd, "took", time.Since(start).Round(time.Millisecond))
			return true
		}
		slog.Warn("streaming: telling the AirPlay sender failed", "command", cmd, "at", hp, "err", err)
	}
	return false
}

// shairportMethods are the controls the device has as shairport-sync's remote control names them.
var shairportMethods = map[media.Transport]string{
	media.TransportPlay:     "Play",
	media.TransportPause:    "Pause",
	media.TransportToggle:   "PlayPause",
	media.TransportNext:     "Next",
	media.TransportPrevious: "Previous",
}

// shairportAskTimeout bounds one command through shairport-sync: it is on the device, and answers at
// once or not at all.
const shairportAskTimeout = 2 * time.Second

// askShairport asks the AirPlay 2 sender for t through shairport-sync, and says whether shairport-sync
// took it. Its remote control says it is not available under AirPlay 2 (RemoteControl.Available), and
// takes the commands all the same, so that is not asked first.
func askShairport(t media.Transport) bool {
	method, ok := shairportMethods[t]
	if !ok {
		return false
	}
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), shairportAskTimeout)
	defer cancel()
	if err := shairportCall(ctx, method); err != nil {
		slog.Warn("streaming: telling the AirPlay 2 sender over D-Bus failed", "command", method, "err", err)
		return false
	}
	slog.Info("streaming: told the AirPlay 2 sender over D-Bus", "command", method, "took", time.Since(start).Round(time.Millisecond))
	return true
}

// shairportPauseWait is how long a pause asked through shairport-sync waits for the sender to say it
// has paused (paus): an iPhone does within moments. A variable, for the tests.
var shairportPauseWait = 2500 * time.Millisecond

// askShairportPause asks the AirPlay 2 sender to pause through shairport-sync, and says whether it did.
// shairport-sync answers every command at once and never hears whether the sender acted on it, and some
// senders do not (a Mac's system audio, some apps), so the pause is taken only once the sender says it
// has paused, or its session ends, within shairportPauseWait. Otherwise it is not taken, and media stops
// the track here, as for a sender nothing reaches: held paused, it would drop what a sender playing on
// still sends.
func (d *dacpRemote) askShairportPause() bool {
	heard := d.pauseHeard() // before the ask, so a paus that comes back at once is not missed
	if !askShairport(media.TransportPause) {
		return false
	}
	select {
	case <-heard:
		return true
	case <-time.After(shairportPauseWait):
		slog.Info("streaming: the AirPlay 2 sender did not pause", "waited", shairportPauseWait)
		return false
	}
}

// shairportCall calls method on shairport-sync's remote control; a variable, for the tests.
var shairportCall = shairportRemoteControl

// shairportRemoteControl calls method of shairport-sync's own D-Bus interface, on the system bus avahi
// is on too (its dbus_service_bus, "system" unless the configuration says otherwise).
func shairportRemoteControl(ctx context.Context, method string) error {
	conn, err := dbus.Connect("unix:path="+busSocket, dbus.WithContext(ctx))
	if err != nil {
		return fmt.Errorf("system bus: %w", err)
	}
	defer conn.Close()
	return conn.Object("org.gnome.ShairportSync", "/org/gnome/ShairportSync").
		CallWithContext(ctx, "org.gnome.ShairportSync.RemoteControl."+method, 0).Err
}

// dacpAskTimeout bounds one command from start to answer: finding the sender and every try at it. A
// sender that is there answers at once, and avahi from its cache; one that has gone holds a pause on the
// device, which it never hears, no longer than this before the track is stopped here instead (media's
// tellSender), and what waits behind it no longer either. A variable, for the tests.
var dacpAskTimeout = 4 * time.Second

// dacpResolveTimeout bounds finding the sender, within dacpAskTimeout: avahi answers from its cache at
// once, and asks the network otherwise. What is left is for asking it.
const dacpResolveTimeout = 3 * time.Second

// dacpClient sends the commands. A sender answers at once or not at all. It dials through netguard, as
// every connection the device makes for somebody else's address does, so the address is checked as it
// is connected to, on each connection, and not only as the session gave it (senderAddr): the device's
// own addresses are read then. It goes direct, by no proxy the environment names.
var dacpClient = &http.Client{
	Timeout: 2 * time.Second,
	Transport: tlsskip.Wrap(&http.Transport{
		Proxy:               nil,
		DialContext:         netguard.Dialer(2 * time.Second).DialContext,
		MaxIdleConnsPerHost: 1,
		IdleConnTimeout:     30 * time.Second,
	}),
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

// dacpSend asks the sender at hostport for cmd, with its token, within ctx: any 2xx is taken (an iPhone
// answers 200, the protocol says 204).
func dacpSend(ctx context.Context, hostport, cmd, token string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+hostport+"/ctrl-int/1/"+cmd, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Active-Remote", token)
	resp, err := dacpClient.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("answered %s", resp.Status)
	}
	return nil
}

// dacpResolve finds the remote control of the sender whose DACP-ID is id, as host:port; a variable,
// for the tests.
var dacpResolve = avahiResolveDACP

// avahiResolveDACP asks avahi, on the system bus, where iTunes_Ctrl_<id> is: its IPv4 address, which
// needs no interface to reach, and its port. Any host on the network can announce that name, at any
// address, so one no sender could be at is not taken (dacpHost).
func avahiResolveDACP(ctx context.Context, id string) (string, error) {
	conn, err := dbus.Connect("unix:path="+busSocket, dbus.WithContext(ctx))
	if err != nil {
		return "", fmt.Errorf("system bus: %w", err)
	}
	defer conn.Close()
	const (
		ifUnspec    = int32(-1) // AVAHI_IF_UNSPEC
		protoUnspec = int32(-1) // AVAHI_PROTO_UNSPEC
		protoInet   = int32(0)  // AVAHI_PROTO_INET
	)
	var (
		iface, proto, aproto       int32
		name, typ, domain, srvHost string
		addr                       string
		port                       uint16
		txt                        [][]byte
		flags                      uint32
	)
	err = conn.Object("org.freedesktop.Avahi", "/").CallWithContext(ctx, "org.freedesktop.Avahi.Server.ResolveService", 0,
		ifUnspec, protoUnspec, "iTunes_Ctrl_"+id, "_dacp._tcp", "local", protoInet, uint32(0)).
		Store(&iface, &proto, &name, &typ, &domain, &srvHost, &aproto, &addr, &port, &txt, &flags)
	if err != nil {
		return "", err
	}
	return dacpHost(addr, port)
}

// dacpHost is the sender's remote control at addr and port as avahi gives them, as host:port, if a
// sender could be there (senderAddr).
func dacpHost(addr string, port uint16) (string, error) {
	a := senderAddr(addr)
	if !a.IsValid() || port == 0 {
		return "", fmt.Errorf("avahi gave no address a sender could be at: %q, port %d", addr, port)
	}
	return netip.AddrPortFrom(a, port).String(), nil
}

// clientAddr is addr, as a session (clip, disc) or avahi gives it, as an address, and the zero Addr if
// it is none: an IPv4 address written as IPv6 is taken as IPv4, and a zone (an interface's name, on a
// link-local address, which the address means only with) is left off, so the same client's address is
// the same however it was written.
func clientAddr(addr string) netip.Addr {
	a, err := netip.ParseAddr(addr)
	if err != nil {
		return netip.Addr{}
	}
	return a.Unmap().WithZone("")
}

// senderAddr is addr, as a session (clip) or avahi gives it (clientAddr), if a sender could be there,
// and the zero Addr otherwise. Any host on the network can name an address, and some are not a
// sender's: those netguard keeps the device's connections off (the device itself, by loopback or by
// one of its own addresses, which the kernel carries over loopback past the firewall; link-local; a
// group), the rest of 0.0.0.0/8, where no host is, and the broadcast address. A zone is left off: one
// on a global address got past AsSlice, and into the address dialed.
func senderAddr(addr string) netip.Addr {
	a := clientAddr(addr)
	if !a.IsValid() {
		return a
	}
	if netguard.Refused(a.AsSlice()) || (a.Is4() && (a.As4()[0] == 0 || a == netip.AddrFrom4([4]byte{255, 255, 255, 255}))) {
		return netip.Addr{}
	}
	return a
}
