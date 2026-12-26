package addonhost

import (
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// An audio.play add-on's now playing (the nowplaying capability). The last nowplaying.set is kept, and is
// the media player's received track (media.SetAddonTrack) for as long as the add-on's audio is the one
// heard, or is paused; the transport pressed on the device goes back to the add-on.

// nowPlayingPlayer is the media player's side of it; devicePlayer, or a test's own.
type nowPlayingPlayer interface {
	SetAddonTrack(from string, names media.AddonNames, playing bool, ctl func(media.Transport) func(), ended func())
	UpdateAddonTrack(from string, names media.AddonNames, playing bool) bool
	ClearAddonTrack(from string)
}

var devicePlayer = func() nowPlayingPlayer { return media.Get() }

// namedArt fetches the cover an add-on names by its address; tests put their own.
var namedArt = home.ReceivedArtGuarded

// speakerTop is the producer that has the speaker: a claim (a call, a turn) leaves it there, other music
// does not.
var speakerTop = func() any { return speaker.Sound().Backgrounds().Playing() }

// track is what one add-on says it plays, and whether that is up.
type track struct {
	id     string
	source func() string             // the name shown when a set gives none
	top    func() any                // speakerTop
	ask    func(command string) bool // asks the add-on and waits for its answer (serve.Transport)
	rose   func()                    // told when the add-on's audio comes to be heard
	idle   time.Duration             // audioIdle: how long a track said to be playing may go unheard

	mu      sync.Mutex
	set     addonapi.NowPlaying
	at      time.Time // when set came: what its position is counted from
	has     bool      // set names a track
	fresh   bool      // set has not been shown yet
	playing bool      // what the add-on last said; false from its ok to a pause or a stop, true from its ok to a play
	up      bool      // its audio is the one heard, or its track is paused
	asking  bool      // a pause or a stop not answered yet: shown paused
	over    bool      // ended while paused: not up again until it plays
	showed  int       // how often it has been put up: ended is about one of them
	// silenced is a pause or a stop pressed: nothing of the add-on's is heard, over whichever connection
	// (each one's render reads it), until a play it takes, a new start (put), or it has been quiet or gone
	// for its idle time.
	silenced atomic.Bool
	gone     time.Time   // when its audio last ended, zero once a connection has taken the speaker since
	unheard  *time.Timer // wait's, nil once it has run out
	pressed  int         // the pauses and stops pressed: an answer undoes none pressed after what it answers
	ours     bool        // playing is false from a pause or a stop on the device, not from the add-on's own set

	names media.AddonNames // what the media player was last told the track is called; tell's own
	art   string           // the cover's address it last came with, and pos its position; tell's own
	pos   float64

	// One show at a time tells the media player, in order; one asked for meanwhile, also from within what
	// the player then does, is left to it (again).
	showing, again bool
	shown          bool
}

func (h *Host) track(id string) *track {
	h.mu.Lock()
	defer h.mu.Unlock()
	c := h.tracks[id]
	if c == nil {
		c = &track{id: id, top: speakerTop, idle: audioIdle,
			source: func() string { return h.names()[id] },
			ask:    func(command string) bool { return h.srv.Transport(id, command) },
			rose:   func() { h.audioRose(id) }}
		h.tracks[id] = c
	}
	return c
}

// audioRose is an add-on's audio taking the speaker: another add-on's paused track is over.
func (h *Host) audioRose(id string) {
	h.mu.Lock()
	var others []*track
	for other, c := range h.tracks {
		if other != id {
			others = append(others, c)
		}
	}
	h.mu.Unlock()
	for _, c := range others {
		c.took()
	}
}

// dropTrack is an add-on gone from the device: its track goes with it.
func (h *Host) dropTrack(id string) {
	h.mu.Lock()
	c := h.tracks[id]
	delete(h.tracks, id)
	h.mu.Unlock()
	c.drop()
}

// nowPlaying takes a checked nowplaying.set.
func (h *Host) nowPlaying(id string, n addonapi.NowPlaying) error {
	h.track(id).put(n)
	return nil
}

// heard is whether the add-on's audio has the speaker, over whichever of its connections. What is done on
// its word is done with mu held, so audio that takes the speaker meanwhile is seen after it (look).
func (c *track) heard() bool {
	pa, _ := c.top().(*panelAudio)
	return pa != nil && pa.track == c
}

// adopt is a connection's audio about to take the speaker. A silence holds for it too, unless the add-on
// was gone for its idle time. Audio that is heard with no set after a pause or a stop on the device and a
// quiet moment is playing: the device shows what is heard. A pause the add-on set itself stands.
func (c *track) adopt() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.gone.IsZero() && time.Since(c.gone) >= c.idle {
		c.silenced.Store(false)
	}
	c.gone = time.Time{}
	if !c.silenced.Load() && !c.playing && c.ours {
		c.playing, c.ours, c.at, c.fresh = true, false, time.Now(), true
	}
}

