//go:build !dot && !spot

package display

import (
	"image"
	"image/color"
	"image/draw"
	"strings"

	"golang.org/x/image/font"

	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
)

// nowPlaying is the idle screen while the radio plays or sits paused. Behind everything is a
// picture: the song's cover when the station's service names one, the station's logo when it
// does not, and a drawn stand-in when there is neither — notes for a music station, waves for
// talk. Over it: the weather top left, the time top right, the station, the song and who plays
// it across the middle, and what a tap does at the bottom.
func (r *renderer) nowPlaying(s scene) {
	r.marq.now, r.marq.still = s.now, s.showDrawer || s.appsPop || s.showSheet
	if s.modernMusic {
		r.modernNowPlaying(s)
		return
	}
	rd := s.radio
	r.background(rd)

	r.cornerClockDated(s)
	r.weatherCornerAt(s, false) // the time has the top right here

	station := rd.Now
	if station == "" {
		station = rd.Chosen
	}
	if station == "" {
		station = tr("drawer_radio")
	}
	label := tr("drawer_radio")
	if s.paused {
		label = tr("drawer_paused")
	} else if s.playing {
		label = tr("drawer_playing")
	}
	// A station asked for and not playing yet: the page is its own from the tap, and says it is on its
	// way. The song still named is the one before's, so it is left off until the station's own comes.
	starting := radioStarting(rd)
	if starting != "" {
		station, label = starting, tr("ui_starting")
	}

	headline, sub := station, ""
	if rd.Title != "" && starting == "" {
		// A song: the station joins the label, the song takes the middle.
		label += "  ·  " + station
		headline, sub = rd.Title, rd.Artist
	}
	timers := r.planNowPlayingTimers(s, false, starting == "" && s.musicPosition.Dur > 0)
	r.labelRow(s, label, starting == "", timers)
	if s.hasLyric && rd.Title != "" && starting == "" {
		r.lyricLines(s.lyric, rd, timers)
	} else {
		r.songLines(headline, sub, timers)
	}

	r.transportRow(s)
	r.drawNowPlayingTimers(timers)
}

// labelRow is the row over the song: what plays and from where, and to its right, when the song's
// source says how far into it it is (and bar), the bar the modern page has under its song, with the
// time gone at its left and the song's length at its right. The page has no room for it between the
// words and the buttons, which the lyrics fill. It is one to seek on when what plays can be moved from
// here (musicSeekRoute), and otherwise one that only shows.
func (r *renderer) labelRow(s scene, label string, bar bool, timers nowPlayingTimersPlan) {
	y := r.s(150)
	p := s.musicPosition
	if !bar || p.Dur <= 0 {
		maxW := r.w - 2*r.margin
		if cut := timers.clearX(y-capHeight(r.small), y+r.small.Metrics().Descent.Ceil()); cut > 0 {
			maxW = min(maxW, max(cut-r.margin, 0))
		}
		r.text(r.small, r.clipTo(r.small, label, maxW), r.margin, y, amber)
		return
	}
	// The label has the left half at least; the bar the rest, starting past the label's end.
	gap := r.s(32)
	label = r.clipTo(r.small, label, r.w/2-r.margin-gap)
	r.text(r.small, label, r.margin, y, amber)
	x0 := max(r.margin+r.width(r.small, label)+gap, r.w/2)
	elapsed := p.Now(s.now)
	total := musicTime(p.Dur)
	// Both ends as wide as the length, so the bar does not move as the time gone grows.
	w, room := r.width(r.tiny, total), r.s(14)
	mid := y - r.s(9) // level with the middle of the label's letters
	r.seekBar(s.musicSeek, x0+w+room, r.w-r.margin-w-room, mid, elapsed, p.Dur, ember, amber)
	r.text(r.tiny, musicTime(s.musicSeek.at(elapsed)), x0, mid+r.s(7), dim)
	r.text(r.tiny, total, r.w-r.margin-w, mid+r.s(7), dim)
}

