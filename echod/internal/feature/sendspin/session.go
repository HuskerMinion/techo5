package sendspin

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Sendspin/sendspin-go/pkg/protocol"
	ssync "github.com/Sendspin/sendspin-go/pkg/sync"
	"github.com/gorilla/websocket"

	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
)

// Clock sync runs in bursts, matching the reference player. A round that spent longer in the network
// says less about the offset, so the best of eight is used and the rest thrown away: measured on device,
// single rounds let one at rtt=3.09 s into the filter.
const (
	syncEvery   = 10 * time.Second
	syncBurst   = 8
	syncTimeout = 500 * time.Millisecond
)

// changeGrace is how long a stream's end is held back before the room is told nothing is playing. The
// server ends one stream and starts the next a moment later, and a skip that flashed the clock on the way
// through was worse than the wait: if the next stream starts inside this window, it takes the room, and
// the held-back release no longer matches and does nothing.
const changeGrace = 2 * time.Second

// protocolVersion: the library exports no constant and does not default it. Zero is refused.
const protocolVersion = 1

// session is one server's hold on this room. The server dials us, so there is no reconnect here.
type session struct {
	client *protocol.Client
	clock  *ssync.ClockSync
	out    *out
	bg     *speaker.Arbiter
	report func(string)

	// dec is non-nil exactly while a stream is running.
	dec    decoder
	chunks int

	// lastTS is the newest chunk's timestamp, kept to measure what a new stream overlaps, and
	// played says this connection has had one: the first stream of a connection follows nothing.
	lastTS int64
	played bool
	opened bool

	// muted and level are the device's own mute and level, as the player last applied them, whoever
	// changed them: Music Assistant, Home Assistant, a button or a voice request. They are atomics
	// because the hooks that set them run on whoever made the change.
	muted atomic.Bool
	level atomic.Int32

	// changed hands a change of level or mute to the session's own sender (tell), so the network write
	// is never made on the caller's goroutine: a button press or a night volume change is not held up
	// by a slow link. It holds one: a burst of changes sends only the newest.
	changed chan struct{}

	// clocked is set once the clock filter has been fed its first round, and stays set: available in
	// client/state. fed is when the newest round went in, which the output reads to know the clock is
	// worth correcting against.
	clocked atomic.Bool
	fed     fed

	// meta is the track the server last described, and what a message that only changes part of it
	// is merged onto.
	meta metadata

	// next is metadata waiting for its time, and due fires when that comes. Both are the session
	// goroutine's only; see noticed.
	next *protocol.MetadataState
	due  <-chan time.Time

	// claim is this session's hold on the room's now-playing state, given back when it is done. It is
	// what stops a session that is finishing from clearing what the next one has just set.
	claim uint64

	// takes is what the server says it will take from the controller role, so a button the server
	// would ignore is not pressed. It is written once, on the read loop, and read from whoever asks.
	takes atomic.Value // map[string]bool

	// asked is the last transport this session sent, which is how a pause is told from a stop: the
	// server says "stopped" for both, and one of them was asked for by the room. It is written from
	// whoever asked - the touch driver, or Home Assistant's read loop - and read on the session's own,
	// so it is an atomic like every other field here that two goroutines can reach.
	asked atomic.Value // string

	// releaseAsked is a stop the room asked for, handed to the session's own goroutine, because the
	// claim is this session's alone and a release has to be taken where it is made. A server that has
	// already ended its stream answers a stop with nothing at all, so a release waiting to be told what
	// it already knew left the room held until the connection dropped.
	releaseAsked chan struct{}

	// stopAsked is a stop that arrived while a stream was still being decoded. The claim is not given up
	// until that stream ends, or what is already buffered goes on playing with nothing holding the room;
	// see stopRelease and ended. Written and read on the session's own goroutine only.
	stopAsked bool

	// picture counts the pictures made current, so one still being decoded is dropped once a newer
	// one is current.
	picture atomic.Uint64

	// pending is the picture waiting for its time, and parts the one coming in parts on the encrypted
	// wire. Both are the session goroutine's only; see artwork.go.
	pending *time.Timer
	parts   assembly

	// art is the picture waiting to be decoded (show): next, made current as picture n (0 for none),
	// and busy while one is being decoded.
	art struct {
		mu   sync.Mutex
		next []byte
		n    uint64
		busy bool
	}

	// encrypted is a connection over the encrypted wire, to a server written to the 1.0 specification.
	encrypted bool

	// live is false once this connection is finished. The media player outlives the session and keeps
	// the transport hook, so anything asked after that is dropped rather than written to a dead client.
	live atomic.Bool
}

