package announce

import (
	"context"
	"log/slog"
	"net"
	"runtime"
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

	// lookAtMost is how soon after one look another may be asked for (LookNow).
	lookAtMost = 10 * time.Second

	// movedFor is how long a device whose address changed is said to have moved (Peer.Was).
	movedFor = 10 * time.Minute

	// mostAddresses of one record are kept, mostOthers other addresses answering to one name, and
	// mostHeard answers of one look: a flood of records on the network grows nothing without end.
	mostAddresses = 8
	mostOthers    = 4
	mostHeard     = 64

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
	// NoCalls is something that takes part in Nearest device and nothing else, and says so in its record
	// (callsKey): a bridge to another satellite system (kilroyma's t5ks-bridge) answers only /nearest.
	// Peers leaves it out, so no call, announcement, share or list offers it; AllPeers, which Nearest
	// device reads, keeps it. No TECHO5 device says it of itself.
	NoCalls bool

	// Addresses is every address its record carries that can be sent to; Address is the one used.
	Addresses []string
	// Seen is when a look last heard it.
	Seen time.Time
	// Others is the addresses another record answering to the same name in the last look gave that this
	// one is not at, sorted, at most mostOthers: two devices calling themselves one name. Was is the
	// address it was heard at before, when that changed in the last movedFor. Either can be something on
	// the network posing as the device, and a setup page about to hand it the house word says so
	// (feature/houseword).
	Others []string
	Was    string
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

// callsKey is the record's word for something that takes no calls, announcements or shares, only
// Nearest device's claims: "calls=0" (Peer.NoCalls). TECHO5's own devices never say it.
const callsKey = "calls="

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

// known is one device and when it was last heard from, and when it was last heard at another address.
type known struct {
	Peer
	at, moved time.Time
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
	all := AllPeers()
	out := all[:0]
	for _, p := range all {
		if !p.NoCalls {
			out = append(out, p)
		}
	}
	return out
}

// AllPeers is Peers with what takes part in Nearest device alone ("calls=0", Peer.NoCalls) kept in:
// Nearest device's list, and no other's.
func AllPeers() []Peer {
	peers.Lock()
	defer peers.Unlock()

	now := time.Now()
	out := make([]Peer, 0, len(peers.by))
	for _, k := range peers.by {
		p := k.Peer
		p.Addresses, p.Others = slices.Clone(p.Addresses), slices.Clone(p.Others)
		if now.Sub(k.moved) >= movedFor {
			p.Was = ""
		}
		out = append(out, p)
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
		case <-lookSoon:
		}
	}
}

// lookSoon is a look asked for before the next one is due (LookNow), and looked when the last one
// began.
var (
	lookSoon = make(chan struct{}, 1)
	looked   struct {
		sync.Mutex
		at time.Time
	}
)