// look is a connection's audio having taken the speaker, been stood down or been given it back: the track
// is up while any of the add-on's connections is the one heard.
func (c *track) look() {
	if c == nil {
		return
	}
	c.mu.Lock()
	rose := false
	switch {
	case !c.heard():
		c.up = false
	case !c.silenced.Load() && (c.playing || !c.over):
		rose = !c.up
		c.up, c.over = true, false
	}
	c.mu.Unlock()
	if rose && c.rose != nil {
		c.rose()
	}
	c.show()
}

// quiet is a connection having sent nothing for its idle time, which also ends a silence, or having
// ended: a track said to be playing goes, once it has had its time to be heard (wait), a paused one
// stays, and so does one whose pause is not answered yet, for the answer to say. Nothing changes while
// another of the add-on's connections is heard.
func (c *track) quiet(ended bool) {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.heard() {
		c.mu.Unlock()
		return
	}
	if ended {
		c.gone = time.Now()
	} else {
		c.silenced.Store(false)
	}
	if c.playing && !c.asking && c.unheard == nil {
		if ended && c.top() == nil {
			c.wait() // a new connection may follow, as one does for each song
		} else {
			c.up = false
		}
	}
	c.mu.Unlock()
	c.show()
}

// wait gives a track just said to be playing its idle time to be heard: one that is not by then goes, as
// one whose audio stops does (quiet). Called with mu held.
func (c *track) wait() {
	if c.unheard != nil {
		c.unheard.Stop()
	}
	var t *time.Timer
	t = time.AfterFunc(c.idle, func() {
		c.mu.Lock()
		if c.unheard != t { // stopped as it fired
			c.mu.Unlock()
			return
		}
		c.unheard = nil
		if c.playing && !c.asking && !c.heard() {
			c.up = false
		}
		c.mu.Unlock()
		c.show()
	})
	c.unheard = t
}

// drop is the add-on gone from the device (dropTrack).
func (c *track) drop() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.has, c.up = false, false
	if c.unheard != nil {
		c.unheard.Stop()
		c.unheard = nil
	}
	c.mu.Unlock()
	c.show()
}

// took is another add-on's audio taking the speaker: a paused track is over, and so is one that a claim
// kept from being told it is not heard any more (speaker.Arbiter.Took).
func (c *track) took() {
	c.mu.Lock()
	if !c.playing {
		c.over = c.over || c.up
	}
	if !c.playing || !c.heard() {
		c.up = false
	}
	c.mu.Unlock()
	c.show()
}

// ended is the media player saying other music, or 30 minutes paused, ended the track put up as the nth.
func (c *track) ended(n int) {
	c.mu.Lock()
	if n == c.showed {
		c.up, c.shown = false, false
		c.over = c.over || !c.playing
	}
	c.mu.Unlock()
}

// put is a nowplaying.set. One that says playing after one that did not is the add-on starting anew, but
// not over a pause or a stop it has not answered: that one stands. One that says not playing and names
// another track is the add-on's own pause; one that names the same says no more than the device's.
func (c *track) put(n addonapi.NowPlaying) {
	c.mu.Lock()
	again := n.Playing && !c.playing && !c.asking
	if n.Playing || n.Source != c.set.Source || n.Title != c.set.Title || n.Artist != c.set.Artist || n.Album != c.set.Album {
		c.ours = false
	}
	c.set, c.at, c.has, c.fresh, c.playing = n, time.Now(), !n.Empty(), true, n.Playing
	c.over = c.over && c.has
	if again {
		c.wait()
		c.silenced.Store(false) // with mu held, as a press silences: one that comes now stands
	}
	c.mu.Unlock()
	if again && c.heard() {
		c.look()
	}
	c.show()
}

