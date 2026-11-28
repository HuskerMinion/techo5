package announce

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/libp2p/zeroconf/v2"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/web"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/metrics"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/dnstext"
)

// Finding the other devices. They advertise themselves the same way they advertise everything else,
// over mDNS, and each one keeps the list it heard. Nothing central, nothing to configure, and a
// device that is switched off simply is not in the list.

const (
	service = "_techo5._tcp"
	domain  = "local."

	// browseFor is how long a look around takes, and browseEvery how often one happens.
	browseFor   = 3 * time.Second
	browseEvery = 2 * time.Minute

	// advertiseRetry is how long to wait before trying again, while the network is still coming up.
	advertiseRetry = 3 * time.Second

	// forgetAfter is how long a device may go unheard before it stops being one of the others. It is
	// several looks' worth: missing one is ordinary and missing three in a row is gone.
	forgetAfter = 3*browseEvery + browseFor
)

// Peer is another device in the house.
type Peer struct {
	Name    string
	Address string
	Port    int
	// NoMicrophone is a device that cannot hear (the Skylight Calendar): it takes no intercom call and
	// answers no wake word. It says so in its record (hearsKey); one on an older release says nothing
	// and is taken to hear, as every device before the Skylight did.
	NoMicrophone bool
	// NoWord is a device with no house word that has been opened to join a house, at the device, and
	// says so in its record (wordKey): one that can be added from another's setup page
	// (feature/houseword). The record is only what the
	// device says of itself, and anything on the network can say it: it decides what a setup page
	// offers, never what is trusted.
	NoWord bool
}

// Hears reports whether the device has microphones: whether it can be called, and can answer a wake word.
func (p Peer) Hears() bool { return !p.NoMicrophone }

// hearsKey is the record's word for a device without microphones, "hears=0". A device that hears
// leaves it out, as every release before it did.
const hearsKey = "hears="

// wordKey is the record's word for a device open to join a house, "word=0" (OpenToJoin). Any other
// device leaves it out, as every release before it did: one with no word that nobody has opened to
// join says nothing, so nothing on the network learns it would take a word.
// out, as every release before it did.
const wordKey = "word="

// OpenToJoin is whether this device has no house word and has been opened to join a house, at the
// device, for a few minutes: only then does its record say "word=0". feature/houseword sets it.
var OpenToJoin = func() bool { return false }

// recordText is the device's TXT record: its name, and what it cannot do or is open to.
func recordText(name string, hears, joining bool) []string {
	text := []string{"name=" + name}
	if !hears {
		text = append(text, hearsKey+"0")
	}
	if joining {
		text = append(text, wordKey+"0")
	}
	return text
}

// known is one device and when it was last heard from.
type known struct {
	Peer
	at time.Time
}

var peers struct {
	sync.Mutex
	// by lowercase name, so a device that answers twice in one look is still one device.
	by map[string]known
	// last is when a look last heard any other device at all, kept after they are forgotten: how long
	// a device that thinks it is alone has been deaf to the house (#751).
	last time.Time
}