// classicLineWidth returns the usable horizontal width for left-aligned text at baseline y with
// face, shortened when timer chips occupy that vertical band.
func (r *renderer) classicLineWidth(face font.Face, y int, timers nowPlayingTimersPlan) int {
	w := r.w - 2*r.margin
	m := face.Metrics()
	if cut := timers.clearX(y-max(capHeight(face), m.Ascent.Ceil()), y+m.Descent.Ceil()); cut > 0 {
		w = min(w, max(cut-r.margin, 0))
	}
	return w
}

// songLines is the middle of the page without words: the song (or the station) large, who plays it under.
func (r *renderer) songLines(headline, sub string, timers nowPlayingTimersPlan) {
	fullW := r.w - 2*r.margin
	y := r.s(225)
	if len(timers.chips) == 0 {
		face := r.title
		if r.width(face, headline) > fullW {
			face = r.body
		}
		lines := r.wrap(face, headline, fullW)
		if len(lines) > 2 {
			lines = []string{lines[0], strings.Join(lines[1:], " ")}
		}
		for _, line := range lines {
			r.marqueeText(face, line, r.margin, y, fullW, cream)
			y += r.s(56)
		}
		if sub != "" {
			r.marqueeText(r.body, sub, r.margin, y+r.s(6), fullW, dim)
		}
		return
	}

	// Timer chips are drawn on top after the text, so wrap and clip each row to its clear width.
	face := r.title
	firstW := r.classicLineWidth(face, y, timers)
	if r.width(face, headline) > firstW {
		face = r.body
		firstW = r.classicLineWidth(face, y, timers)
	}
	lines := r.wrap(face, headline, firstW)
	if len(lines) > 2 {
		lines = []string{lines[0], strings.Join(lines[1:], " ")}
	}
	for i, line := range lines {
		lineW := firstW
		if i > 0 {
			lineW = r.classicLineWidth(face, y, timers)
		}
		r.marqueeText(face, line, r.margin, y, lineW, cream)
		y += r.s(56)
	}
	if sub != "" {
		subY := y + r.s(6)
		r.marqueeText(r.body, sub, r.margin, subY, r.classicLineWidth(r.body, subY, timers), dim)
	}
}

// lyricLines is the middle of the page with the words: the song and who plays it on one line, the line
// being sung large under it, and the next one dim. Before the first line and in a long gap the large
// line is a mark, so the page does not look stuck.
func (r *renderer) lyricLines(l home.Lyric, rd home.Radio, timers nowPlayingTimersPlan) {
	width := r.w - 2*r.margin
	song := rd.Title
	if rd.Artist != "" {
		song += "  ·  " + rd.Artist
	}
	songY := r.s(200)
	songW := width
	if len(timers.chips) > 0 {
		songW = r.classicLineWidth(r.body, songY, timers)
	}
	r.text(r.body, r.clipTo(r.body, song, songW), r.margin, songY, dim)

	line := l.Line
	color := cream
	if line == "" {
		line, color = "· · ·", dim
	}
	y := r.s(268)
	if len(timers.chips) == 0 {
		face := r.title
		if r.width(face, line) > width && len(r.wrap(face, line, width)) > 2 {
			face = r.body
		}
		for i, part := range r.wrap(face, line, width) {
			if i == 2 {
				break
			}
			r.text(face, part, r.margin, y, color)
			y += r.s(54)
		}
		if l.Next != "" {
			r.text(r.body, r.clipTo(r.body, l.Next, width), r.margin, max(y, r.s(330))+r.s(6), dim)
		}
		return
	}

	face := r.title
	w0 := r.classicLineWidth(face, y, timers)
	w1 := r.classicLineWidth(face, y+r.s(54), timers)
	wrapped := r.wrap(face, line, w0)
	if len(wrapped) > 2 || (len(wrapped) == 2 && r.width(face, wrapped[1]) > w1) {
		face = r.body
		w0 = r.classicLineWidth(face, y, timers)
		w1 = r.classicLineWidth(face, y+r.s(54), timers)
		wrapped = r.wrap(face, line, w0)
	}
	if len(wrapped) > 2 {
		wrapped = []string{wrapped[0], strings.Join(wrapped[1:], " ")}
	}
	for i, part := range wrapped {
		lineW := w0
		if i > 0 {
			lineW = w1
		}
		r.text(face, r.clipTo(face, part, lineW), r.margin, y, color)
		y += r.s(54)
	}
	if l.Next != "" {
		nextY := max(y, r.s(330)) + r.s(6)
		r.text(r.body, r.clipTo(r.body, l.Next, r.classicLineWidth(r.body, nextY, timers)), r.margin, nextY, dim)
	}
}