// LookNow has the devices looked for now rather than at the next look, minutes away, and at most once
// in lookAtMost however often it is asked: a setup page about to add a new device to the house wants
// it listed within seconds of it being opened to join (feature/houseword).
func LookNow() {
	looked.Lock()
	defer looked.Unlock()
	if !looked.at.IsZero() && time.Since(looked.at) < lookAtMost {
		return
	}
	looked.at = time.Now() // asked for: the others asking before it begins ask for the same one
	select {
	case lookSoon <- struct{}{}:
	default:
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
		ifaces := metrics.MulticastInterfaces()
		if runtime.GOOS == "android" && len(ifaces) == 0 {
			if !pause(ctx, advertiseRetry) {
				return
			}
			continue
		}
		srv, err := zeroconf.RegisterProxy(label, service, domain, web.Port, label, addrs,
			text, ifaces)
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
	looked.Lock()
	looked.at = time.Now()
	looked.Unlock()
	found := make(chan *zeroconf.ServiceEntry, 16)
	var heard []Peer
	done := make(chan struct{})
	go func() {
		defer close(done)
		me := config.Get().Device.Name
		for e := range found {
			name := nameOf(e)
			if name == "" || strings.EqualFold(name, me) {
				continue // this device hears itself; it is not one of the others
			}
			addrs := addressesOf(e)
			if len(addrs) == 0 {
				continue
			}
			if len(heard) >= mostHeard {
				continue // read on, so the look is not held up, but keep no more
			}
			heard = append(heard, Peer{Name: name, Address: addrs[0], Addresses: addrs, Port: e.Port,
				NoMicrophone: !hearsOf(e), NoWord: !wordOf(e), NoCalls: !callsOf(e)})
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
	} else if runtime.GOOS == "android" {
		closeQuietly(found)
		<-done
		return
	}
	if err := zeroconf.Browse(look, service, domain, found, opts...); err != nil {
		slog.Warn("announce: looking for the other devices failed", "err", err)
		closeQuietly(found)
		<-done
		return
	}
	<-done
	keep(heard, time.Now())
}

// keep puts what a look heard in the list.
func keep(heard []Peer, now time.Time) {
	// One device answers more than once - two interfaces, or a record repeated as the browse runs - and
	// a peer listed twice is an announcement played twice in one room: the first answer to a name is
	// kept. A later one is the same record again, or another device calling itself that: the address it
	// is reached at, if that is not the first's, is one of the first's Others, and so is any other address
	// one of the two gives and the other does not. Sharing an address is no proof of being one device: a
	// record that lists another device's address beside its own, heard before or after that device's,
	// would otherwise pass for it. One
	// honest device is one record (zeroconf hands one entry per record a look), its IPv4 and IPv6
	// addresses in it together, so it never shows as two.
	var order []string
	byName := map[string]Peer{}
	for _, p := range heard {
		key := strings.ToLower(p.Name)
		first, ok := byName[key]
		if !ok {
			order = append(order, key)
			byName[key] = p
			continue
		}
		var other []string
		if p.Address != first.Address {
			other = append(other, p.Address)
		}
		for _, a := range p.Addresses {
			if !slices.Contains(first.Addresses, a) {
				other = append(other, a)
			}
		}
		for _, a := range first.Addresses {
			if a != first.Address && !slices.Contains(p.Addresses, a) {
				other = append(other, a)
			}
		}
		for _, a := range other {
			if len(first.Others) < mostOthers && !slices.Contains(first.Others, a) {
				first.Others = append(first.Others, a)
			}
		}
		byName[key] = first
	}

	peers.Lock()
	was := len(peers.by)
	if peers.by == nil {
		peers.by = map[string]known{}
	}
	for _, key := range order {
		p, k := byName[key], known{at: now}
		p.Seen = now
		slices.Sort(p.Others) // in no order of answering: the setup page polls on what it shows
		// Moved is the address it is reached at changing, not only every address: a record that lists
		// the old one beside a new one first still sends everything to the new one. Only to another of
		// the same kind: a device whose IPv4 address was not there yet as it started is reached over IPv6
		// for a look, and that is no move.
		if before, ok := peers.by[key]; ok {
			k.moved, p.Was = before.moved, before.Was
			if before.Address != "" && before.Address != p.Address && sameFamily(before.Address, p.Address) {
				k.moved, p.Was = now, before.Address
			}
		}
		k.Peer = p
		peers.by[key] = k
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
		slog.Info("announce: other devices in the house", "count", count, "answered_this_look", len(byName))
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

// callsOf is whether the entry's device takes calls, announcements and shares: yes unless its record
// says "calls=0".
func callsOf(e *zeroconf.ServiceEntry) bool {
	for _, t := range e.Text {
		if v, ok := strings.CutPrefix(t, callsKey); ok {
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
func HasWordNow(name string) { notOpenToJoin(name) }

// NotJoining notes that the device of that name turned an offer of the house word away as not open to
// join (its window closed): the setup page stops offering to add it until a look hears it say it is.
func NotJoining(name string) { notOpenToJoin(name) }

func notOpenToJoin(name string) {
	peers.Lock()
	defer peers.Unlock()
	if k, ok := peers.by[strings.ToLower(name)]; ok {
		k.NoWord = false
		peers.by[strings.ToLower(name)] = k
	}
}

// sameFamily is whether two addresses are both IPv4 or both IPv6.
func sameFamily(a, b string) bool {
	ia, ib := net.ParseIP(a), net.ParseIP(b)
	return ia != nil && ib != nil && (ia.To4() == nil) == (ib.To4() == nil)
}

// addressOf is the first routable address the entry carries, IPv4 for preference: an announcement
// goes to one address, not to whichever the resolver feels like.
func addressOf(e *zeroconf.ServiceEntry) string {
	if a := addressesOf(e); len(a) > 0 {
		return a[0]
	}
	return ""
}

// addressesOf is the routable addresses the entry carries, IPv4 first, at most mostAddresses.
func addressesOf(e *zeroconf.ServiceEntry) []string {
	var out []string
	for _, ips := range [][]net.IP{e.AddrIPv4, e.AddrIPv6} {
		for _, ip := range ips {
			if ip.IsGlobalUnicast() && len(out) < mostAddresses {
				out = append(out, ip.String())
			}
		}
	}
	return out
}

func pause(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}
