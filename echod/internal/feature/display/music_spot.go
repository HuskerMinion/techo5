//go:build spot

package display

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"strings"
	"time"

	"golang.org/x/image/font"

	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
)

// Music on the round screen. While something plays or sits paused the idle face is now playing:
// the cover (or the station's logo) fills the circle behind the song, the artist and the station, a
// tap plays or pauses and a sideways swipe steps to the next station on the list. Music on the dial
// opens the station list, a ring you turn to scroll: a tap plays the one in the middle, a tap on the
// list's name at the top changes list (Home Assistant's favorites, stations near you, popular
// worldwide), and while anything plays the first row stops it.
//
// The rain map is the weather face's other side: a sideways swipe there turns between the forecast
// and the radar, and "radar" by voice opens it.

const (
	// radioIdle is how long the station list stays up untouched; radioCueFor how long Home
	// Assistant naming a station holds the now-playing face before its stream arrives.
	radioIdle   = 15 * time.Second
	radioCueFor = 20 * time.Second

	// radarStep is how long each frame of the rain map's loop shows; the newest holds for three.
	radarStep = 600 * time.Millisecond
)

var (
	colMusic = color.RGBA{60, 203, 127, 255}
	colRadar = color.RGBA{64, 214, 230, 255}
)

// radioRows is the station list as the ring shows it: a stop row first while anything plays.
func radioRows(rd home.Radio, active bool) []string {
	if !active {
		return rd.Stations
	}
	return append([]string{stopRow}, rd.Stations...)
}

const stopRow = "\x00stop"

// musicState is what the room's music is doing: this player's own stream, or the one it carries for
// Music Assistant when that is what is being heard. The face is drawn from it and taps are matched
// against it, so the rows a finger lands on are the rows on the screen.
func musicState() (playing, paused bool) { return media.Get().ScreenState() }

// stopMusic ends what plays, radio or otherwise, so the face goes back to the clock. What "stop" means
// for whoever has the music is home's to decide — a stream this device did not start is asked to stop,
// and its own is ended rather than paused — so this asks home rather than working it out again here. The
// gate used to be this player's own stream, which a carried one never satisfies: the row did nothing at
// all while Music Assistant was playing.
func stopMusic() {
	if home.Following() {
		home.Get().DismissFollowed() // another room's player: put away, not stopped
		return
	}
	home.Get().Stop()
}

// doneAt is the face's Done: left of play and pause and a little higher, where a thumb finds it and the
// circle still has room for it. Level with play it reached 234 px from the center, into the ring at the
// rim (222 to 236) that shows a timer or the microphone off, and hid some 15 degrees of it.
const doneX, doneY, doneR = center - 84.0, 408.0, 25.0

// onDone reports whether a tap at x, y is on Done.
func onDone(x, y int) bool {
	dx, dy := float64(x)-doneX, float64(y)-doneY
	// The pill is two discs and the band between them; a little slack round it for a thumb.
	return dx >= -(18+doneR+8) && dx <= 18+doneR+8 && dy >= -(doneR+8) && dy <= doneR+8
}

// playY is the height of the face's play and pause.
const playY = 420.0

// onPlay is whether a finger at x, y is on the play button itself, with Done's slack round it: a tap
// anywhere but Done and the star plays or pauses, but only the button shows the finger.
func onPlay(x, y int) bool {
	dx, dy := float64(x)-center, float64(y)-playY
	return !onDone(x, y) && !onStar(x, y) && dx*dx+dy*dy <= (25+8)*(25+8)
}

// togglePlay is a tap on now playing. It goes the way the Show's tap goes, which is the only way it can
// work for a carried stream: this player's own stream is not what is playing, so asking it to pause
// would do nothing at all.
func togglePlay() {
	transport(media.TransportToggle)
}

