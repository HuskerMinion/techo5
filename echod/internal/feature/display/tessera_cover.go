//go:build !dot && !spot

package display

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"log/slog"
	"net/url"
	"sync"
	"time"

	xdraw "golang.org/x/image/draw"

	"github.com/HuskerMinion/techo5/echod/internal/feature/tessera"
	"github.com/HuskerMinion/techo5/echod/internal/lib/fastjpeg"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
	"github.com/HuskerMinion/techo5/echod/internal/lib/picscale"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
)

// A player's cover on the Tessera page (#1013): a media player's tile bigger than one cell, on and with
// a picture of what it plays or stopped on, has the cover filling it behind its words, as Tessera's own
// screens draw a large media card. The picture is fetched with the device's Home Assistant token
// through Home Assistant's proxy for the player, as Now Playing fetches the cover of a player it
// follows, once for each picture (the tile's Cover mark says when it changed), and scaled once to the
// tile, as a camera's snapshot is (tessera_camera.go). Until it comes, and when there is none, the
// tile is drawn as any other.

const (
	tessCoverIdle  = time.Minute     // undrawn this long, and a cover is let go
	tessCoverRetry = 2 * time.Minute // after a cover that would not come
)

// tessCoverKey identifies a cached cover by player entity and tile size so two tiles of the same
// player at different sizes on one page each keep their own scaled copy instead of evicting each other.
type tessCoverKey struct {
	entity string
	size   image.Point
}

// tessCovers are the covers the Tessera page draws, by entity and tile size.
var tessCovers = &tessCoverSet{covers: map[tessCoverKey]*tessCover{}}

type tessCoverSet struct {
	mu     sync.Mutex
	covers map[tessCoverKey]*tessCover
	wake   func() // a cover came, to draw
}

type tessCover struct {
	mark     string      // the cover it is of
	img      *image.RGBA // the cover at the key's size, nil until it comes
	fetching bool
	want     string    // a newer cover asked for while this one was on its way
	failed   time.Time // when it last would not come
	drawn    time.Time
}

// fetchTessCover is a player's cover from Home Assistant's proxy for it; a variable for the tests.
var fetchTessCover = func(ctx context.Context, entity string) ([]byte, error) {
	return hass.Get().FetchURLContext(ctx, "/api/media_player_proxy/"+url.PathEscape(entity))
}

// tessCoverBig is whether a player's tile is big enough for its cover: more than one cell.
func tessCoverBig(t tessera.Placed) bool {
	return t.Cols >= 2 || t.Rows >= 2
}

// frame is entity's cover named mark at size, nil until there is one; the first ask for a cover at
// a given size fetches it.
func (s *tessCoverSet) frame(entity, mark string, size image.Point) *image.RGBA {
	if mark == "" || size.X <= 0 || size.Y <= 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for k, c := range s.covers {
		if !c.fetching && now.Sub(c.drawn) > tessCoverIdle {
			delete(s.covers, k)
		}
	}
	key := tessCoverKey{entity: entity, size: size}
	c, ok := s.covers[key]
	if !ok || c.mark != mark {
		if ok && c.fetching {
			c.drawn = now
			c.want = mark
			return nil // the one on its way is let finish: it is dropped for this one when it lands
		}
		c = &tessCover{mark: mark}
		s.covers[key] = c
	}
	c.drawn = now
	if c.img == nil && !c.fetching && now.Sub(c.failed) > tessCoverRetry {
		c.fetching = true
		safe.Go("tessera cover", func() { s.fetch(key, mark) })
	}
	return c.img
}

// fetch gets key's cover, scales it to fill key.size and keeps it, if the tile still wants it.
func (s *tessCoverSet) fetch(key tessCoverKey, mark string) {
	img, err := s.load(key.entity, key.size)
	s.mu.Lock()
	c := s.covers[key]
	if c == nil {
		s.mu.Unlock()
		return
	}
	c.fetching = false
	if c.mark != mark {
		s.mu.Unlock()
		return // another cover is wanted since: the next frame asks for it
	}
	if err != nil {
		c.failed = time.Now()
		// A newer cover asked for meanwhile is asked for again now, not at some later redraw: only a
		// cover that came wakes the page otherwise.
		wake := s.wake
		if c.want == "" || c.want == mark {
			wake = nil
		}
		s.mu.Unlock()
		slog.Debug("tessera cover", "entity", key.entity, "err", err)
		if wake != nil {
			wake()
		}
		return
	}
	c.img = img
	wake := s.wake
	s.mu.Unlock()
	if wake != nil {
		wake()
	}
}

var errCoverLarge = errors.New("a cover too large to show")

// load fetches entity's cover and scales it to fill size, cut at the edges.
func (s *tessCoverSet) load(entity string, size image.Point) (*image.RGBA, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	b, err := fetchTessCover(ctx, entity)
	if err != nil {
		return nil, err
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height)*4 > libPicMost {
		return nil, errCoverLarge
	}
	// One at a time, with the cameras' snapshots.
	tessDecoding <- struct{}{}
	defer func() { <-tessDecoding }()
	var src image.Image
	if format == "jpeg" {
		src, err = fastjpeg.DecodeAtLeast(b, size.X, size.Y)
	} else {
		src, _, err = image.Decode(bytes.NewReader(b))
	}
	if err != nil {
		return nil, err
	}
	dst := image.NewRGBA(image.Rectangle{Max: size})
	picscale.CatmullRom.Scale(dst, dst.Rect, src, cover(src.Bounds(), dst.Rect), xdraw.Src)
	return dst, nil
}

// tessCoverShade is how dark a cover is drawn under a tile's words, all over, before the foot is
// darkened more under the name (fadeFoot).
const tessCoverShade = 90

// tessCoverTile draws t's cover filling b, darkened for the words drawn over it, and says the colors to
// draw them in: light words on the dark picture, whatever the page's colors. False while there is no
// cover to draw.
func (r *paint) tessCoverTile(b image.Rectangle, t tessera.Placed, pal dashPal) (dashPal, color.RGBA, bool) {
	if tesseraDomain(t.Entity) != "media_player" || t.Gone || !tessCoverBig(t) {
		return pal, pal.card, false
	}
	img := tessCovers.frame(t.Entity, t.Cover, b.Size())
	if img == nil {
		return pal, pal.card, false
	}
	xdraw.Draw(r.dst, b, img, image.Point{}, xdraw.Src)
	washOver(r.dst, b, color.RGBA{0, 0, 0, tessCoverShade})
	fadeFoot(r.dst, b)
	r.roundPicture(b, pal.rad, pal.bg)
	over := pal
	over.text, over.sub = color.RGBA{255, 255, 255, 255}, color.RGBA{0xdd, 0xdd, 0xdd, 255}
	return over, color.RGBA{0x20, 0x20, 0x20, 255}, true
}