func newSession(conn *websocket.Conn, o *out, bg *speaker.Arbiter, name string, report func(string)) *session {
	offered := make([]protocol.AudioFormat, 0, len(formats()))
	for _, f := range formats() {
		offered = append(offered, protocol.AudioFormat{
			Codec: f.Codec, Channels: f.Channels, SampleRate: f.SampleRate, BitDepth: f.BitDepth,
		})
	}
	mac, _ := layout.FactoryMAC()

	// Nothing is activated that is not claimed here. Metadata is claimed so the room can say what it is
	// playing, and the controller role so the room can ask for the track's own controls: next,
	// previous, play and pause are the server's to carry out, and both the screen and Home Assistant
	// reach them through this. A device with a screen also claims artwork, for the track's picture.
	roles := []string{"player@v1", "metadata@v1", "controller@v1"}
	var artwork *protocol.ArtworkV1Support
	if home.HasScreen() {
		roles = append(roles, "artwork@v1")
		artwork = &protocol.ArtworkV1Support{Channels: []protocol.ArtworkChannel{{
			Source: "album", Format: "jpeg", MediaWidth: artworkSide, MediaHeight: artworkSide,
		}}}
	}

	client := protocol.NewClientFromConn(protocol.Config{
		Name: name,

		Version: protocolVersion,

		SupportedRoles:   roles,
		ArtworkV1Support: artwork,

		// The factory mac: survives a reinstall, a rename and a new address. An encrypted session
		// swaps it for the device's key (secure.Bridge), and this hello goes out as it is only to a
		// server from before encryption, which knows the device by its mac: the key would make it a
		// new player there, as it is to an encrypted server. Which one a server sees is kept steady
		// in encrypt.go instead (#721).
		ClientID: mac,
		DeviceInfo: protocol.DeviceInfo{
			ProductName:     layout.Model,
			Manufacturer:    layout.Manufacturer,
			SoftwareVersion: layout.Version,
		},
		PlayerV1Support: protocol.PlayerV1Support{
			SupportedFormats:  offered,
			BufferCapacity:    bufferCapacity,
			SupportedCommands: []string{"volume", "mute"},
		},
	}, conn)

	return &session{client: client, clock: ssync.NewClockSync(), out: o, bg: bg, report: report,
		releaseAsked: make(chan struct{}, 1), changed: make(chan struct{}, 1)}
}

// bufferCapacity caps how far ahead the server may send, which is the stall the room can ride out. The
// spec counts bytes and carries one number for every format, so it is sized for the widest we offer:
// every codec then gets the same cushion, bounded by the server's 30 s cap rather than by bytes.
const bufferSeconds = 30

const bufferCapacity = bufferSeconds * speaker.Rate * speaker.Channels * speaker.Bits / 8

// run drives the connection until it closes or ctx ends.
func (s *session) run(ctx context.Context) error {
	defer s.finish()

	if err := s.client.Start(); err != nil {
		return fmt.Errorf("%w: %v", errNotStarted, err)
	}
	s.live.Store(true)

	// The media player is a singleton and outlives this session, so the listener has to come off with
	// the connection: one left behind pins this whole session - client, socket, decoder, output - for
	// the life of the daemon, and every reconnect adds another. `live` still says whether writing to
	// this one is worth anything, because Emit copies the listener list before it runs them, so a call
	// can arrive after the cancel.
	cancelTransport := media.Get().OnTransport.Listen(s.asks)
	defer cancelTransport()
	// The same goes for the level. Without this the server only heard of a level it had set itself, so
	// a change from Home Assistant, the buttons or a voice request left Music Assistant's slider where
	// it was (techo5-athena#3).
	p := media.Get()
	s.level.Store(int32(p.Volume()))
	s.muted.Store(p.Muted())
	cancelLevel := p.OnLevel.Listen(s.levelMoved)
	defer cancelLevel()
	cancelMute := p.OnMute.Listen(s.muteMoved)
	defer cancelMute()
	safe.Go("sendspin state", func() { s.tell(ctx) })

	// A picture left from an earlier connection is not this server's: it sends its own current one
	// as soon as the artwork stream starts.
	s.unpictured()
	// The first client/state goes now, saying not available, rather than after the first clock round:
	// aiosendspin calls a client that has not sent one within 5 s non-compliant, and a burst over a
	// slow link can take most of that.
	s.reported()
	s.out.use(s.clock, &s.fed)
	safe.Go("sendspin clock", func() { s.synced(ctx) })

	for {
		select {
		case <-ctx.Done():
			s.leave(ctx)
			return nil

		case <-s.client.Done():
			return nil

		case start, ok := <-s.client.StreamStart:
			if !ok {
				return nil
			}
			s.began(start)

		// Music Assistant ends the stream instead, but the spec has this for seeks and other servers
		// may use it. A clear names the roles it is for, and only the player's is audio.
		case clear := <-s.client.StreamClear:
			if names(clear.Roles, "player") {
				s.cleared()
			}

		// An end names its roles too, and Music Assistant ends the artwork stream on its own: taken
		// for the player's, that stopped the music along with the picture.
		case end := <-s.client.StreamEnd:
			if names(end.Roles, "artwork") {
				s.unpictured()
			}
			if !names(end.Roles, "player") {
				continue
			}
			late, dropped := s.out.misses()
			slog.Info("sendspin stream end", "queued_ms", s.out.queuedMs(), "late", late, "dropped", dropped)
			s.ended()

		case chunk, ok := <-s.client.AudioChunks:
			if !ok {
				return nil
			}
			s.heard(chunk)

		case cmd := <-s.client.ControlMsgs:
			s.told(cmd)

		case g := <-s.client.GroupUpdate:
			s.grouped(g)

		// A stop the room asked for: the room gives its hold back here, at once, rather than waiting for
		// the server to report a stop it has already made. A stream still being decoded is different —
		// what is buffered would go on playing with nothing holding the room — so the release waits for
		// that stream to end. See asks, stopRelease and releaseNow.
		case <-s.releaseAsked:
			if s.stopRelease() {
				s.releaseNow()
			}

		case st := <-s.client.ServerState:
			s.noticed(st)

		case <-s.due:
			next := s.next
			s.next, s.due = nil, nil
			s.described(next)

		// Drained whether or not artwork was claimed: an undrained channel blocks the reader.
		case a := <-s.client.ArtworkChunks:
			s.pictured(a)
		}
	}
}