// transportRow is the foot of the page: the rule, back, play or pause, forward, Done and the star.
func (r *renderer) transportRow(s scene) {
	// The three buttons: back, play or pause, and forward. What they do belongs to whoever is playing, so
	// a stream Music Assistant is carrying is paused and skipped by the server. A rule used to run across
	// here as well; the buttons' own rim and shadow separate the footer now, and it read as clutter.
	shuf, back, play, next, _, rep := r.musicRow(false, s.modes(), s.libraryWord)
	r.footControls(play.Min.Y - r.s(10))
	backIcon, nextIcon := skipIcons(s.spoken)
	r.transportButton(back, backIcon, false)
	if s.paused {
		r.transportButton(play, "play", true)
	} else {
		r.transportButton(play, "pause", true)
	}
	r.transportButton(next, nextIcon, false)
	r.drawModes(s, shuf, rep)
	r.volumeButtonDraw(s, false)
	r.musicFooter(s)
}

// volumeButton is the speaker that opens the volume slider (volume_slider_show.go): one step on from
// forward, round. On the page it is as tall as the three, smaller when Library's word leaves less room
// before it; on the modern page, the size of the three in their row.
func (r *renderer) volumeButton(modern bool, libraryWord string) image.Rectangle {
	_, _, next := r.musicButtons(modern)
	if modern {
		gap := r.s(24)
		return image.Rect(next.Max.X+gap, next.Min.Y, next.Max.X+gap+next.Dx(), next.Max.Y)
	}
	x := next.Max.X + r.s(14)
	size := next.Dy()
	if libraryWord != "" {
		size = min(size, r.libraryButton(libraryWord, false).Min.X-r.s(12)-x)
	}
	size = max(size, r.s(36))
	y := next.Min.Y + (next.Dy()-size)/2
	return image.Rect(x, y, x+size, y+size)
}

// volumeButtonDraw draws the speaker, in the page's own look: the modern page's dark round button, or
// the program's.
func (r *renderer) volumeButtonDraw(s scene, modern bool) {
	_, _, _, _, b, _ := r.musicRow(modern, s.modes(), s.libraryWord)
	if modern {
		surface, ink := color.RGBA{32, 42, 54, 255}, color.RGBA{242, 246, 250, 255}
		r.roundRect(b, b.Dy()/2, r.pressFill(b, surface, ink))
		r.iconIn(b, "volume-high", 28, ink)
		return
	}
	col := r.buttonFace(b, float64(b.Dy())/2, btnSecondary)
	r.iconIn(b, "volume-high", 28, col)
}

