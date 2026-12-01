package vapick

import (
	"bytes"
	"fmt"
	"image"
	"image/draw"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/fastjpeg"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hook"
	"github.com/HuskerMinion/techo5/echod/internal/lib/picscale"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
)

// pickShown is how long the list stays up with nobody tapping: it was asked for by a voice that has
// already moved on, and a list left up forever is a screen someone else cannot use. Past it the list
// closes and nothing plays, as if the question had been ignored. A variable so the tests can watch a
// list close without waiting the minute and a half.
var pickShown = 75 * time.Second

// posterW and posterH are the most a poster is kept at: the screen draws one at a row's height, and
// a media server's full poster is many times that. Decoding at a fraction of the size (lib/fastjpeg)
// and scaling down once here keeps the whole list's pictures at the cost of a few snapshots.
const (
	posterW = 160
	posterH = 240

	// maxWholePosterPixels bounds a poster that is not a JPEG, which is decoded whole: four
	// megapixels is far past any poster and short of what could hurt.
	maxWholePosterPixels = 4 << 20
)

// NoteCantStart is the note the screen is told about when a tap reached the server and the server
// said no: the row stays, and another can still be tapped. It is a locale key, not words: the screen
// translates it.
const NoteCantStart = "ui_pick_could_not_start"

// State is the picker as the screen sees it.
type State struct {
	Showing bool
	Query   string
	// Note is a locale key for something that went wrong since the list went up, empty for none.
	Note  string
	Items []Item
	// TVNow says the channel list is the «what's on» table: logo left, the
	// program and its hours right.
	TVNow bool
	// Cont says the list is «Seguir viendo»: the same table, with each row
	// showing how far it got instead of the hours.
	Cont bool
	// Gen numbers the list: every search is a new one, so the screen can light for each list once,
	// the way it lights once for each video.
	Gen int
}

// Feature is the picker: one list at a time, or none.
type Feature struct {
	mu     sync.Mutex
	gen    int // every list has its own number, so an old poster or tap cannot touch the next one
	query  string
	note   string
	items  []Item
	show   bool
	tvnow  bool // the list is the «what's on» table, not the logo wall
	cont   bool // the list is «Seguir viendo», drawn as the same table
	deadln time.Time
	timer  *time.Timer

	// Changed fires when the list goes up, when a poster arrives, when a tap is refused and when the
	// list goes away: the screen redraws on it rather than watching.
	Changed hook.Hook[struct{}]
}

var (
	once   sync.Once
	shared *Feature
)

func Get() *Feature {
	once.Do(func() { shared = &Feature{} })
	return shared
}

func (f *Feature) Name() string { return "vapick" }

// Restore keeps nothing: a list that was up when the daemon restarted is a list nobody is waiting on.
func (f *Feature) Restore(config.Config) {}

var errOff = fmt.Errorf("vapick: the picker is off on this device")

// serverFrom is the server as the setup page has it now, trimmed of the spaces a typed address picks
// up. Whether it can be used at all is what the bool says; the caller names the reason.
func serverFrom(c config.VideoPick) (server, bool) {
	s := server{
		url:      strings.TrimRight(strings.TrimSpace(c.URL), "/"),
		token:    strings.TrimSpace(c.Token),
		playerID: c.PlayerID,
	}
	return s, s.ok()
}

// Show searches the server for q and puts the results on the screen, answering how many there are.
// The search is waited for: the action that asked is the voice's turn, and the voice wants to say
// "I found six" rather than "wait". A server that is down or silent says so here, in the error, and
// no page goes up.
func (f *Feature) Show(q string) (int, error) {
	c := config.Get().VideoPick
	if !c.On {
		return 0, errOff
	}
	s, ok := serverFrom(c)
	if !ok {
		return 0, errNoServer
	}
	if !config.Get().Video.On {
		// What gets tapped would be refused by the player: the list would only be a disappointment.
		return 0, fmt.Errorf("vapick: videos are off on this device")
	}
	// A tv: word is the channel list, not a media search; the header shows it
	// as TV, with the filter word after it when there is one. A tvnow: word is
	// the same list asked as «what's on», drawn as a table.
	tv := strings.HasPrefix(q, tvPrefix)
	now := strings.HasPrefix(q, tvNowPrefix)
	cont := strings.HasPrefix(q, contPrefix)
	var items []Item
	var err error
	disp := q
	switch {
	case now:
		word := strings.TrimSpace(strings.TrimPrefix(q, tvNowPrefix))
		items, err = s.searchTV(word)
		if word == "" {
			disp = "Ahora en la tele"
		} else {
			disp = "Ahora · " + word
		}
	case tv:
		word := strings.TrimSpace(strings.TrimPrefix(q, tvPrefix))
		items, err = s.searchTV(word)
		if word == "" {
			disp = "TV"
		} else {
			disp = "TV · " + word
		}
	case cont:
		items, err = s.searchContinue()
		disp = "Seguir viendo"
	default:
		items, err = s.search(q)
	}
	if err != nil {
		return 0, err
	}
	f.mu.Lock()
	f.stopLocked()
	f.gen++
	gen := f.gen
	f.query, f.note = disp, ""
	f.tvnow, f.cont = now, cont
	f.items = items
	f.show = len(items) > 0
	if f.show {
		f.deadln = time.Now().Add(pickShown)
		f.timer = time.AfterFunc(pickShown, func() { f.expire(gen) })
	}
	n := len(items)
	f.mu.Unlock()
	f.Changed.Emit(struct{}{})
	slog.Info("vapick: search shown", "q", q, "results", n)
	if n > 0 {
		safe.Go("vapick posters", func() { f.posters(s, gen, n) })
	}
	return n, nil
}