// began builds the decoder for the negotiated format and takes the speaker.
func (s *session) began(start protocol.StreamStart) {
	if start.Player == nil {
		return
	}
	p := start.Player

	// FLAC arrives as bare frames; what makes them a stream is this.
	header, err := base64.StdEncoding.DecodeString(p.CodecHeader)
	if err != nil {
		slog.Error("sendspin codec header", "codec", p.Codec, "err", err)
		return
	}

	dec, err := decoderFor(p.Codec, p.SampleRate, p.Channels, p.BitDepth, header)
	if err != nil {
		slog.Error("sendspin cannot play what was offered", "codec", p.Codec,
			"rate", p.SampleRate, "ch", p.Channels, "bits", p.BitDepth, "err", err)
		return
	}
	if err := s.out.open(p.SampleRate, p.Channels, p.BitDepth); err != nil {
		slog.Error("sendspin", "err", err)
		return
	}

	first := s.dec == nil
	if !first {
		s.dec.close()
	}
	s.dec = dec
	// A stop that was waiting on the stream just replaced is not waiting on this one: it was asked of
	// the track the new stream replaces, and letting it release this stream's claim would give the room
	// up while the new track plays.
	s.stopAsked = false
	s.opened = true
	if first {
		s.bg.Took(s.out)
		// Somebody else's stream, which is what the screen says the room is playing rather than what
		// this player chose. Taken here rather than at the top: a stream whose codec we do not offer
		// returns above, and a claim taken for it would have the room showing a track that was never
		// heard until the server gets round to ending it.
		s.claim = media.Get().External()
		s.report(statePlaying)
	}
	slog.Info("sendspin stream", "codec", p.Codec, "rate", p.SampleRate, "ch", p.Channels, "bits", p.BitDepth)
}

// cleared drops what has not been heard, both what is still coded and what is queued. It says nothing
// about the room: a clear is a seek, and the stream carries on after it.
func (s *session) cleared() {
	drained := 0
	for {
		select {
		case <-s.client.AudioChunks:
			drained++
		default:
			slog.Info("sendspin clear", "undecoded", drained, "queued_ms", s.out.queuedMs())
			s.out.flush()
			return
		}
	}
}

// askedFor is the last transport the room asked for, empty when it has not asked anything.
func (s *session) askedFor() string {
	v, _ := s.asked.Load().(string)
	return v
}