// Peers is the other devices in the house.
func Peers() []Peer {
	peers.Lock()
	defer peers.Unlock()

	out := make([]Peer, 0, len(peers.by))
	for _, k := range peers.by {
		out = append(out, k.Peer)
	}
	// A stable order, so the log and the screen do not reshuffle the house every couple of minutes.
	slices.SortFunc(out, func(a, b Peer) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// LastHeard is when a look last heard any other device, zero if none ever has since the start: kept
// after they are all forgotten, so a device that finds itself alone can say since when (#751).
func LastHeard() time.Time {
	peers.Lock()
	defer peers.Unlock()
	return peers.last
}

// Run advertises this device and keeps the list of the others.
//
// The advertiser is started once however many times Run is called. Run is supervised and restarts
// on an error, and the advertiser outlives it — it stops with ctx, not with Run — so starting one
// per call stacked up a second and a third registration of the same device on the network.
func (f *Feature) Run(ctx context.Context) error {
	f.once.Do(func() { go f.advertise(ctx) })
	for {
		f.browse(ctx)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(browseEvery):
		}
	}
}

// advertise says this device is here, and says it again whenever its addresses change.
func (f *Feature) advertise(ctx context.Context) {
	name := config.Get().Device.Name
	for {
		ips := metrics.Addresses()
		if len(ips) == 0 {
			if !pause(ctx, advertiseRetry) {
				return
			}
			continue
		}
		addrs := make([]string, 0, len(ips))
		for _, ip := range ips {
			addrs = append(addrs, ip.String())
		}
		// The instance and host are each one DNS label; the name in full goes in the TXT record, which
		// is what a peer is known by (nameOf).
		label := layout.CutName(name, layout.LabelMax)
		joining := OpenToJoin()
		text := recordText(name, layout.HasMicrophone(), joining)
		srv, err := zeroconf.RegisterProxy(label, service, domain, web.Port, label, addrs,
			text, metrics.MulticastInterfaces())
		if err != nil {
			slog.Debug("announce: advertising failed", "err", err)
			if !pause(ctx, advertiseRetry) {
				return
			}
			continue
		}
		slog.Info("announce: advertising", "name", name, "port", web.Port)
		// Again when the addresses change, or when the device is opened to join a house or stops being:
		// the record says so.
		for metrics.AddressKey(metrics.Addresses()) == metrics.AddressKey(ips) && OpenToJoin() == joining {
			if !pause(ctx, advertiseRetry) {
				srv.Shutdown()
				return
			}
		}
		srv.Shutdown()
	}
}

// browse listens for the others and replaces the list with what it heard, so a device that has gone
// stops being one of them.
func (f *Feature) browse(ctx context.Context) {
	found := make(chan *zeroconf.ServiceEntry, 16)
	var heard []Peer
	done := make(chan struct{})
	seen := map[string]bool{}
	go func() {
		defer close(done)
		me := config.Get().Device.Name
		for e := range found {
			name := nameOf(e)
			if name == "" || strings.EqualFold(name, me) {
				continue // this device hears itself; it is not one of the others
			}
			addr := addressOf(e)
			if addr == "" {
				continue
			}
			// One device answers more than once - two interfaces, or a record repeated as the
			// browse runs - and a peer listed twice is an announcement played twice in one room.
			if seen[strings.ToLower(name)] {
				continue
			}
			seen[strings.ToLower(name)] = true
			heard = append(heard, Peer{Name: name, Address: addr, Port: e.Port, NoMicrophone: !hearsOf(e), NoWord: !wordOf(e)})
		}
	}()

	look, cancel := context.WithTimeout(ctx, browseFor)
	defer cancel()
	// Browse owns the channel: it blocks until the look ends and closes it on the way out. Closing it
	// here as well is a second close, which panics, and the panic landed before the list below was
	// ever assigned — so every device decided it was the only one in the house and played its own
	// announcements to itself. The supervisor caught it and restarted the feature every few seconds,
	// which is why nothing looked broken from outside.
	var opts []zeroconf.ClientOption
	if ifaces := metrics.MulticastInterfaces(); len(ifaces) > 0 {
		opts = append(opts, zeroconf.SelectIfaces(ifaces))
	}
	if err := zeroconf.Browse(look, service, domain, found, opts...); err != nil {
		slog.Warn("announce: looking for the other devices failed", "err", err)
		closeQuietly(found)
		<-done
		return
	}
	<-done

	now := time.Now()
	peers.Lock()
	was := len(peers.by)
	if peers.by == nil {
		peers.by = map[string]known{}
	}
	for _, p := range heard {
		peers.by[strings.ToLower(p.Name)] = known{Peer: p, at: now}
	}
	if len(heard) > 0 {
		peers.last = now
	}
	// A device is forgotten only after it has missed several looks in a row, not after one. A look
	// lasts three seconds and a device that is busy, or whose answer is lost the way multicast loses
	// things, misses one now and then: dropping it for that made the house flap between one device
	// and two, and an announcement sent in the gap quietly did not reach it.
	for name, k := range peers.by {
		if now.Sub(k.at) > forgetAfter {
			delete(peers.by, name)
			slog.Info("announce: a device has gone quiet", "name", k.Name, "silent_for", now.Sub(k.at).Round(time.Second))
		}
	}
	count := len(peers.by)
	peers.Unlock()

	if count != was {
		slog.Info("announce: other devices in the house", "count", count, "answered_this_look", len(heard))
	}
}

// closeQuietly closes a channel that may already be closed.
//
// It is only for the failing Browse above. Browse closes the channel when it got far enough to own
// it and leaves it open when it did not — a socket it could not bind — and which of those happened
// is not visible from out here. Leaving it open strands the goroutine reading it; closing it blind
// is the panic this whole feature was losing itself to.
func closeQuietly(ch chan *zeroconf.ServiceEntry) {
	defer func() { _ = recover() }()
	close(ch)
}

// nameOf is the device's name as its owner typed it. The record and the instance name arrive escaped
// the way a DNS zone file writes them (a "ü" as \195\188), so they are decoded first; left as they
// were, the Call list showed the escapes, and a call or a Drop In asked for by the real name found
// nobody.
func nameOf(e *zeroconf.ServiceEntry) string {
	for _, t := range e.Text {
		if v, ok := strings.CutPrefix(t, "name="); ok {
			return dnstext.Unescape(v)
		}
	}
	return dnstext.Unescape(e.Instance)
}

// hearsOf is whether the entry's device has microphones: yes unless its record says "hears=0".
func hearsOf(e *zeroconf.ServiceEntry) bool {
	for _, t := range e.Text {
		if v, ok := strings.CutPrefix(t, hearsKey); ok {
			return v != "0"
		}
	}
	return true
}

// wordOf is whether the entry's device has a house word: yes unless its record says "word=0".
func wordOf(e *zeroconf.ServiceEntry) bool {
	for _, t := range e.Text {
		if v, ok := strings.CutPrefix(t, wordKey); ok {
			return v != "0"
		}
	}
	return true
}

// HasWordNow notes that the device of that name has a house word now, the moment this one has handed it
// one (feature/houseword), rather than at the next look around, minutes later: the setup page stops
// offering to add it.
func HasWordNow(name string) {
	peers.Lock()
	defer peers.Unlock()
	if k, ok := peers.by[strings.ToLower(name)]; ok {
		k.NoWord = false
		peers.by[strings.ToLower(name)] = k
	}
}

// addressOf is the first routable address the entry carries, IPv4 for preference: an announcement
// goes to one address, not to whichever the resolver feels like.
func addressOf(e *zeroconf.ServiceEntry) string {
	for _, ip := range e.AddrIPv4 {
		if ip.IsGlobalUnicast() {
			return ip.String()
		}
	}
	for _, ip := range e.AddrIPv6 {
		if ip.IsGlobalUnicast() {
			return ip.String()
		}
	}
	return ""
}

func pause(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}