// posters fills the list's pictures in, one at a time, until the list is gone or replaced. A poster
// that will not come is left out: the row shows its words alone. A channel's logo travels the same
// road through its own door on the server.
func (f *Feature) posters(s server, gen, n int) {
	for i := 0; i < n; i++ {
		f.mu.Lock()
		stale, thumb, lib := gen != f.gen || !f.show, "", 0
		logo := [2]int{} // source and logo of a channel's picture, zero for not-one
		if !stale && i < len(f.items) {
			it := f.items[i]
			thumb, lib = it.Thumb, it.LibraryID
			if it.Kind == "channel" && it.LogoID > 0 {
				logo = [2]int{it.SrcID, it.LogoID}
			}
		}
		f.mu.Unlock()
		if stale {
			return
		}
		var b []byte
		var err error
		switch {
		case logo[0] != 0:
			b, err = s.logo(logo[0], logo[1])
		case thumb != "":
			b, err = s.poster(lib, thumb)
		default:
			continue // nothing to fetch for this row
		}
		if err != nil {
			slog.Debug("vapick: poster", "err", err)
			continue
		}
		img, err := decodePoster(b)
		if err != nil {
			slog.Debug("vapick: poster", "err", err)
			continue
		}
		f.mu.Lock()
		fresh := gen == f.gen && i < len(f.items)
		if fresh && logo[0] != 0 {
			fresh = f.items[i].Logo == nil
			if fresh {
				f.items[i].Logo = img
			}
		} else if fresh {
			fresh = f.items[i].Poster == nil
			if fresh {
				f.items[i].Poster = img
			}
		}
		f.mu.Unlock()
		if fresh {
			f.Changed.Emit(struct{}{})
		}
	}
}

// decodePoster decodes a media server's poster at no more than the screen will draw it: a JPEG at a
// half, a quarter or an eighth of its size where that still covers the row (lib/fastjpeg), and
// anything else whole, within a bound its header can be held to.
func decodePoster(b []byte) (*image.RGBA, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		return nil, fmt.Errorf("vapick: reading the poster's header: %w", err)
	}
	var src image.Image
	if format == "jpeg" {
		src, err = fastjpeg.DecodeAtLeast(b, posterW, posterH)
	} else {
		if int64(cfg.Width)*int64(cfg.Height) > maxWholePosterPixels {
			return nil, fmt.Errorf("vapick: a %d×%d poster, more than this screen draws", cfg.Width, cfg.Height)
		}
		src, _, err = image.Decode(bytes.NewReader(b))
	}
	if err != nil {
		return nil, err
	}
	sb := src.Bounds()
	if sb.Dx() <= posterW && sb.Dy() <= posterH {
		return toRGBA(src), nil
	}
	out := image.NewRGBA(image.Rect(0, 0, posterW, posterH))
	picscale.CatmullRom.Scale(out, out.Rect, src, sb, draw.Src)
	return out, nil
}

// toRGBA copies src into its own RGBA, for a picture that outlives the decoder's.
func toRGBA(src image.Image) *image.RGBA {
	if rgba, ok := src.(*image.RGBA); ok {
		return rgba
	}
	out := image.NewRGBA(src.Bounds())
	draw.Draw(out, out.Bounds(), src, src.Bounds().Min, draw.Src)
	return out
}

// expire closes the list gen was, if it is still the one up: nobody tapped.
func (f *Feature) expire(gen int) {
	f.mu.Lock()
	if gen != f.gen || !f.show {
		f.mu.Unlock()
		return
	}
	f.closeLocked()
	f.mu.Unlock()
	f.Changed.Emit(struct{}{})
	slog.Info("vapick: the list closed with nobody tapping")
}

// Tap is a finger on row i: the target goes back to the server, which plays it through the ordinary
// video path; the list goes away with the video taking the screen. A server that says no leaves the
// list up with a note, so another row can still be chosen.
func (f *Feature) Tap(i int) {
	f.mu.Lock()
	if !f.show || i < 0 || i >= len(f.items) {
		f.mu.Unlock()
		return
	}
	gen := f.gen
	t := f.items[i].target()
	start := f.items[i].Start
	c := config.Get().VideoPick
	f.mu.Unlock()

	s, ok := serverFrom(c)
	var err error
	if !ok {
		err = errNoServer
	} else {
		err = s.play(t, start)
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if gen != f.gen {
		return // a newer search is up; this tap's answer is about a list nobody sees
	}
	if err != nil {
		slog.Warn("vapick: the server said no", "err", err)
		f.note = NoteCantStart
		f.Changed.Emit(struct{}{})
		return
	}
	f.closeLocked()
	f.Changed.Emit(struct{}{})
}

// Close takes the list away: the × on it, or whoever wants the screen back.
func (f *Feature) Close() {
	f.mu.Lock()
	if !f.show {
		f.mu.Unlock()
		return
	}
	f.closeLocked()
	f.mu.Unlock()
	f.Changed.Emit(struct{}{})
}

// closeLocked takes the list down; the caller holds the lock and emits.
func (f *Feature) closeLocked() {
	f.stopLocked()
	f.show = false
	f.items = nil
	f.query, f.note, f.tvnow, f.cont = "", "", false, false
}

func (f *Feature) stopLocked() {
	if f.timer != nil {
		f.timer.Stop()
		f.timer = nil
	}
}

// Showing is whether a list is up, for the screen's gesture routing.
func (f *Feature) Showing() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.show
}

// State is the list as it is now, for the frame being drawn.
func (f *Feature) State() State {
	f.mu.Lock()
	defer f.mu.Unlock()
	st := State{Showing: f.show, Query: f.query, Note: f.note, Gen: f.gen,
		TVNow: f.tvnow, Cont: f.cont}
	if f.show {
		st.Items = slices.Clone(f.items)
	}
	return st
}