// grouped only reports, and says what the stream is doing so the room's controls can match it. Stopping
// is stream/end's job, which the server sends on stop as well as on skip and seek. Fields are deltas, so
// an absent state means unchanged.
func (s *session) grouped(g protocol.GroupUpdate) {
	// Said out loud, because it is what a group looks like on the wire and it does not mean what it looks
	// like it means: Music Assistant puts every player in a group, names the room's own one nothing, and
	// names a house when there is one. See home.leaveWith, which is what actually decides.
	if g.GroupID != nil {
		name := ""
		if g.GroupName != nil {
			name = *g.GroupName
		}
		slog.Debug("sendspin group", "id", *g.GroupID, "name", name)
	}
	if g.PlaybackState == nil {
		return
	}
	state := *g.PlaybackState
	switch {
	case state == "playing":
		// The server is playing, so nothing is held any more.
		s.asked.Store("")
		media.Get().RemoteState(state)
	case state == "paused":
		// Paused on the server's side too: the room keeps the track and offers play.
		s.asked.Store("pause")
		media.Get().RemoteState(state)
	case state == "stopped":
		// A stop, even straight after a pause asked for here. Music Assistant does not pause a
		// Sendspin stream: it ends it, clears the track and lets the output go, and it resumes only a
		// player it sees as stopped - one it sees as paused is sent a plain "unpause" that nothing
		// here can act on, and the room says playing in silence. So the room says stopped, and play
		// from Music Assistant or Home Assistant starts the queue again where it was.
		//
		// A stop from the server while it was playing, that nobody here asked for, is Music
		// Assistant's own pause as often as a stop, and it is said as a pause first. Music Assistant
		// keeps the place in the track when this player goes from playing to paused to stopped, as
		// it does after a pause from the screen, and starts the track over when it goes straight
		// from playing to stopped. Seen on a Show 5 against Music Assistant, not taken from its
		// documents.
		//
		// And the track stays on the screen with play on it, as after a pause from the screen. A stop
		// looks the same from here, so the page has a Done that ends it and goes home.
		//
		// Unless this player has something of its own in the room, which is the one case where a remote
		// stopping means something else. Music Assistant gives the room up when a station here takes it,
		// and a hold taken from that would put its track back on the page — with play offered — the
		// moment the station ends. Found on the device: the footer said "♪ paused" over an idle clock,
		// and the hold had been taken in the two seconds between that station starting and the room
		// leaving the group, after the leave's own ForgetHeld had already run.
		if playing, paused := media.Get().Playing(); !playing && !paused {
			if playing, _ := media.Get().RemotePlaying(); playing && s.askedFor() != "pause" {
				media.Get().HoldRemote()
				media.Get().RemoteState("paused")
				// Or its queue was emptied, which looks the same from here; Home Assistant can say.
				home.CheckEmptied()
			}
		}
		s.asked.Store("")
		media.Get().RemoteState(state)
		s.releaseSoon()
	}
	slog.Info("sendspin group", "state", state, "queued_ms", s.out.queuedMs())
}

// ended drops what is held: the spec has stream/end stop output and clear buffers, and the server sends
// it on stop, skip and seek. A track running into the next one keeps the stream and says nothing.
func (s *session) ended() {
	if s.dec == nil {
		s.releaseSoon()
		return
	}
	s.dec.close()
	s.dec = nil
	s.cleared()
	s.out.close()
	s.bg.Gave(s.out)
	s.report(stateJoined)
	// A stop that arrived while this stream was still arriving goes back now rather than after the grace
	// a skip needs: there is no handover coming, so the two seconds the grace buys would only show a
	// stopped track to somebody who has already pressed stop.
	if s.stopAsked {
		s.stopAsked = false
		s.releaseNow()
		return
	}
	s.releaseSoon()
}

// releaseSoon gives the room back when a stream ends inside a live session. A stream's end is what a
// skip and a pause both look like from here, so the release is held back far enough that a skip does not
// flash the clock on the way through: if the next stream starts inside that window it takes the room with
// a newer claim, and the held-back release no longer matches and does nothing.
func (s *session) releaseSoon() { s.release(false) }

// releaseNow gives the room back at once, because nothing is coming to take it. Two things are that: a
// stop the room asked for itself, and the connection going, which is why the run loop and finish share
// this. The grace releaseSoon waits is for a handover, and neither of these is one - held back, a stop
// somebody pressed showed them a stopped track for two seconds after they pressed it.
func (s *session) releaseNow() { s.release(true) }

// askRelease hands a stop to the session's own goroutine, the only one that writes the claim. It never
// blocks: a second ask while one is pending is the same ask, and the run loop is not waiting on this
// goroutine for anything. What the run loop does with it is stopRelease's, which is where a stream still
// arriving is told from a room with nothing left to hold.
func (s *session) askRelease() {
	select {
	case s.releaseAsked <- struct{}{}:
	default:
	}
}

// stopRelease is what a stop asks for: whether the room goes back now, or is remembered for the stream
// still being decoded to end. With nothing decoding there is nothing to leave held, and the release is
// immediate. With a stream arriving, the claim is kept until that stream's own end: giving it up now
// leaves what is already buffered playing on with the room showing nothing and no Stop row left to press,
// and ended gives it back at once rather than after the grace when the ask was a stop.
func (s *session) stopRelease() bool {
	if s.dec != nil {
		s.stopAsked = true
		return false
	}
	return true
}