// showsNowPlaying is whether the idle face belongs to music: something playing or paused, or a
// station Home Assistant just named that is still on its way.
func (d *Display) showsNowPlaying() bool {
	// A stream this player is only carrying is still what the room is doing, so the face is its as
	// much as the radio's: the state it draws was already being worked out and only this gate was
	// missing, because a carried stream never satisfies Playing().
	if media.Get().ExternalShowing() || home.Following() {
		return true
	}
	if _, _, _, ok := media.Get().Held(); ok {
		return true
	}
	// An add-on home face stays up over audio it started itself (media.play), and (with radio1)
	// built-in radio when it also holds radio.control. External streams, followed rooms and held
	// streams still win above.
	if faceID, ok := addonFaceID(clockStyle()); ok && faceShowsMedia(faceID) {
		return false
	}
	if playing, paused := media.Get().Playing(); playing || paused {
		return true
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return time.Since(d.radioCue) < radioCueFor
}

// musicTap is musicTapAt for the face as last drawn.
func (d *Display) musicTap(m home.PlayModes, x, y int) musicTap {
	d.mu.Lock()
	noStar := d.showingNoStar
	d.mu.Unlock()
	if t := musicTapAt(m, x, y); t != tapStar || !noStar {
		return t
	}
	return tapPlay
}

// noteModes keeps the Shuffle and Repeat the frame's Now Playing face draws, for the taps on them.
func (d *Display) noteModes(nowPlaying bool, m home.PlayModes) {
	if !nowPlaying {
		m = home.PlayModes{}
	}
	d.mu.Lock()
	d.showingModes = m
	d.mu.Unlock()
}

// musicTap is what a tap on the Now Playing face does.
type musicTap int

const (
	tapPlay musicTap = iota // anywhere else: play or pause
	tapRepeat
	tapSpeaker
	tapDone
	tapStar
	tapShuffle
)

// musicTapAt is what a tap at x, y on the Now Playing face does, with the Shuffle and Repeat buttons m
// drawn. Repeat is asked before the speaker, whose slack it shares.
func musicTapAt(m home.PlayModes, x, y int) musicTap {
	switch {
	case m.RepeatShown() && onRepeat(x, y):
		return tapRepeat
	case onSpeaker(x, y):
		return tapSpeaker
	case onDone(x, y):
		return tapDone
	case onStar(x, y):
		return tapStar
	case m.ShuffleShown() && onShuffle(x, y):
		return tapShuffle
	}
	return tapPlay
}

// musicFaceUp is whether the face a tap lands on is now playing: music wanting it, and not quiet so
// long that the clock has taken the face back (musicAway), where a tap is the clock's again. Nor while
// the light before an alarm has the face (the frame gives it the light then, techo5-spot#17): a tap
// there is the light's, to let go of it, not a pause for the music playing on under it.
func (d *Display) musicFaceUp() bool {
	if !d.showsNowPlaying() || sunriseProgress(time.Now()) > 0 {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return !d.musicAway
}

// nowPlayingUp is whether the face is Now Playing, for a swipe's volume to be the followed player's.
func (d *Display) nowPlayingUp() bool {
	if !d.musicFaceUp() {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.viewIdleLocked() && !d.menuOpen && !d.sheetOpen
}

// pickStation is a tap on the station list: stop, or play the row.
func pickStation(sel int) {
	rd := home.Get().Radio()
	playing, paused := musicState()
	rows := radioRows(rd, playing || paused)
	if sel < 0 || sel >= len(rows) {
		return
	}
	if rows[sel] == stopRow {
		stopMusic()
		return
	}
	home.Get().Play(rows[sel])
}

// nowPlayingFace is the idle face while music plays or waits paused, laid out as the Show's: the time
// and date along the top, the station's picture (the song's cover when it has one, else the station's
// logo) in the middle, then the station, the song and the artist.
func (r *roundRenderer) nowPlayingFace(s roundScene) {
	rd := s.radio
	r.centered(r.title, clockText(s.now), 84, colText)
	r.dateWeather(s.weather, s.now, 114)

	const artY, artR = 200.0, 72.0
	r.discAt(center, artY, artR+3, color.RGBA{44, 50, 60, 255})
	if rd.Thumb != nil {
		if rd.Logo {
			r.discAt(center, artY, artR, color.RGBA{236, 240, 244, 255}) // a logo reads best on white
		}
		r.discImage(rd.Thumb, center, artY, artR)
	} else {
		r.discAt(center, artY, artR, color.RGBA{24, 28, 34, 255})
		r.notesMark(center, artY, 38, colMusic)
	}
	if s.paused {
		// Paused: the picture dims under a play mark.
		r.discAt(center, artY, artR, color.RGBA{0, 0, 0, 140})
		r.triangle(center-16, artY-26, center-16, artY+26, center+28, artY, colText)
	}

	station := currentStation(rd)
	if station == "" {
		station = tr("music")
	}
	label := tr("ui_playing")
	if s.paused {
		label = tr("ui_paused")
	}
	label = r.musicLabel(label, station)
	r.centered(r.label, label, 304, colMusic)
	if rd.Title != "" {
		r.centered(r.title, clip(r.title, r, rd.Title, 350), 340, colText)
		if rd.Artist != "" {
			r.centered(r.body, clip(r.body, r, rd.Artist, 330), 370, colDim)
		}
	} else {
		r.centered(r.title, clip(r.title, r, station, 350), 344, colText)
	}
	// Done on the left: the music ends and the face goes back to the clock. A pause keeps this face up
	// with play on it, and so does a stop from Music Assistant, which looks the same from here.
	// Each of the three shows a finger on it as a tap finds it (onDone, onStar, and the rest is play).
	at := r.press.at
	button := color.RGBA{36, 42, 52, 255}
	done := r.pressTinted(r.press.on && onDone(at.X, at.Y), button, colText)
	r.discAt(doneX-18, doneY, doneR, done)
	r.discAt(doneX+18, doneY, doneR, done)
	r.line(doneX-18, doneY, doneX+18, doneY, 2*doneR, done)
	r.centered2(r.small, clip(r.small, r, musicEndWord(), 2*18+2*doneR-12), int(doneX), int(doneY)+6, colText)
	// The star on the right saves what is playing to favorites, and fills in once it has.
	if !s.noStar {
		r.discAt(starX, starY, starR, r.pressTinted(r.press.on && onStar(at.X, at.Y), button, colText))
		starColor := color.RGBA{150, 158, 170, 255}
		if s.faved {
			starColor = colMusic
		}
		r.starMark(starX, starY, 14, starColor)
	}
	// The speaker beside the picture opens the ring for the volume (volume_spot.go).
	r.discAt(speakerX, speakerY, speakerR, r.pressTinted(r.press.on && onSpeaker(at.X, at.Y), button, colText))
	r.speakerMark(speakerX, speakerY, colText)
	r.modeMarks(rd.Modes)
	// Play or pause at the bottom; a tap anywhere else does the same.
	const by = playY
	r.discAt(center, by, 25, r.pressTinted(r.press.on && onPlay(at.X, at.Y), button, colText))
	if s.paused {
		r.triangle(center-8, by-13, center-8, by+13, center+14, by, colText)
	} else {
		r.line(center-7, by-11, center-7, by+11, 6, colText)
		r.line(center+7, by-11, center+7, by+11, 6, colText)
	}
}

// musicLabel formats the Spot's narrow (330 px) source line. When a compound source such as
// "Music Assistant  ·  YES 933" does not fit alongside the state word, drop everything through
// the last separator so the station itself is shown ("PLAYING · YES 933") instead of clipping
// the station off the end.
func (r *roundRenderer) musicLabel(state, station string) string {
	full := state + " · " + upper(station)
	if r.width(r.label, full) <= 330 {
		return full
	}
	if i := strings.LastIndex(station, "·"); i >= 0 {
		if tail := strings.TrimSpace(station[i+len("·"):]); tail != "" {
			return clip(r.label, r, state+" · "+upper(tail), 330)
		}
	}
	return clip(r.label, r, full, 330)
}

// notesMark is two beamed notes, centered at x, y, u half their size.
func (r *roundRenderer) notesMark(x, y, u float64, c color.RGBA) {
	w := math.Max(u*0.12, 2.5)
	r.discAt(x-0.55*u, y+0.55*u, 0.28*u, c)
	r.discAt(x+0.45*u, y+0.4*u, 0.28*u, c)
	r.line(x-0.3*u, y+0.5*u, x-0.3*u, y-0.6*u, w, c)
	r.line(x+0.7*u, y+0.35*u, x+0.7*u, y-0.75*u, w, c)
	r.line(x-0.3*u, y-0.6*u, x+0.7*u, y-0.75*u, w*2, c)
}

// radioList is the station list's ring.
func (r *roundRenderer) radioList(s roundScene) {
	r.clear()
	rd := s.radio
	rows := radioRows(rd, s.playing || s.paused)
	r.sourceButtons(rd)

	switch {
	case len(rows) == 0 && rd.Loading:
		r.centered(r.title, tr("ui_loading"), 250, colDim)
		return
	case len(rows) == 0:
		msg := tr("ui_no_stations")
		if rd.Problem != "" {
			msg = rd.Problem
		} else if !rd.Configured {
			msg = tr("ui_radio_needs_a_home_assistant_token")
		}
		r.paragraph(r.body, msg, 230, colDim, 3)
		return
	}

	// A stop in a grouped room stops the group, so the ring says so. There is no second line to put it on
	// here, so it goes in the hint under the name, where the gesture is spelled out anyway.
	grouped := rd.Grouped
	sel := min(max(s.radioSel, 0), len(rows)-1)
	name := func(i int) string {
		if rows[i] == stopRow {
			return tr("drawer_stop_music")
		}
		return rows[i]
	}
	cur := currentStation(rd)
	r.centered(r.small, fmt.Sprintf(tr("level_of"), sel+1, len(rows)), 150, colDim)
	if sel > 0 {
		r.centered(r.body, clip(r.body, r, name(sel-1), 300), 200, colDim)
	}
	col := colText
	if rows[sel] == stopRow {
		col = colMuted
	} else if strings.EqualFold(rows[sel], cur) {
		col = colMusic
	}
	y := r.paragraph(r.title, name(sel), 262, col, 2)
	if sel+1 < len(rows) {
		r.centered(r.body, clip(r.body, r, name(sel+1), 300), max(y+14, 318), colDim)
	}
	hint := tr("drawer_turn_tap_to_play")
	if rows[sel] == stopRow {
		hint = tr("drawer_turn_tap_to_stop")
		if grouped {
			hint = tr("drawer_turn_tap_to_stop_all_rooms")
		}
	}
	r.centered(r.small, clip(r.small, r, hint, chord(382)-56), 392, colDim)

	// Where in the list, round the ring.
	const from, span = 1.25 * math.Pi, 1.5 * math.Pi
	frac := 0.0
	if len(rows) > 1 {
		frac = float64(sel) / float64(len(rows)-1)
	}
	r.ringAt(center, center, 196, 202, from, from+span, color.RGBA{44, 50, 60, 255})
	kx, ky := center+199*math.Sin(from+span*frac), center-199*math.Cos(from+span*frac)
	r.discAt(kx, ky, 11, colMusic)
}

// sourceButtons are the lists along the top of the station list, the one shown lit: a tap on one
// shows it.
func (r *roundRenderer) sourceButtons(rd home.Radio) {
	sources := home.RadioSources()
	if len(sources) < 2 {
		r.centered(r.label, upper(home.SourceLabel(rd.Source)), 118, colMusic)
		return
	}
	pressed := ""
	if r.press.on {
		pressed = sourceAt(r.press.at.X, r.press.at.Y) // the one a tap at the finger shows
	}
	for i, src := range sources {
		x0, x1 := sourceButton(i, len(sources))
		name := clip(r.label, r, shortSource(src), x1-x0-32)
		cx := (x0 + x1) / 2
		if src == rd.Source {
			r.line(float64(x0+14), sourceY, float64(x1-14), sourceY, 30, r.pressTinted(src == pressed, colMusic, colBackground))
			r.centered2(r.label, name, cx, sourceY+7, colBackground)
		} else {
			r.line(float64(x0+14), sourceY, float64(x1-14), sourceY, 30, r.pressTinted(src == pressed, color.RGBA{36, 42, 52, 255}, colText))
			r.centered2(r.label, name, cx, sourceY+7, colText)
		}
	}
}

// sourceY is the source buttons' row; sourceButton the x span of button i of n.
const sourceY = 120

func sourceButton(i, n int) (x0, x1 int) {
	const width = 360
	w := width / n
	x0 = center - width/2 + i*w
	return x0, x0 + w
}

// sourceAt is which list button a tap at x, y is on, or "".
func sourceAt(x, y int) string {
	sources := home.RadioSources()
	if len(sources) < 2 || y < sourceY-26 || y > sourceY+26 {
		return ""
	}
	for i, src := range sources {
		if x0, x1 := sourceButton(i, len(sources)); x >= x0 && x < x1 {
			return src
		}
	}
	return ""
}

func shortSource(src string) string {
	switch src {
	case "local":
		return tr("ui_local")
	case "popular":
		return tr("ui_popular")
	}
	return tr("drawer_favorites")
}

// clip shortens a line to fit width pixels in face.
func clip(face font.Face, r *roundRenderer, s string, width int) string {
	if r.width(face, s) <= width {
		return s
	}
	return clipRunes(s, 1, func(line string) bool { return r.width(face, line) <= width })
}

// radarFace is the rain map filling the circle, home marked in the middle, the loop's time on top
// and the credits the map's sources ask for at the bottom.
func (r *roundRenderer) radarFace(s roundScene) {
	r.clear()
	v := s.radar
	if len(v.Frames) == 0 {
		r.centered(r.label, tr("ui_radar_variant"), 150, colRadar)
		msg := tr("loading_the_rain_map")
		if !v.Loading && v.Problem != "" {
			msg = tr("no_rain_map") + v.Problem
		}
		r.paragraph(r.body, msg, 240, colDim, 3)
		r.centered(r.small, tr("ui_swipe_for_the_forecast"), 400, colDim)
		return
	}
	n := len(v.Frames)
	cycle := int64(n+2) * radarStep.Milliseconds()
	i := int(s.now.UnixMilli() % cycle / radarStep.Milliseconds())
	if i >= n {
		i = n - 1
	}
	f := v.Frames[i]
	r.coverCircle(f.Image, false)

	// Placed as coverCircle placed the map: scaled to cover, centered.
	sw, sh := f.Image.Bounds().Dx(), f.Image.Bounds().Dy()
	scale := math.Max(float64(side)/float64(sw), float64(side)/float64(sh))
	offX, offY := (float64(sw)-float64(side)/scale)/2, (float64(sh)-float64(side)/scale)/2
	lim := float64(rimIn - 6)
	inCircle := func(x, y int) bool { return math.Hypot(float64(x)-center, float64(y)-center) <= lim }
	alertShapes(r.dst, v, s.alerts.Near, image.Pt(int(offX), int(offY)), scale, inCircle, &r.shapes)

	// Home: the frame is centered on it, and the circle crops round the middle.
	r.ringAt(center, center, 6, 10, 0, 2*math.Pi, color.RGBA{0, 0, 0, 200})
	r.ringAt(center, center, 7, 9, 0, 2*math.Pi, colRadar)

	// The towns inside the circle.
	places := make([]home.RadarPlace, 0, len(v.Places))
	for _, p := range v.Places {
		p.At = image.Pt(int((float64(p.At.X)-offX)*scale), int((float64(p.At.Y)-offY)*scale))
		places = append(places, p)
	}
	boxIn := func(b image.Rectangle) bool {
		for _, c := range []image.Point{b.Min, {b.Max.X, b.Min.Y}, {b.Min.X, b.Max.Y}, b.Max} {
			if !inCircle(c.X, c.Y) {
				return false
			}
		}
		return true
	}
	keep := []image.Rectangle{
		image.Rect(0, 40, side, 84), image.Rect(0, 404, side, 436), image.Rect(0, radarPillY-4, side, radarPillY+36),
		image.Rect(int(center)-14, int(center)-14, int(center)+14, int(center)+14),
	}
	drawPlaces(r.dst, r.small, places, keep, boxIn, 6)

	label := tr("ui_radar") + " " + clockHM(f.At.Local())
	if i == n-1 {
		label += " (" + tr("ui_radar_latest") + ")"
	}
	w := r.width(r.label, label)
	r.line(float64(center-w/2-10), 62, float64(center+w/2+10), 62, 32, color.RGBA{0, 0, 0, 160})
	r.centered(r.label, label, 69, colText)
	r.alertPill(s.alerts.Here, radarPillY)
	if credit := v.Short; credit != "" {
		cw := r.width(r.tiny, credit)
		r.line(float64(center-cw/2-8), 420, float64(center+cw/2+8), 420, 24, color.RGBA{0, 0, 0, 160})
		r.centered(r.tiny, credit, 425, colDim)
	}
}
