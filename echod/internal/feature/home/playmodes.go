package home

import (
	"log/slog"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
)

// Shuffle and repeat on Now Playing. They belong to the Home Assistant media player that is playing
// the track: a followed player (follow.go), or Music Assistant's own player for this device while it
// carries a Music Assistant track. A player takes each only when its supported_features say so, so each
// button is shown only for a bit that is set. This device's own radio, AirPlay and the rest have no
// such player behind them and show neither.

// MediaPlayerEntityFeature.SHUFFLE_SET and REPEAT_SET.
const (
	shuffleSetFeature = 32768
	repeatSetFeature  = 262144
)

// The three repeat modes media_player.repeat_set takes.
const (
	RepeatOff = "off"
	RepeatAll = "all"
	RepeatOne = "one"
)

// PlayModes is the shuffle and repeat of the player on the page, as last heard or set from here.
type PlayModes struct {
	Entity     string // the media player the buttons act on; empty for none
	CanShuffle bool   // supported_features has SHUFFLE_SET
	CanRepeat  bool   // supported_features has REPEAT_SET
	Shuffle    bool
	Repeat     string // RepeatOff, RepeatAll or RepeatOne
	Spoken     bool   // the player is on an audiobook or a podcast, which have neither
}

// ShuffleShown is whether the page has the Shuffle button.
func (m PlayModes) ShuffleShown() bool { return m.Entity != "" && m.CanShuffle && !m.Spoken }

// RepeatShown is whether the page has the Repeat button.
func (m PlayModes) RepeatShown() bool { return m.Entity != "" && m.CanRepeat && !m.Spoken }

// NextRepeat is the mode a tap on Repeat goes to: off, all, one, and off again. Anything else is
// taken as off.
func NextRepeat(cur string) string {
	switch cur {
	case RepeatAll:
		return RepeatOne
	case RepeatOne:
		return RepeatOff
	}
	return RepeatAll
}

// modesOf reads a media player's shuffle and repeat from its attributes.
func modesOf(entity string, attrs map[string]any) PlayModes {
	features, _ := attrs["supported_features"].(float64)
	m := PlayModes{Entity: entity, CanShuffle: int(features)&shuffleSetFeature != 0, CanRepeat: int(features)&repeatSetFeature != 0}
	m.Shuffle, _ = attrs["shuffle"].(bool)
	switch kind, _ := attrs["media_content_type"].(string); kind {
	case "audiobook", "podcast", "podcast_episode":
		m.Spoken = true
	}
	switch r, _ := attrs["repeat"].(string); r {
	case RepeatAll, RepeatOne:
		m.Repeat = r
	default:
		m.Repeat = RepeatOff
	}
	return m
}

// modesHold is how long a mode set from here stands over the one Home Assistant says: a state sent
// before the set arrived would put the old one back.
var modesHold = 3 * time.Second

// own is Music Assistant's player for this device, as last read. It is read over REST, at most every
// ownModesEvery, and only for the page that draws the buttons (OwnModes): nothing else asks Home
// Assistant, and a page that is not asked for soon enough (ownModesFresh) has no modes.
var own struct {
	sync.Mutex
	modes    PlayModes
	at       time.Time // the last read began
	seen     time.Time // the page last asked for them
	held     time.Time
	fetching bool
}

var (
	ownModesEvery = 5 * time.Second
	ownModesFresh = 3 * time.Second
)

// ownModesRead reads this device's Music Assistant player; a variable for the tests.
var ownModesRead = func() (PlayModes, error) {
	entity, err := musicAssistantPlayer()
	if err != nil || entity == "" {
		return PlayModes{}, err
	}
	st, err := hass.Get().State(entity)
	if err != nil {
		return PlayModes{}, err
	}
	return modesOf(entity, st.Attributes), nil
}

// ownReady is whether Home Assistant can be asked; a variable for the tests.
var ownReady = func() bool { return hass.Get().Ready() }

// OwnModes puts the modes of this device's Music Assistant player on r, for the Now Playing page that is
// up on a screen that is on. Only this reads them, in the background and at most every 5 seconds; Radio
// alone never does. A page that is not on a Music Assistant track this device carries (or that is a
// followed player's) forgets them, so nothing stale is shown when the next track comes.
func (f *Feature) OwnModes(r Radio, screenOn bool) Radio {
	own.Lock()
	defer own.Unlock()
	if !screenOn || !r.MA || r.Followed {
		own.modes, own.seen = PlayModes{}, time.Time{}
		return r
	}
	own.seen = time.Now()
	if !own.fetching && time.Since(own.at) >= ownModesEvery && ownReady() {
		own.fetching, own.at = true, time.Now()
		safe.Go("play modes", func() {
			m, err := ownModesRead()
			own.Lock()
			own.fetching = false
			if own.seen.IsZero() {
				own.Unlock() // the page went while this was being read
				return
			}
			if err != nil {
				m = PlayModes{} // not known: nothing is shown
			} else if time.Now().Before(own.held) && m.Entity == own.modes.Entity {
				m.Shuffle, m.Repeat = own.modes.Shuffle, own.modes.Repeat // set from here a moment ago
			}
			changed := m != own.modes
			own.modes = m
			own.Unlock()
			if changed {
				f.Changed.Emit(struct{}{})
			}
		})
	}
	if m := own.modes; m.Entity != "" {
		r.Modes = m
	}
	return r
}