// released is what an end gives up: the claim, and how long the release is held for. Zero means nothing
// goes back. A pause the room asked for keeps the room - the track stays on the screen with play
// offered, which is how a stop has always been kept here, and the server has no word for a pause that
// keeps the track - and only the connection going overrides that. It touches nothing, so what a skip, a
// pause and a disconnect each mean is decided in one place rather than in whichever way the connection
// happened to end.
func (s *session) released(now bool) (claim uint64, after time.Duration) {
	if s.claim == 0 {
		return 0, 0
	}
	if !now && s.askedFor() == "pause" {
		return 0, 0
	}
	if now {
		return s.claim, 0
	}
	return s.claim, changeGrace
}

// release acts on it. The claim goes either way, so a newer claim that arrived in between is the one that
// stands: LetGo only gives back what the caller still holds.
func (s *session) release(now bool) {
	c, after := s.released(now)
	if c == 0 {
		return
	}
	s.claim = 0
	if after == 0 {
		media.Get().LetGo(c)
		return
	}
	time.AfterFunc(after, func() { media.Get().LetGo(c) })
}

// heard plays a chunk as it arrives.
func (s *session) heard(chunk protocol.AudioChunk) {
	if s.dec == nil {
		return
	}

	pcm, err := s.dec.decode(chunk.Data)
	if err != nil {
		slog.Warn("sendspin decode", "err", err)
		return
	}
	// A frame can span chunks, and the one that did not finish it carries no audio of its own.
	if len(pcm) == 0 {
		return
	}
	s.out.write(chunk.Timestamp, pcm)

	// A new stream's first chunk against the outgoing one's last says whether the server means it to
	// follow on or to replace what is still queued. Both look the same at stream/end.
	if s.opened {
		s.opened = false
		slog.Info("sendspin stream first chunk", s.firstChunk(chunk.Timestamp, s.clock.ServerMicrosNow())...)
	}
	s.lastTS, s.played = chunk.Timestamp, true

	// lead_ms is when the server wanted this played, against now. We play on arrival instead, so it is
	// also how far behind the intended point the room is running.
	if s.chunks++; s.chunks%250 == 0 {
		late, dropped := s.out.misses()
		drift, corrected := s.out.drifting()
		slog.Info("sendspin ahead",
			"queued_ms", s.out.queuedMs(),
			"undecoded", len(s.client.AudioChunks),
			"lead_ms", (chunk.Timestamp-s.clock.ServerMicrosNow())/1000,
			"late", late,
			"dropped", dropped,
			"drift_ms", drift*1000/speaker.Rate,
			"corrected", corrected)
	}
}

// firstChunk is what the log says of a new stream's first chunk, at ts with the server's clock at now. It
// is measured against the outgoing stream's last chunk only when this connection has had one. A session
// starts with lastTS at zero, and the first stream of every connection read as following one that ended
// when the server's clock started: prev_last_lead_ms was the server's uptime, negative, and overlap_ms
// with it (techo5-dot#138, -2111850806 against a Music Assistant up 24 days).
func (s *session) firstChunk(ts, now int64) []any {
	attrs := []any{"lead_ms", (ts - now) / 1000}
	if s.played {
		attrs = append(attrs,
			"prev_last_lead_ms", (s.lastTS-now)/1000,
			"overlap_ms", (s.lastTS-ts)/1000)
	}
	return append(attrs, "queued_ms", s.out.queuedMs())
}

// noticed takes what the server says about the track, and which commands the controller role may send.
// The track's picture comes as artwork, not here, so the rest of the message is not this device's to
// act on.
func (s *session) noticed(st protocol.ServerStateMessage) {
	if st.Controller != nil {
		s.took(st.Controller)
	}
	if st.Metadata == nil {
		return
	}
	// A 1.0 server names the next track up to 20 seconds before it starts, with the time it does. Until
	// then the current one plays on; whatever the server says meanwhile takes the place of what waits.
	s.next, s.due = nil, nil
	wait := time.Duration(st.Metadata.Timestamp-s.clock.ServerMicrosNow()) * time.Microsecond
	if s.encrypted && wait > 0 && wait < artworkLead {
		s.next, s.due = st.Metadata, time.After(wait)
		return
	}
	s.described(st.Metadata)
}

// described makes m what is playing.
func (s *session) described(m *protocol.MetadataState) {
	changed := s.meta.merge(m)
	s.progress(m)
	if !changed {
		return
	}
	media.Get().ExternalTrack(s.meta.title, s.meta.artist, s.meta.album)
	slog.Info("sendspin now playing",
		"title", s.meta.title, "artist", s.meta.artist, "album", s.meta.album)
}

