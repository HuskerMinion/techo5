package home

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/draw"
	_ "image/jpeg" // album art
	_ "image/png"  // station logos
	"log/slog"
	"net/http"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/hastate"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/lib/netguard"
	"github.com/HuskerMinion/techo5/echod/internal/lib/picscale"
	"github.com/HuskerMinion/techo5/echod/internal/lib/radiometa"
	"github.com/HuskerMinion/techo5/echod/internal/lib/tlsskip"
	"github.com/HuskerMinion/techo5/echod/internal/lib/useragent"
)

// What the station is playing, for the now-playing screen: the song, and a picture for the
// background — the album art when there is a song with one, the station's logo otherwise.
// Polled from the station's service while the radio runs; the screen draws whatever is here.

const (
	metaEvery = 15 * time.Second

	// thumbSide is the square a picture is also made into, for a screen that shows it as a picture
	// rather than behind the words (the Spot's round one).
	//
	// artW and artH — the size the background picture is made to fit — live in the panel_*.go files,
	// because they are the panel and the panel is not the same on every device. The now-playing page
	// draws the picture at one to one, so a picture built at the Show 5's 960x480 covered only the
	// top left of a Show 8 and left the rest bare.
	thumbSide = 240
)

// meta is the state the poller keeps.
type meta struct {
	station string // the list name being followed
	st      radiometa.Station
	now     radiometa.Now
	art     *image.RGBA
	thumb   *image.RGBA
	artURL  string
	artLogo bool // the picture is the station's logo, not a cover
	// fromEntity is the song (and the picture) taken from the radio's "now" entity, not a service.
	fromEntity bool
}

// artClient fetches station logos and covers, which come from the station's own servers as often as
// not: named as the stream is (useragent, #730).
var artClient = &http.Client{Timeout: 10 * time.Second, Transport: useragent.Transport(nil)}

// guardedArtTransport is guardedArtClient's own connections: no proxy, and through netguard, so never to
// the device itself, loopback or a link-local address, whatever the name resolved to.
var guardedArtTransport = &http.Transport{
	DialContext:           netguard.Dialer(5 * time.Second).DialContext,
	TLSHandshakeTimeout:   5 * time.Second,
	ResponseHeaderTimeout: 8 * time.Second,
	MaxIdleConns:          2,
	IdleConnTimeout:       30 * time.Second,
}

// guardedArtClient fetches a cover whose address somebody else names (an add-on, ReceivedArtGuarded):
// guardedArtTransport, and at most three redirects that stay https. The rest of the LAN and the internet
// are both allowed: a cover is as often on the source's own server as on its service's. The owner's Skip
// certificate checks covers it as it does every other fetch (tlsskip).
var guardedArtClient = &http.Client{
	Timeout:   10 * time.Second,
	Transport: useragent.Transport(tlsskip.Wrap(guardedArtTransport)),
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) > 3 {
			return errors.New("too many redirects")
		}
		if req.URL.Scheme != "https" || req.URL.User != nil {
			return errors.New("a redirect to an address that is not plain https")
		}
		return nil
	},
}

// mediaSong is what the station playing on the device last named in its stream (media.Player.StreamSong);
// a variable for the tests.
var mediaSong = func() string { return media.Get().StreamSong() }

// listenSong hears each new song a station names in its stream (media.Player.OnSong); a variable for the
// tests.
var listenSong = func(fn func(string)) (cancel func()) { return media.Get().OnSong.Listen(fn) }

// mediaLive is whether the track loaded on this player (playing or paused) is live radio
// (media.Player.Live); a variable for the tests.
var mediaLive = func() bool { return media.Get().Live() }

// playingStation is the station name to follow, or empty when the radio is not running.
//
// Only a track the media player carries as live radio counts (media.Player.Live: marked by SetLive
// when it started for a station, or by MarkLive as Home Assistant named it). A plain media URL from
// Home Assistant's play_media, a TTS file, a local sound file, generated noise, or received audio
// (DLNA, AirPlay, Spotify, Bluetooth) can all leave Playing() true while Home Assistant's "last
// station" text still holds whatever station played last; none of those is the radio, so the poller
// must follow nothing while they play.
func (f *Feature) playingStation() string {
	if !mediaLive() {
		return ""
	}
	f.mu.Lock()
	urlName, chosen := f.urlName, f.chosen
	f.mu.Unlock()
	if urlName != "" {
		return urlName
	}
	// Home Assistant's "last station" text: the stream is its proxy, so the name is not in the
	// URL, and the tapped name is cleared once the stream starts.
	if entity := config.Get().Home.Radio.Now; entity != "" {
		if v := hastate.Get().State(entity); v != "" && v != "unknown" && v != "unavailable" {
			return v
		}
	}
	return chosen
}