func (r *renderer) musicFooter(s scene) {
	// Stop, in the corner the buttons leave: the music ends and the screen goes back to the clock. It
	// said Done, which reads as putting the page away, and what it does is end the music; it still says
	// Done over another room's player, which it only puts away (musicEndWord). A
	// pause keeps this page up with play on it, and so does a stop from Music Assistant, which looks
	// the same from here, so the page needs its own way out.
	done := r.doneButton()
	doneCol := r.buttonFace(done, float64(done.Dy())/2, btnSecondary)
	// The sheet's button face, not this page's small text: a button drawn from one place has to be
	// labeled from one place, or the same control is two sizes on two screens. The baseline is the
	// sheet's too, from pillButton.
	doneFace := r.faces().button
	word := r.fit(doneFace, musicEndWord(), done.Dx()-r.s(16))
	r.text(doneFace, word, done.Min.X+(done.Dx()-r.width(doneFace, word))/2, done.Min.Y+done.Dy()/2+r.s(8), doneCol)

	// The star saves what is playing to favorites, and fills in once it has.
	fav, queue := r.musicSideButtons(s.queue, s.spoken)
	if !s.noStar {
		r.buttonFace(fav, float64(fav.Dy())/2, btnSecondary)
		// The icon font's star, not one drawn as a polygon: the same outline the rest of the program would
		// draw, and filled in once the station is saved.
		starIcon := "star-outline"
		starColor := color.RGBA{0x9a, 0x8c, 0x7a, 0xff}
		if s.faved {
			starIcon, starColor = "star", amber
		}
		r.iconIn(fav, starIcon, transportIcon, starColor)
	}

	// Library: back to the music library, as it was left.
	if s.libraryWord != "" {
		b := r.libraryButton(s.libraryWord, s.modernMusic)
		col := r.buttonFace(b, float64(b.Dy())/2, btnSecondary)
		icon, gap := r.s(24), r.s(8)
		x := b.Min.X + (b.Dx()-icon-gap-r.width(doneFace, s.libraryWord))/2
		r.mdiIcon("bookshelf", x, b.Min.Y+(b.Dy()-icon)/2, 24, col)
		r.text(doneFace, s.libraryWord, x+icon+gap, b.Min.Y+b.Dy()/2+r.s(8), col)
	}
	if !queue.Empty() {
		col := r.buttonFace(queue, float64(queue.Dy())/2, btnSecondary)
		r.mdiIconIn("playlist-play", queue, 32, col)
	}
	// An audiobook's or an episode's playback speed, which a tap steps on.
	r.drawSpeed(s)
	r.drawSeek(s)
}

// libraryButton is the Library button with word on it, level with Done and as wide as its word needs:
// at the right end of the foot, or beside the star on the modern page, whose three buttons sit low
// enough on a Show 5 to meet one at the right end.
func (r *renderer) libraryButton(word string, modern bool) image.Rectangle {
	done := r.doneButton()
	w := max(r.width(r.faces().button, word)+r.s(24)+r.s(8)+2*r.s(20), done.Dx())
	if modern {
		x := r.favButton().Max.X + r.s(12)
		return image.Rect(x, done.Min.Y, x+w, done.Max.Y)
	}
	return image.Rect(r.w-r.margin-w, done.Min.Y, r.w-r.margin, done.Max.Y)
}

// queueShown is whether the page has the Queue button: Library is there (libraryWord) and what plays
// is a Music Assistant track, whose queue is what comes next. AirPlay, Bluetooth and a station of this
// device's own have nothing in that queue, so the button opened an empty or unrelated list (#700). A
// followed player keeps it, as it had it: the library may be what started that player's music.
func queueShown(libraryWord string, rd home.Radio) bool {
	return libraryWord != "" && (rd.MA || rd.Followed)
}

// musicSideButtons gives drawing and touch the same Favorites and Queue positions. When Queue is
// shown (queueShown), the two icons share the Favorites button's usual space beside Done.
func (r *renderer) musicSideButtons(queueOn, spoken bool) (fav, queue image.Rectangle) {
	fav = r.favButton()
	if !queueOn || spoken {
		return fav, queue
	}
	gap := r.s(12)
	size := (fav.Dx() - gap) / 2
	top := fav.Min.Y + (fav.Dy()-size)/2
	return image.Rect(fav.Min.X, top, fav.Min.X+size, top+size),
		image.Rect(fav.Max.X-size, top, fav.Max.X, top+size)
}