// progress records how far into the track the server says it is, for what is shown in time with it
// (the lyrics). The server's timestamp is its own clock's, put on this device's here.
func (s *session) progress(m *protocol.MetadataState) {
	if !m.HasField("progress") {
		return
	}
	if m.Progress == nil {
		media.ClearPosition()
		return
	}
	at := time.Now()
	if m.Timestamp > 0 {
		at = at.Add(-time.Duration(s.clock.ServerMicrosNow()-m.Timestamp) * time.Microsecond)
	}
	media.SetPosition(media.Position{
		Title: s.meta.title,
		At:    at,
		Pos:   time.Duration(m.Progress.TrackProgress) * time.Millisecond,
		Dur:   time.Duration(m.Progress.TrackDuration) * time.Millisecond,
		Rate:  float64(m.Progress.PlaybackSpeed) / 1000,
	})
	if m.Progress.TrackDuration == 0 {
		// Record the live flag on the stored track when progress arrives after metadata.
		media.Get().TrackLive()
	}
}

// took records what the controller role may ask the server for. The server decides whether to act on a
// command, so a command it does not list is a button that would do nothing.
func (s *session) took(c *protocol.ControllerState) {
	takes := make(map[string]bool, len(c.SupportedCommands))
	for _, name := range c.SupportedCommands {
		takes[name] = true
	}
	s.takes.Store(takes)
	slog.Info("sendspin controller", "commands", c.SupportedCommands)
}

// asks carries a track's own controls to the server. It runs on whatever asked — a tap on the screen, a
// button in Home Assistant — so it does no more than write one message.
func (s *session) asks(t media.Transport) {
	if !s.live.Load() {
		return
	}
	name := t.Command()
	if name == "" {
		return
	}
	if takes, ok := s.takes.Load().(map[string]bool); ok && !takes[name] {
		// A server that will not take a stop will take a pause, and a pause is the same request read
		// kindly: somebody standing at the screen pressing Stop wants the room quiet, and a pause is
		// the closest this server offers to that. Asking for nothing at all is what the row used to do.
		if name == "stop" && takes["pause"] {
			name = "pause"
		} else {
			// At Info, not Debug: a Next that does nothing is a question people ask (#521), and the
			// diagnostics bundle should say that the server did not list it, and what it did list.
			slog.Info("sendspin transport: the server does not take this command", "command", name, "takes", slices.Sorted(maps.Keys(takes)))
			return
		}
	}
	s.asked.Store(name)
	switch name {
	case "pause":
		// The server reports a pause as a stop, and Music Assistant clears the track with it, so the
		// track is kept for the screen here: the page stays, and its button offers play.
		media.Get().HoldRemote()
		media.Get().RemoteState("paused")
	case "play", "next", "previous":
		// Nothing is said until the server says it: a play the server ignores used to leave the room
		// and Home Assistant saying playing with no sound.
	case "stop":
		// The opposite of a pause: the room is not playing, and saying so here keeps the screen from
		// offering play for a track that is on its way out while the release is held back.
		media.Get().RemoteState("stopped")
		// And the hold goes back on this request rather than on the server's answer to it. Music
		// Assistant has usually ended the stream already - that is what a pause on its side is - and it
		// sends only what changes, so it answers a stop with silence and the room stayed held, showing a
		// track nobody could get rid of, until the connection dropped.
		s.askRelease()
	}
	payload := map[string]any{
		"controller": map[string]any{"command": name},
	}
	if err := s.client.Send("client/command", payload); err != nil {
		slog.Warn("sendspin transport", "command", name, "err", err)
		return
	}
	slog.Info("sendspin transport", "command", name)
}

func (s *session) told(cmd protocol.PlayerCommand) {
	switch cmd.Command {
	case "volume":
		s.out.setVolume(cmd.Volume)
	case "mute":
		s.out.setMuted(cmd.Mute)
	}
	s.reported()
}

// reported echoes what took effect. The server has no other way to learn a command landed, and the
// protocol carries no position, so this is the whole of what we say back.
//
// It goes out as its own client/state rather than through SendState, because sendspin-go v1.8.2's
// PlayerState has no timing fields and the spec has made them required: Music Assistant's aiosendspin
// logs a player without them as legacy ("omitted required player timing fields") and can be set to
// refuse one. The delay is sent under both names it has had: static_delay_ms in aiosendspin 9.1.1,
// the newest release, and output_delay_ms since the spec renamed it (spec PR #164, in aiosendspin's
// main branch but not yet released). A server ignores a field it does not know.
//
// The delay reported is 0 and the command to set it is not offered. It is for a chain beyond the
// device's own port, which a Show does not have; its own latency is compensated here (out.position), as
// the spec asks. And it can only move a player earlier, so it could never hold a room back. The room's
// own Sendspin delay setting does that, locally (out.setDelay): were it reported too, the server would
// send the audio that much earlier and cancel it.
//
// available is false until the clock filter has had its first round, which is all the spec asks of it
// (time filter count >= 1): before that the player has no offset at all to schedule against. The clock
// loop says it again once it has (noteClock).
func (s *session) reported() {
	s.state(int(s.level.Load()))
}