// press is a transport command given on the device. A pause or a stop silences the audio at once; what it
// gives back asks the add-on (media.SetAddonTrack).
func (c *track) press(t media.Transport) func() {
	command := t.Command()
	switch command {
	case addonapi.TransportPause, addonapi.TransportStop:
		c.mu.Lock()
		c.silenced.Store(true)
		c.pressed++
		n := c.pressed
		if c.playing && !c.asking {
			// Shown paused from here: the position stands where it is.
			if c.set.Position > 0 || c.set.Duration > 0 {
				c.set.Position += time.Since(c.at).Seconds()
			}
			c.at, c.fresh = time.Now(), true
		}
		c.asking = true
		if command == addonapi.TransportStop {
			c.up = false
		}
		c.mu.Unlock()
		c.show()
		return func() {
			ok := c.ask(command)
			c.mu.Lock()
			if ok {
				c.playing, c.ours = false, true // its next set that says playing is a new start
			}
			if n != c.pressed { // one pressed since is still to be answered
				c.mu.Unlock()
				return
			}
			c.asking = false
			if !ok || command == addonapi.TransportStop {
				c.up = false
			}
			c.mu.Unlock()
			c.show()
		}
	case addonapi.TransportPlay:
		c.mu.Lock()
		n := c.pressed
		c.mu.Unlock()
		return func() {
			ok := c.ask(command)
			c.mu.Lock()
			if n != c.pressed { // a pause or a stop pressed since stands, whatever this answer
				c.mu.Unlock()
				return
			}
			unasked := c.asking // a pause that gave way to this play is never answered
			c.asking = false
			if !ok && unasked {
				c.playing, c.ours = false, true // the device's pause stands, though the add-on was not told
			}
			if ok && (!c.playing || unasked) {
				// Heard again, so shown playing at once, as a pause shows paused: the next pause reaches
				// it. The position runs on from where it stood.
				c.playing, c.ours, c.at, c.fresh = true, false, time.Now(), true
				c.wait()
			}
			if ok {
				c.silenced.Store(false) // with mu held, as a press silences: one that comes now stands
			}
			c.mu.Unlock()
			if ok && c.heard() {
				c.look()
			}
			c.show()
		}
	}
	return func() { c.ask(command) }
}

// show tells the media player what there is to show now.
func (c *track) show() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.again = true
	if c.showing {
		return
	}
	c.showing = true
	for c.again {
		c.again = false
		show, was := c.up && c.has, c.shown
		n, at, playing, fresh := c.set, c.at, c.playing && !c.asking, c.fresh
		c.shown = show
		if show && !was {
			c.showed++
		}
		showed := c.showed
		if show {
			c.fresh = false
		}
		c.mu.Unlock()
		c.tell(show, was, fresh, playing, n, at, func() { c.ended(showed) })
		c.mu.Lock()
	}
	c.showing = false
}

func (c *track) tell(show, was, fresh, playing bool, n addonapi.NowPlaying, at time.Time, ended func()) {
	p, from, last := devicePlayer(), media.AddonPrefix+c.id, c.names
	if !show {
		if was {
			p.ClearAddonTrack(from)
			home.ReceivedArt(from, "")
		}
		return
	}
	if fresh || !was {
		source := strings.TrimSpace(n.Source)
		if source == "" && c.source != nil {
			source = strings.TrimSpace(addonapi.StripHidden(c.source()))
		}
		if source == "" {
			source = c.id
		}
		c.names = media.AddonNames{Source: source, Title: n.Title, Artist: n.Artist, Album: n.Album}
	}
	// Named as it is put up, before its cover is read, so the first thing told of it is the track itself;
	// and before the position, so the device's own track has ended by then.
	if !was {
		p.SetAddonTrack(from, c.names, playing, c.press, ended)
	} else if !p.UpdateAddonTrack(from, c.names, playing) {
		return // other music or a stop ended it since: that stands
	}
	if !fresh && was {
		return
	}
	if len(n.ArtData) > 0 {
		home.ReceivedPicture(from, n.ArtData)
	} else if !was || c.names != last || n.Art != c.art || n.Position < c.pos-3 {
		// Asked for as a track starts or starts over, not at every set of it: a cover that could not be
		// fetched gets another go then. The 3 s are for a pause, whose position is the device's own count
		// (press) and can be a little past the add-on's.
		namedArt(from, n.Art)
	}
	c.art, c.pos = n.Art, n.Position
	if n.Position > 0 || n.Duration > 0 {
		rate := 0.0
		if playing { // as shown: it stands still while the device has the track paused
			rate = 1
		}
		media.SetPosition(media.Position{Title: n.Title, At: at, Rate: rate,
			Pos: seconds(n.Position), Dur: seconds(n.Duration)})
	} else {
		media.ClearPosition()
	}
}

func seconds(s float64) time.Duration { return time.Duration(s * float64(time.Second)) }