// buttonReach is one of the now-playing page's buttons grown to what a finger on it hits: a little to
// each side, less than half the least gap between two of them, and more above and below. A tap that
// misses every button plays or pauses, so a near miss of Done used to pause the music.
func (r *renderer) buttonReach(b image.Rectangle) image.Rectangle {
	return image.Rect(b.Min.X-r.s(5), b.Min.Y-r.s(12), b.Max.X+r.s(5), b.Max.Y+r.s(12))
}

// favButton is the star, beside Done.
func (r *renderer) favButton() image.Rectangle {
	done := r.doneButton()
	return image.Rect(done.Max.X+r.s(12), done.Min.Y, done.Max.X+r.s(12)+done.Dx(), done.Max.Y)
}

// doneButton is the now-playing screen's way out, at the foot on the left, level with the three.
func (r *renderer) doneButton() image.Rectangle {
	w, h := r.s(110), r.s(54)
	y := r.h - r.s(26) - h
	return image.Rect(r.margin, y, r.margin+w, y+h)
}

// transportButtons are the three soft buttons at the foot of the now-playing screen: back, play or pause,
// and forward. They are laid out from the middle so they sit under the text wherever it ends, and from
// the panel's own size, because this page is drawn on the Show 8 as well: a width that fits the Show 5 is
// a third of a wider screen with the marks stranded in the corner of it.
func (r *renderer) transportButtons() (back, play, next image.Rectangle) {
	w, h, gap := r.s(96), r.s(54), r.s(14)
	x := (r.w - (3*w + 2*gap)) / 2
	y := r.h - r.s(26) - h
	back = image.Rect(x, y, x+w, y+h)
	play = image.Rect(x+w+gap, y, x+2*w+gap, y+h)
	next = image.Rect(x+2*(w+gap), y, x+3*w+2*gap, y+h)
	return back, play, next
}

// transportIcon is the size a transport icon is drawn at, the size the media sheet draws these same
// controls at: small enough for the strip's circles and the page's pills both. closeIcon is the cross on
// the strip's way out, a smaller button than the three.
const (
	transportIcon = 32
	closeIcon     = 20
)

// transportButton draws one of the transport controls: the button the rest of the program draws, in the
// accent for the one in the middle, with the icon font's mark for that control. The names are the media
// sheet's, so the two screens show the same three buttons — and a glyph from the font is antialiased at
// any size, which the rows this page used to paint its own marks from were not.
func (r *renderer) transportButton(b image.Rectangle, icon string, accent bool) {
	style := btnSecondary
	if accent {
		style = btnPrimary
	}
	col := r.buttonFace(b, float64(b.Dy())/2, style)
	r.iconIn(b, icon, transportIcon, col)
}

// iconIn draws an icon-font glyph centered in b: the one place the transport marks, the star and the
// strip's cross take their position from. mdiIconIn does it by the glyph's own ink, which is the only
// thing that works for icons whose ink does not sit where a font's baseline puts text.
func (r *renderer) iconIn(b image.Rectangle, name string, size int, col color.RGBA) {
	r.mdiIconIn(name, b, size, col)
}

// background paints the picture behind the now-playing text, toned down so the text reads.
func (r *renderer) background(rd home.Radio) {
	if rd.Art != nil {
		// Over the ground, so a logo's empty surround stays the theme's color; then a wash of the
		// ground color: covers stay recognizable, logos sit back, text stays legible.
		alpha := uint8(150)
		if rd.Logo {
			alpha = 120
		}
		if r.playCover.hides(rd.Art, r.dst.Rect) {
			r.playCover.lay(r.dst, rd.Art, washOf(walnut, alpha))
			return
		}
		draw.Draw(r.dst, r.dst.Rect, rd.Art, rd.Art.Bounds().Min, draw.Over)
		washOver(r.dst, r.dst.Rect, washOf(walnut, alpha))
		return
	}
	// No picture from the service: a drawn one, faint, on the right where the text is not.
	r.standIn(rd.Music)
}