// levelMoved and muteMoved note what the player has just applied and wake the sender. The step comes
// from the hook rather than the settings, which are saved only after the hook has run.
func (s *session) levelMoved(step int) {
	s.level.Store(int32(step))
	s.poke()
}

func (s *session) muteMoved(muted bool) {
	s.muted.Store(muted)
	s.poke()
}

func (s *session) poke() {
	if !s.live.Load() {
		return
	}
	select {
	case s.changed <- struct{}{}:
	default: // one is waiting already, and it sends the newest
	}
}

// tell sends the newest level and mute each time one changes, until the connection ends.
func (s *session) tell(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.client.Done():
			return
		case <-s.changed:
			s.state(int(s.level.Load()))
		}
	}
}

// state sends client/state with the level at step, of speaker.VolumeSteps.
func (s *session) state(step int) {
	available := s.clocked.Load()
	if err := s.client.Send("client/state", s.stateFor(available, step)); err != nil {
		slog.Debug("sendspin client state", "err", err)
	}
}

// stateFor is client/state as the server's wire has it. An encrypted server is one written to the 1.0
// specification: the commands and the artwork channels are said here rather than in the hello (the
// bridge takes them out of it), and player.state and static_delay_ms are gone. A server from before
// encryption still reads those.
func (s *session) stateFor(available bool, step int) clientState {
	p := playerState{
		Volume:             stepToPercent(step),
		Muted:              s.muted.Load(),
		OutputDelayMs:      0,
		RequiredLeadTimeMs: requiredLeadTimeMs,
		MinBufferMs:        minBufferMs,
	}
	if !s.encrypted {
		zero := 0
		p.State, p.StaticDelayMs = "error", &zero
		if available {
			p.State = "synchronized"
		}
		return clientState{Available: available, Player: p}
	}
	p.SupportedCommands = []string{"volume", "mute"}
	st := clientState{Available: available, Player: p}
	if home.HasScreen() {
		st.Artwork = &artworkState{Channels: []artworkChannel{{
			Source: "album", Format: "jpeg", Width: artworkSide, Height: artworkSide,
		}}}
	}
	return st
}

// What the player asks the server for, in the spec's client/state terms. Not measured: the output
// latency (Player.Latency, at most a full ring: 64 ms on a Show 5 or a Spot, about 85 on a Dot) and a decoder
// starting from cold sit well inside the lead, and the buffer is Wi-Fi jitter with room to spare. The
// room can hold 30 s (bufferSeconds), so these are floors, not caps.
const (
	requiredLeadTimeMs = 300
	minBufferMs        = 200
)

// clientState and playerState are the library's ClientStateMessage and PlayerState without its
// omitempty, which leaves out a false muted and a zero volume. A player that lists the volume and mute
// commands has to say both every time: without muted, an unmute never reached the server, which kept
// the true it last heard, and Music Assistant took that back with the next state, so the device read
// muted again while it played. They also carry the fields sendspin-go does not have yet: available is
// the spec's replacement for player.state (state stays for a server that predates it), and the delay
// and lead fields say where this player's audio really leaves the speaker.
type clientState struct {
	Available bool          `json:"available"`
	Player    playerState   `json:"player"`
	Artwork   *artworkState `json:"artwork,omitempty"`
}

type playerState struct {
	State              string   `json:"state,omitempty"`
	Volume             int      `json:"volume"`
	Muted              bool     `json:"muted"`
	StaticDelayMs      *int     `json:"static_delay_ms,omitempty"`
	OutputDelayMs      int      `json:"output_delay_ms"`
	RequiredLeadTimeMs int      `json:"required_lead_time_ms"`
	MinBufferMs        int      `json:"min_buffer_ms"`
	SupportedCommands  []string `json:"supported_commands,omitempty"`
}

type artworkState struct {
	Channels []artworkChannel `json:"channels"`
}

