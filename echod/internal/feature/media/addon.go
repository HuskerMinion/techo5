package media

import (
	"log/slog"
	"time"
)

// An audio.play add-on's audio goes straight to the speaker, not through this player's stream. One that
// says what it plays (nowplaying.set) stands here as the received track all the same, for as long as the
// add-on host says its track is up: Receiving() names it, its state is the host's word, and the transport
// goes to the add-on rather than to the stream. It ends this player's own track as a received track does,
// and any other music starting ends it (ours, External).

// AddonPrefix starts the name an add-on's track goes by in Receiving(), as BluetoothPrefix a phone's.
const AddonPrefix = "addon:"

// addonStoppedFor is stoppedFor; a variable for the tests.
var addonStoppedFor = stoppedFor

// AddonNames is what an add-on's track is called: its source as shown, and the song.
type AddonNames struct{ Source, Title, Artist, Album string }

type addonTrack struct {
	from    string
	names   AddonNames
	playing bool
	paused  time.Time // since when it has been paused; zero while it plays
	// ctl is called as a command is given, and silences the add-on's audio there and then for a pause or
	// a stop; what it gives back asks the add-on, and blocks until it has answered (ReceiverControl).
	ctl   func(Transport) func()
	out   *time.Timer // ends it when it has been paused for addonStoppedFor; stopped when it plays or goes
	ended func()      // told when other music ends the track, or it was left paused for stoppedFor
	// asks is this add-on's own queue: in the one the receivers share (Player.toSender) another sender's
	// play would drop a pause of the add-on's still waiting, which then never hears its answer.
	asks *senderQueue
}

// SetAddonTrack puts up the add-on's track named from, called names, playing or paused. It ends what this
// player had, as anything else taking the speaker does (External). One left paused for stoppedFor ends, as
// a remote's does (RemoteState). ended is told when that or other music ends the track, not when
// ClearAddonTrack or a stop does.
func (p *Player) SetAddonTrack(from string, names AddonNames, playing bool, ctl func(Transport) func(), ended func()) {
	p.ours()
	p.stream.stopLoaded()
	p.held.Store(heldTrack{})
	t := &addonTrack{from: from, names: names, playing: playing, ctl: ctl, ended: ended, asks: &senderQueue{}}
	if !playing {
		p.pauseAddon(t)
	}
	if was := p.addon.Swap(t); was != nil { // another add-on's, put up at the same moment
		was.unpause()
		if was.ended != nil {
			was.ended()
		}
	}
	p.refresh()
}

// UpdateAddonTrack names the track SetAddonTrack put up anew, playing or paused. False is a track that is
// not up any more: other music or a stop ended it meanwhile, and it does not come back over that.
func (p *Player) UpdateAddonTrack(from string, names AddonNames, playing bool) bool {
	was := p.addon.Load()
	if was == nil || was.from != from {
		return false
	}
	t := *was
	t.names, t.playing = names, playing
	switch {
	case playing:
		t.paused, t.out = time.Time{}, nil
	case was.playing:
		p.pauseAddon(&t)
	}
	if !p.addon.CompareAndSwap(was, &t) {
		if was.playing {
			t.unpause()
		}
		return false
	}
	if playing {
		was.unpause()
	}
	p.refresh()
	return true
}

// pauseAddon starts the time a paused track has left.
func (p *Player) pauseAddon(t *addonTrack) {
	at := time.Now()
	t.paused = at
	t.out = time.AfterFunc(addonStoppedFor, func() { p.addonPausedOut(t.from, at) })
}

// unpause stops the timer of a pause: the track plays again, or is no longer the one kept.
func (a *addonTrack) unpause() {
	if a != nil && a.out != nil {
		a.out.Stop()
	}
}

// addonPausedOut ends the add-on track named from if it has been paused since at.
func (p *Player) addonPausedOut(from string, at time.Time) {
	a := p.addon.Load()
	for ; ; a = p.addon.Load() { // again when a set came between
		if a == nil || a.from != from || !a.paused.Equal(at) {
			return
		}
		if p.addon.CompareAndSwap(a, nil) {
			break
		}
	}
	slog.Info("an add-on's track left paused this long is ended", "from", from, "after", addonStoppedFor)
	if a.ended != nil {
		a.ended()
	}
	p.refresh()
}

// ClearAddonTrack ends the add-on track named from. Nothing is asked of the add-on.
func (p *Player) ClearAddonTrack(from string) {
	if a := p.addon.Load(); a != nil && a.from == from && p.addon.CompareAndSwap(a, nil) {
		a.unpause()
		p.refresh()
	}
}

// endAddon is other music starting: an add-on's track is over, and the add-on host is told.
func (p *Player) endAddon() {
	a := p.addon.Swap(nil)
	a.unpause()
	if a != nil && a.ended != nil {
		a.ended()
	}
}

func (p *Player) tellAddon(a *addonTrack, t Transport) {
	a.asks.put(t, a.ctl(t))
}