// playCover is a cover with its wash on, kept while it stays the same one (washedArt): the page is drawn
// every second. Only one that hides the ground is, which most are.
type playCover struct {
	washedArt
	seen  *image.RGBA // the last one asked about, and whether it is opaque
	solid bool
}

// hides is whether art covers a canvas of size rect with nothing of the ground showing through.
func (c *playCover) hides(art *image.RGBA, rect image.Rectangle) bool {
	if c.seen != art {
		c.seen, c.solid = art, art.Opaque()
	}
	return c.solid && art.Rect.Dx() >= rect.Dx() && art.Rect.Dy() >= rect.Dy()
}

// playArt is the drawn picture (standIn) as it was last made: the part of its layer with anything on it.
type playArt struct {
	key   playArtKey
	layer *image.RGBA
}

// playArtKey is everything the drawn picture depends on.
type playArtKey struct {
	bounds     image.Rectangle
	w, h       int
	music      bool
	ink, theme color.RGBA
}

// standIn lays the drawn picture over the canvas, as faded(28) would. The page is drawn every second while
// the radio plays, and a layer of the whole canvas made and laid each time was two thirds of that (190 ms on
// the ThinkSmart View): so the layer is kept, and only the part with anything on it is laid.
func (r *renderer) standIn(music bool) {
	key := playArtKey{r.dst.Bounds(), r.w, r.h, music, amber, walnut}
	if r.playArt.layer == nil || r.playArt.key != key {
		real := r.dst
		r.dst = image.NewRGBA(real.Bounds())
		r.drawStandIn(music)
		layer := r.dst
		r.dst = real
		kept := image.NewRGBA(paintedRect(layer))
		draw.Draw(kept, kept.Rect, layer, kept.Rect.Min, draw.Src)
		r.playArt = playArt{key, kept}
	}
	l := r.playArt.layer
	draw.DrawMask(r.dst, l.Rect, l, l.Rect.Min, image.NewUniform(color.Alpha{A: 28}), image.Point{}, draw.Over)
}

// paintedRect is the smallest rectangle holding every pixel of m that is not clear.
func paintedRect(m *image.RGBA) image.Rectangle {
	var in image.Rectangle
	for y := m.Rect.Min.Y; y < m.Rect.Max.Y; y++ {
		row := m.Pix[m.PixOffset(m.Rect.Min.X, y):][:4*m.Rect.Dx()]
		first, last := -1, -1
		for x := 0; x < m.Rect.Dx(); x++ {
			if row[4*x+3] != 0 {
				if first < 0 {
					first = x
				}
				last = x
			}
		}
		if first >= 0 {
			in = in.Union(image.Rect(m.Rect.Min.X+first, y, m.Rect.Min.X+last+1, y+1))
		}
	}
	return in
}

// drawStandIn paints the drawn picture at full strength: notes for a music station, waves for talk.
func (r *renderer) drawStandIn(music bool) {
	s := r.s
	cx, cy := r.w-s(260), r.h/2
	if music {
		// Two notes: heads, stems and a beam.
		r.disc(cx-s(70), cy+s(90), s(34), amber)
		r.disc(cx+s(80), cy+s(70), s(34), amber)
		r.stroke(cx-s(42), cy+s(80), cx-s(42), cy-s(120), s(14), amber)
		r.stroke(cx+s(108), cy+s(60), cx+s(108), cy-s(140), s(14), amber)
		r.stroke(cx-s(48), cy-s(120), cx+s(114), cy-s(140), s(30), amber)
		return
	}
	// Talk: rings going out from a transmitter dot, largest first so each ring shows.
	for _, rad := range []int{190, 130, 70} {
		r.disc(cx, cy, s(rad+9), amber)
		r.disc(cx, cy, s(rad-9), walnut)
	}
	r.disc(cx, cy, s(22), amber)
}