type artworkChannel struct {
	Source string `json:"source"`
	Format string `json:"format"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

// noteClock tells the server the player is available once the clock filter has been fed its first
// round, right after it. Not on CheckQuality: that reads lost until the filter's error is under 5 ms,
// and the error starts at half the round trip and shrinks a little each round, so over a VPN at
// 270 ms it took about two hours of rounds syncEvery apart, and Music Assistant sent no stream to a
// player not available all that time (#943). The spec only asks for a first sample; available false
// means another system has the player. It latches: CheckQuality also reads lost whenever 5 s pass
// without a round, and rounds are syncEvery apart.
func (s *session) noteClock() {
	if !s.fed.ever() || s.clocked.Swap(true) {
		return
	}
	// The error the filter starts from, so a slow link shows in the log: the library logs the error
	// itself for the first rounds, and its quality here says which side of 100 us and 5 ms it is.
	rtt, quality := s.clock.GetStats()
	slog.Info("sendspin clock has its first round: available", "rtt_ms", rtt/1000,
		"error_under", qualityBound(quality))
	s.reported()
}

// qualityBound is what a ClockSync quality says of the filter's error, for a log line.
func qualityBound(q ssync.Quality) string {
	switch q {
	case ssync.QualityGood:
		return "100us"
	case ssync.QualityDegraded:
		return "5ms"
	default:
		return "none (5ms or more)"
	}
}

// synced keeps the clock filter fed. It owns TimeSyncResp: nothing else may read that channel, or the
// burst would lose rounds to whoever got there first.
func (s *session) synced(ctx context.Context) {
	ticker := time.NewTicker(syncEvery)
	defer ticker.Stop()

	for {
		if s.measure(ctx) {
			s.noteClock()
		}

		select {
		case <-ctx.Done():
			return
		case <-s.client.Done():
			return
		case <-ticker.C:
		}
	}
}

// measure runs one burst and feeds the filter the round that spent least time in the network. It says
// whether one went in.
func (s *session) measure(ctx context.Context) bool {
drain:
	for {
		select {
		case <-s.client.TimeSyncResp:
		default:
			break drain
		}
	}

	var best protocol.ServerTime
	var arrived int64
	least := int64(math.MaxInt64)

	for range syncBurst {
		sent := micros()
		if err := s.client.SendTimeSync(sent); err != nil {
			slog.Debug("sendspin time sync", "err", err)
			return false
		}

		timeout := time.NewTimer(syncTimeout)
		select {
		case <-ctx.Done():
			timeout.Stop()
			return false
		case reply := <-s.client.TimeSyncResp:
			timeout.Stop()
			back := micros()
			rtt := (back - reply.ClientTransmitted) - (reply.ServerTransmitted - reply.ServerReceived)
			if rtt < least {
				least, best, arrived = rtt, reply, back
			}
		case <-timeout.C:
		}
	}

	if least == math.MaxInt64 {
		// At Info, not Debug: a burst with no reply is the server, or the network to it, gone quiet, and
		// it is the one thing in the log that tells that from a room that stopped reading (techo5-dot#138:
		// the music ran out ten seconds into a stream and nothing came for a minute, not even a pong).
		slog.Info("sendspin time sync: no reply in the burst", "since_last_round", s.fed.age(time.Now()))
		return false
	}
	s.feed(best.ClientTransmitted, best.ServerReceived, best.ServerTransmitted, arrived)
	return true
}

// feed hands the filter one round and notes when it went in.
func (s *session) feed(t1, t2, t3, t4 int64) {
	s.clock.ProcessSyncResponse(t1, t2, t3, t4)
	s.fed.mark(time.Now())
}

func (s *session) finish() {
	s.live.Store(false)
	// No hold outlives the connection: whatever the room was showing for this server goes with it. Given
	// back before the teardown rather than after it, because ended() releases what is left of a stream
	// and with the claim still there that release is the held-back one a skip needs - two seconds late
	// for a connection that has already gone.
	s.releaseNow()
	s.asked.Store("")
	s.unpend() // a picture waiting for its time is the gone server's, not to be shown after it
	s.ended()
	media.ClearPosition() // the lyrics do not run on for a track the server is no longer playing
	s.client.Close()
	// And what the room is left with is its own: the remote is not there to be asked, and the listener
	// that would have carried a command to it has gone with the connection, so a play or a pause belongs
	// to this player's stream again.
	media.Get().RemoteGone()
}

// errNotStarted is a session whose hello was never answered.
var errNotStarted = errors.New("sendspin: the session did not start")

// errSwitchedOff ends the sessions when the Sendspin switch is turned off (Player.switchOff): the
// one stop the device does not come back from.
var errSwitchedOff = errors.New("sendspin: switched off")

// goodbyeFor is the client/goodbye reason for a session ctx ended. Music Assistant dials a device
// set up by address again only after "restart"; after any other goodbye, "user_request" among them,
// it stops dialing for good (aiosendspin's should_retry_server_initiated_connection). A connection
// that drops with no goodbye at all it takes for a restart. A device that restarted, was updated or
// rebooted said "user_request" and was then left out of Music Assistant until Music Assistant itself
// was restarted. So the daemon stopping is "restart", since the device comes back, and only the
// switch turned off is "user_request".
func goodbyeFor(ctx context.Context) string {
	if errors.Is(context.Cause(ctx), errSwitchedOff) {
		return "user_request"
	}
	return "restart"
}

// leave says goodbye for the reason ctx ended (goodbyeFor).
func (s *session) leave(ctx context.Context) {
	if err := s.client.SendGoodbye(goodbyeFor(ctx)); err != nil {
		slog.Debug("sendspin: saying goodbye", "err", err)
	}
}

func micros() int64 { return time.Now().UnixMicro() }