// ownCurrent is the modes of this device's Music Assistant player for a tap, when the page asked for
// them a moment ago. Under own.
func ownCurrent() (PlayModes, bool) {
	if own.seen.IsZero() || time.Since(own.seen) > ownModesFresh {
		return PlayModes{}, false
	}
	return own.modes, true
}

// effective is the modes of a followed player as the page shows them: what was set from here while that
// stands, and otherwise what Home Assistant last said, so a change it ignored does not stay on screen.
func (p *player) effective() PlayModes {
	if time.Now().Before(p.modesHeld) {
		return p.modes
	}
	return p.said
}

// pageModes is the modes of the player on the page: the followed player's, or this device's Music
// Assistant player's while the page that shows it is up.
func (f *Feature) pageModes() PlayModes {
	if !ownMusic() {
		followed.mu.Lock()
		defer followed.mu.Unlock()
		if p := shownLocked(); p != nil {
			return p.effective()
		}
		return PlayModes{}
	}
	own.Lock()
	defer own.Unlock()
	m, _ := ownCurrent()
	return m
}

// SetShuffle turns the shuffle of the player on the page on or off, shown here at once and sent with
// media_player.shuffle_set.
func (f *Feature) SetShuffle(on bool) {
	f.setModes(func(m *PlayModes) (string, map[string]any, bool) {
		if !m.ShuffleShown() {
			return "", nil, false
		}
		m.Shuffle = on
		return "shuffle_set", map[string]any{"entity_id": m.Entity, "shuffle": on}, true
	})
}

// ToggleShuffle flips the shuffle of the player on the page.
func (f *Feature) ToggleShuffle() { f.SetShuffle(!f.pageModes().Shuffle) }

// CycleRepeat steps the repeat of the player on the page to the next of off, all and one, shown here at
// once and sent with media_player.repeat_set.
func (f *Feature) CycleRepeat() {
	f.setModes(func(m *PlayModes) (string, map[string]any, bool) {
		if !m.RepeatShown() {
			return "", nil, false
		}
		m.Repeat = NextRepeat(m.Repeat)
		return "repeat_set", map[string]any{"entity_id": m.Entity, "repeat": m.Repeat}, true
	})
}

// setModes applies change to the modes of the player on the page, and sends the service it names. When
// the call fails the mode goes back to what it was.
func (f *Feature) setModes(change func(*PlayModes) (string, map[string]any, bool)) {
	var service string
	var data map[string]any
	var ok, onFollowed bool
	var entity string
	var prev PlayModes
	if !ownMusic() {
		followed.mu.Lock()
		if p := shownLocked(); p != nil {
			m := p.effective()
			prev = m
			if service, data, ok = change(&m); ok {
				p.modes, p.modesHeld = m, time.Now().Add(modesHold)
				entity, onFollowed = p.entity, true
				time.AfterFunc(modesHold+50*time.Millisecond, func() { f.Changed.Emit(struct{}{}) })
			}
		}
		followed.mu.Unlock()
	} else {
		own.Lock()
		if m, fresh := ownCurrent(); fresh {
			prev = m
			if service, data, ok = change(&m); ok {
				own.modes, own.held = m, time.Now().Add(modesHold)
				entity = m.Entity
			}
		}
		own.Unlock()
	}
	if !ok {
		return
	}
	f.Changed.Emit(struct{}{})
	if err := followCall("media_player", service, data); err != nil {
		slog.Warn("home: shuffle or repeat for the player on the page", "service", service, "err", err)
		if onFollowed {
			followed.mu.Lock()
			if p := followedPlayer(entity); p != nil {
				p.modes, p.modesHeld = prev, time.Time{}
			}
			followed.mu.Unlock()
		} else {
			own.Lock()
			if own.modes.Entity == entity {
				own.modes, own.held, own.at = prev, time.Time{}, time.Time{}
			}
			own.Unlock()
		}
		f.Changed.Emit(struct{}{})
	}
}