// metaLoop follows the playing station.
func (f *Feature) metaLoop(ctx context.Context) {
	slog.Info("radio: following what plays")
	tick := time.NewTicker(metaEvery)
	defer tick.Stop()
	// A station that names its songs in its stream says when the song changes.
	defer listenSong(func(string) { f.pokeMeta() })()
	for {
		f.refreshMeta(ctx)
		select {
		case <-ctx.Done():
			return
		case <-f.metaPoke:
		case <-tick.C:
		}
	}
}

// pokeMeta asks for a refresh now: the station changed.
func (f *Feature) pokeMeta() {
	select {
	case f.metaPoke <- struct{}{}:
	default:
	}
}

// followingMeta reports whether the metadata poller currently holds a station.
func (f *Feature) followingMeta() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.meta.station != ""
}

func (f *Feature) refreshMeta(ctx context.Context) {
	station := f.playingStation()
	f.mu.Lock()
	cur := f.meta
	f.mu.Unlock()
	slog.Debug("radio: refresh", "station", station, "following", cur.station)
	if station == "" {
		if cur.station != "" {
			f.mu.Lock()
			f.meta = meta{}
			f.mu.Unlock()
			f.showRadio(meta{})
			f.Changed.Emit(struct{}{})
		}
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if own, ok := entityNow(station); ok || (cur.fromEntity && cur.station == station && entityNames(station)) {
		// Once the entity has given this station a song, it stays the station's source while it plays:
		// a moment between songs with the attributes empty is no song, not a lookup that could bring a
		// similarly named station's logo.
		f.refreshFromEntity(ctx, cur, station, own)
		return
	}
	next := cur
	if cur.station != station || cur.fromEntity {
		// A station that was named by the "now" entity and no longer is, is looked up afresh.
		next = meta{station: station}
		st, err := radiometa.Resolve(ctx, station)
		if err != nil {
			// Its logo is not to be had, but the stream can still name its songs.
			slog.Info("radio: station not found on its service", "station", station, "err", err)
		} else {
			next.st = st
		}
	}
	// The song: what the station says in its own stream first (its words between songs too, as RDS
	// radio text), the way radio players show it, then what its service says.
	if song, ok := radiometa.FromStreamTitle(mediaSong(), station); ok {
		next.now = song
		next.st.Music = next.st.Music || song.Artist != ""
	} else if next.st.ID == "" {
		next.now = radiometa.Now{}
	} else if now, err := radiometa.Playing(ctx, next.st); err != nil {
		slog.Debug("radio: now playing", "station", station, "err", err)
	} else {
		next.now = now
	}
	// The picture: cover if the song has one, else the logo; fetched only when the URL changes.
	want, logo := next.now.Art, false
	if want == "" {
		want, logo = next.st.Logo, true
	}
	if want != next.artURL {
		img, thumb, err := fetchArt(ctx, want, logo)
		if err != nil {
			slog.Debug("radio: art", "url", want, "err", err)
			img, thumb = nil, nil
		}
		next.art, next.thumb, next.artURL, next.artLogo = img, thumb, want, logo
	}
	f.mu.Lock()
	changed := next.now != cur.now || next.artURL != cur.artURL || next.station != cur.station
	f.meta = next
	f.mu.Unlock()
	if changed {
		slog.Info("radio: now", "station", station, "title", next.now.Title, "artist", next.now.Artist, "art", next.artURL != "")
		f.showRadio(next)
		f.Changed.Emit(struct{}{})
	}
}

// refreshFromEntity is refreshMeta for a station whose song the "now" entity carries (entityNow). No
// service is asked: a similar name there could only bring a different station's logo.
func (f *Feature) refreshFromEntity(ctx context.Context, cur meta, station string, own radiometa.Now) {
	next := cur
	if cur.station != station || !cur.fromEntity {
		// A station that carries its songs plays music: the page draws a song's picture, not talk's.
		next = meta{station: station, fromEntity: true, st: radiometa.Station{Name: station, Music: true}}
	}
	next.now = own
	if own.Art != next.artURL {
		img, thumb, err := fetchEntityArt(ctx, own.Art)
		if err != nil {
			slog.Debug("radio: the now entity's picture", "err", err)
			img, thumb = nil, nil
		}
		next.art, next.thumb, next.artURL, next.artLogo = img, thumb, own.Art, false
	}
	f.mu.Lock()
	changed := next.now != cur.now || next.artURL != cur.artURL || next.station != cur.station ||
		next.fromEntity != cur.fromEntity
	f.meta = next
	f.mu.Unlock()
	if changed {
		slog.Info("radio: now, from the now entity", "station", station, "title", next.now.Title,
			"artist", next.now.Artist, "art", next.art != nil)
		f.showRadio(next)
		f.Changed.Emit(struct{}{})
	}
}

// fetchArt downloads a picture and lays it out for the panel (layoutArt): a cover is scaled to fill the
// panel and cropped; a logo is scaled to fit and centered, since a cropped logo is no logo. The square
// thumbnail follows the same rule.
func fetchArt(ctx context.Context, u string, logo bool) (*image.RGBA, *image.RGBA, error) {
	return fetchArtWith(ctx, artClient, 8<<20, u, logo)
}

// fetchArtWith is fetchArt through client, of at most limit bytes.
func fetchArtWith(ctx context.Context, client *http.Client, limit int64, u string, logo bool) (*image.RGBA, *image.RGBA, error) {
	if u == "" {
		return nil, nil, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, nil, err
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer res.Body.Close()
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(http.MaxBytesReader(nil, res.Body, limit)); err != nil {
		return nil, nil, err
	}
	return layoutArt(buf.Bytes(), logo, "cover art from "+u)
}

// layoutArt decodes a picture and lays it out for the panel, by fetchArt's rule. It is the half that
// does not care where the bytes came from: a URL here, or Music Assistant sending the picture itself.
func layoutArt(b []byte, logo bool, what string) (*image.RGBA, *image.RGBA, error) {
	artW, artH := artSize()
	src, err := decodeWithin(b, artPixels(b), what, artW, artH)
	if err != nil {
		return nil, nil, err
	}
	dst := image.NewRGBA(image.Rect(0, 0, artW, artH))
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	if sw == 0 || sh == 0 {
		return nil, nil, nil
	}
	var target image.Rectangle
	if logo {
		// Fit on the right half, clear of the text, with room around it. These were 500, artW-40 and
		// artH-140 when the panel was always 960x480; they are the same fractions of whatever panel
		// this is, so the logo stays clear of the words on a wider screen too.
		left, right := artW*500/960, artW-artW*40/960
		h := artH * 340 / 480
		w := sw * h / sh
		if w > right-left {
			w = right - left
			h = sh * w / sw
		}
		x := left + (right-left-w)/2
		target = image.Rect(x, (artH-h)/2, x+w, (artH+h)/2)
	} else {
		// Fill, cropping whichever way is longer.
		w, h := artW, sh*artW/sw
		if h < artH {
			w, h = sw*artH/sh, artH
		}
		target = image.Rect((artW-w)/2, (artH-h)/2, (artW-w)/2+w, (artH-h)/2+h)
	}
	picscale.CatmullRom.Scale(dst, target, src, sb, draw.Src)

	thumb := image.NewRGBA(image.Rect(0, 0, thumbSide, thumbSide))
	w, h := thumbSide, thumbSide
	if (sw > sh) == logo {
		h = sh * thumbSide / sw // fit the longer side (a logo), or fill with the shorter (a cover)
	} else {
		w = sw * thumbSide / sh
	}
	picscale.CatmullRom.Scale(thumb, image.Rect((thumbSide-w)/2, (thumbSide-h)/2, (thumbSide-w)/2+w, (thumbSide-h)/2+h), src, sb, draw.Src)
	return dst, thumb, nil
}
