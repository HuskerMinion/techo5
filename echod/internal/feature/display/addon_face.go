//go:build !dot

package display

import (
	"fmt"
	"image"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addonhost"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addons"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/touch"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
	"golang.org/x/image/font"
)

// Home faces from add-ons (face1, pkg/addonapi/face.go): an installed add-on granted screen.face is
// listed at the end of Clock style as "Name (Add-on)", stored in config.Screen.ClockStyle as
// "addon:<id>". It stays listed while installed (running or not) so restarts keep the owner's
// choice; removing the add-on or taking back screen.face resets Clock style to Classic (""), once
// the add-on supervisor has finished loading from disk.
//
// When a face is due in the clock's place, the display draws the add-on's page scene on the whole
// screen with no name bar and no close button, keeps the device's own pill where the clock has it,
// and optionally draws a small time overlay when addon.json sets "face": {"time": true}. While the
// add-on is not running, has crashed, or has not set a scene yet, the device draws the Classic clock
// and keeps the choice so the screen is never blank or half-drawn.

// addonFacePrefix starts a ClockStyle value that is an add-on's home face: "addon:<id>". Built-in
// styles are lowercase words without a colon.
const addonFacePrefix = "addon:"

// addonFaceID returns the add-on id from a ClockStyle value, and whether it names an add-on face.
func addonFaceID(v string) (string, bool) {
	id, ok := strings.CutPrefix(v, addonFacePrefix)
	return id, ok && id != ""
}

// isAddonFace reports whether a ClockStyle value names an add-on home face.
func isAddonFace(v string) bool {
	_, ok := addonFaceID(v)
	return ok
}

// faceFallbackWait is how long a running face add-on has to set a scene after its face becomes due
// before the display logs that Classic clock fallback is holding its place. Classic clock is drawn
// throughout whenever no scene is set so the screen is never blank. A variable, for tests.
var faceFallbackWait = 10 * time.Second

// builtInRadioActive reports whether what is playing on this device is a built-in radio station
// (never a followed room and never a carried external stream); a variable for tests.
var builtInRadioActive = func() bool {
	return !home.Following() && !media.Get().Carried() && (media.Get().Live() || home.Get().StationClaiming())
}

// faceKeepsRadio is the hook for radio1: when an add-on granted both screen.face and radio.control
// is the chosen home face and a built-in radio station is playing, the face stays up instead of
// yielding to Now Playing.
var faceKeepsRadio = func(faceID string) bool {
	if faceID == "" || !builtInRadioActive() {
		return false
	}
	h := addonFaceHost()
	return h != nil && h.HasRadioControl(faceID)
}

// faceHost is the part of addonhost.Host add-on home faces read and update.
type faceHost interface {
	FaceAddons() []addonhost.FaceAddon
	FacesLoaded() bool
	SetFaceState(chosenID string, shown bool, reason string)
	OwnsAudio(id string) bool
	HasRadioControl(id string) bool
}

// addonFaceHost is the device's add-on host, or nil where add-ons do not run; a variable for tests.
var addonFaceHost = func() faceHost {
	if !addons.Here {
		return nil
	}
	return addonhost.Get()
}

// addonFaceTable is Clock style with the installed add-on faces after the built-in styles, plus
// whether each face asks for the device's small time overlay. Rebuilt whenever installed add-ons
// change, and read lock-free on the draw path.
type addonFaceTable struct {
	all       []clockStyleChoice
	showTime  map[string]bool
	ownTimers map[string]bool
	ownMusic  map[string]bool
	names     map[string]string
}

// addonFacesNow is the table in force; nil until refreshed with at least one add-on face.
var addonFacesNow atomic.Pointer[addonFaceTable]

// addonFace holds the display hooks needed by refreshAddonFaces, under mu.
var addonFace struct {
	mu   sync.Mutex
	wake func()
	opts *component.Options // Clock style select's options
}

// addonFacesListen listens for FacesChanged once, however often a display opens.
var addonFacesListen sync.Once

// faceRefreshMu serializes refreshAddonFaces so two concurrent updates cannot leave the older table
// in force.
var faceRefreshMu sync.Mutex

// addonFaceStart wires Clock style's select to installed add-on faces when the display is built.
func (d *Display) addonFaceStart(opts *component.Options) {
	addonFace.mu.Lock()
	addonFace.wake, addonFace.opts = d.wake, opts
	addonFace.mu.Unlock()
	if !addons.Here {
		return
	}
	addonhost.Get().WatchFaces()
	addonFacesListen.Do(func() {
		addonhost.FacesChanged.Listen(func(struct{}) { go refreshAddonFaces() })
	})
	// Add-ons may have loaded before the select was handed over here: bring it up to date now.
	refreshAddonFaces()
}

// refreshAddonFaces rebuilds the Clock style table from the installed add-ons granted screen.face,
// resets Clock style to Classic if a previously chosen add-on was removed or lost screen.face (only
// after the add-on supervisor has finished loading from disk), updates the Home Assistant select,
// and wakes the display.
func refreshAddonFaces() {
	h := addonFaceHost()
	if h == nil {
		return
	}
	faceRefreshMu.Lock()
	defer faceRefreshMu.Unlock()
	list := h.FaceAddons()
	t := &addonFaceTable{
		all:       append(make([]clockStyleChoice, 0, len(clockStyles)+len(list)), clockStyles...),
		showTime:  map[string]bool{},
		ownTimers: map[string]bool{},
		ownMusic:  map[string]bool{},
		names:     map[string]string{},
	}
	taken := make(map[string]bool, len(t.all)+len(list))
	for _, c := range t.all {
		taken[c.label] = true
	}
	for _, a := range list {
		value := addonFacePrefix + a.ID
		c := clockStyleChoice{label: a.Name + " (Add-on)", value: value}
		// Keep every choice's label distinct, as addon_skin.go does, so Home Assistant and the setup
		// page can always tell two add-ons apart by label.
		for base, n := c.label, 2; taken[c.label]; n++ {
			c.label = base + " [" + a.ID + "]"
			if taken[c.label] {
				c.label = fmt.Sprintf("%s [%s %d]", base, a.ID, n)
			}
		}
		taken[c.label] = true
		t.all = append(t.all, c)
		t.showTime[a.ID] = a.ShowTime
		t.ownTimers[a.ID] = a.OwnTimers
		t.ownMusic[a.ID] = a.OwnMusic
		t.names[a.ID] = a.Name
	}
	reset := false
	if h.FacesLoaded() {
		if id, isFace := addonFaceID(config.Get().Screen.ClockStyle); isFace {
			if !slices.ContainsFunc(list, func(a addonhost.FaceAddon) bool { return a.ID == id }) {
				if err := config.Set().Screen().ClockStyle(styleClassic); err != nil {
					slog.Error("display: resetting removed add-on home face failed", "addon", id, "err", err)
				} else {
					slog.Info("display: add-on home face gone; reset clock style to Classic", "addon", id)
					reset = true
					h.SetFaceState("", false, addonapi.FaceReasonUnchosen)
				}
			}
		}
	}
	addonFace.mu.Lock()
	wake, opts := addonFace.wake, addonFace.opts
	addonFace.mu.Unlock()
	if !reset && len(list) == 0 && addonFacesNow.Load() == nil {
		return
	}
	addonFacesNow.Store(t)
	if opts != nil {
		labels := make([]string, len(t.all))
		for i, c := range t.all {
			labels[i] = c.label
		}
		relist := opts.Set(labels)
		if sel := opts.Select(); sel != nil {
			sel.Set(t.all[clockStyleIndexIn(t.all)].label)
		}
		if relist {
			slog.Info("display: the clock styles on offer changed", "addon_faces", len(list))
			// Home Assistant reads a select's options only as it connects: have it read them again
			// at the next quiet moment, as Turn screen and Screen skin do.
			turnReconnect()
		}
	}
	if wake != nil {
		wake()
	}
}

// addonFaceShowTime reports whether id's addon.json asks for the device's small time overlay.
func addonFaceShowTime(id string) bool {
	if t := addonFacesNow.Load(); t != nil {
		return t.showTime[id]
	}
	return false
}

// addonFaceName returns the display name of face add-on id.
func addonFaceName(id string) string {
	if t := addonFacesNow.Load(); t != nil {
		if n := t.names[id]; n != "" {
			return n
		}
	}
	return addonName(id)
}

// faceKeepsMedia reports whether the chosen add-on face owns what is currently playing so Now
// Playing yields to the face instead of covering it: either audio started by the add-on itself
// (media.play) or built-in radio when the add-on also holds radio.control (faceKeepsRadio).
// External streams (Sendspin, Spotify, AirPlay) and followed rooms always win over the face.
func faceKeepsMedia(faceID string) bool {
	if faceID == "" || home.Following() || media.Get().ExternalShowing() {
		return false
	}
	if h := addonFaceHost(); h != nil && h.OwnsAudio(faceID) {
		return true
	}
	return faceKeepsRadio(faceID)
}

// faceShowsMedia reports whether the chosen add-on face owns what is playing AND currently has a
// page scene to show it on. If the add-on crashed or has no scene, Now Playing still shows rather
// than leaving the Classic fallback clock hiding the music.
func faceShowsMedia(faceID string) bool {
	return faceKeepsMedia(faceID) && faceHasPage(faceID)
}

// faceHasPage reports whether face add-on faceID has a page scene to show now.
func faceHasPage(faceID string) bool {
	sh := addonHost()
	if sh == nil {
		return false
	}
	_, has := sh.Scene(faceID, addonapi.OnPage)
	return has
}

// addonFaceView is the chosen add-on's home face as a frame draws it.
type addonFaceView struct {
	id, name string
	sc       hostScene
	showTime bool
	local    uint64
	scrolls  [maxSceneLists]int
	images   sceneImages
	pics     scenePics
}

// addonFaceFrame is what a single frame decided about the chosen add-on home face, settled into
// face.state when the frame ends.
type addonFaceFrame struct {
	chosen string
	shown  bool
	reason string
}

// addonFaceOff records that the screen is off in this frame and forgets any drawn face tap map.
func (d *Display) addonFaceOff() {
	d.addonFaceReason(addonapi.FaceReasonOff)
	if d.r != nil {
		d.r.addonForgetFace(&d.r.addon, true)
	}
}

// addonFaceReason records why the chosen face is not shown in this frame (off, night, preempted).
func (d *Display) addonFaceReason(reason string) {
	d.mu.Lock()
	if d.addon.frameFace.chosen != "" {
		d.addon.frameFace.shown = false
		d.addon.frameFace.reason = reason
	}
	d.mu.Unlock()
}

// addonFaceShown records that the chosen face is the active home screen in this frame.
func (d *Display) addonFaceShown(id string) {
	d.mu.Lock()
	d.addon.frameFace = addonFaceFrame{chosen: id, shown: true, reason: addonapi.FaceReasonShown}
	d.mu.Unlock()
}

// addonFaceSettle tells the add-on host the settled face state at the end of a frame.
func (d *Display) addonFaceSettle() {
	fh := addonFaceHost()
	if fh == nil {
		return
	}
	d.mu.Lock()
	cur, was := d.addon.frameFace, d.addon.shownFace
	d.addon.shownFace = cur
	d.mu.Unlock()
	if cur != was {
		fh.SetFaceState(cur.chosen, cur.shown, cur.reason)
	}
}

// addonFaceClearDue stops any pending fallback wait timer when the face is unchosen, covered, or
// has set a scene.
func (d *Display) addonFaceClearDue() {
	d.mu.Lock()
	if d.addon.faceDueTimer != nil {
		d.addon.faceDueTimer.Stop()
		d.addon.faceDueTimer = nil
	}
	d.addon.faceDueID = ""
	d.addon.faceDueSince = time.Time{}
	d.addon.faceDueLogged = false
	d.mu.Unlock()
}

// addonFaceNoteDue tracks how long id has been due without a scene. Classic clock is drawn from the
// start so the screen is never blank; once faceFallbackWait (10 s) passes without a scene, it logs
// the fallback once.
func (d *Display) addonFaceNoteDue(id string, now time.Time) {
	d.mu.Lock()
	if d.addon.faceDueID != id || d.addon.faceDueSince.IsZero() {
		if d.addon.faceDueTimer != nil {
			d.addon.faceDueTimer.Stop()
			d.addon.faceDueTimer = nil
		}
		d.addon.faceDueID = id
		d.addon.faceDueSince = now
		d.addon.faceDueLogged = false
		wait := faceFallbackWait
		d.addon.faceDueTimer = time.AfterFunc(wait, d.wake)
		d.mu.Unlock()
		return
	}
	if !d.addon.faceDueLogged && now.Sub(d.addon.faceDueSince) >= faceFallbackWait {
		d.addon.faceDueLogged = true
		d.mu.Unlock()
		slog.Info("display: add-on home face has no scene yet; showing Classic clock", "addon", id, "waited", faceFallbackWait)
		return
	}
	d.mu.Unlock()
}

// addonFaceNow builds the addonFaceView for chosen id when it has a page scene ready, or returns
// nil (drawing Classic clock) while it is stopped, crashed, or has not yet set a scene.
func (d *Display) addonFaceNow(h screenHost, id string, now time.Time) *addonFaceView {
	if h == nil || id == "" {
		return nil
	}
	sc, has := h.Scene(id, addonapi.OnPage)
	if !has {
		d.addonFaceNoteDue(id, now)
		return nil
	}
	d.addonFaceClearDue()
	d.mu.Lock()
	if id != d.addon.faceScrollID || sc.Set != d.addon.faceScrollSet {
		d.addon.faceScrolls = [maxSceneLists]int{}
		d.addon.faceScrollID, d.addon.faceScrollSet = id, sc.Set
	}
	scrolls := d.addon.faceScrolls
	d.mu.Unlock()
	local := d.addonChangedIn(id, addonapi.OnPage, &sc)
	return &addonFaceView{
		id:       id,
		name:     addonFaceName(id),
		sc:       sc,
		showTime: addonFaceShowTime(id),
		local:    local,
		scrolls:  scrolls,
		images:   func(b *addonapi.Block) ([]byte, string, bool) { return h.Image(id, b) },
		pics:     addonPics.picture,
	}
}

// faceTimeBox places the small time overlay for txt: the face it is set in, its backing box and
// the padding inside that box. On the Spot, when a top pill is showing, the small time sits below
// the pill so they never overlap.
func (p *paint) faceTimeBox(txt string, pill image.Rectangle) (font.Face, image.Rectangle, int, int) {
	size, padX, padY := p.s(26), p.s(14), p.s(6)
	if p.round {
		size, padX, padY = 20, 12, 4
	}
	f := sceneFace(p.faceKey(), size, true)
	tw, lh := p.width(f, txt), lineH(f)
	w, h := tw+2*padX, lh+2*padY
	if p.round {
		top := 30
		if !pill.Empty() && pill.Max.Y+4 > top {
			top = pill.Max.Y + 4
		}
		x := (p.w - w) / 2
		return f, image.Rect(x, top, x+w, top+h), padX, padY
	}
	x, y := p.s(cardInBase), p.s(cardInBase)
	return f, image.Rect(x, y, x+w, y+h), padX, padY
}

// drawFaceTime draws the small time overlay requested by addon.json "face": {"time": true}, in the
// theme's text color on a soft rounded backing in the theme's ground color: top left on a Show,
// centered at the top of the circle (or below any top pill) on the Spot.
func (p *paint) drawFaceTime(now time.Time, pill image.Rectangle) {
	txt := clockText(now)
	if txt == "" {
		return
	}
	pal := themePalette()
	f, box, padX, padY := p.faceTimeBox(txt, pill)
	rad := float64(box.Dy()) / 2
	x0, y0, x1, y1 := rectF(box)
	for y := box.Min.Y - 1; y <= box.Max.Y; y++ {
		for x := box.Min.X - 1; x <= box.Max.X; x++ {
			cov := clamp01(0.5 - rrDist(float64(x)+0.5, float64(y)+0.5, x0, y0, x1, y1, rad))
			if cov > 0 {
				p.blendAt(x, y, pal.ground, cov*0.80)
			}
		}
	}
	base := box.Min.Y + padY + f.Metrics().Ascent.Ceil()
	p.text(f, txt, box.Min.X+padX, base, pal.text)
}

// addonFaceDraw renders an add-on's page scene as a whole-screen home face: no name bar, no close
// button, optional bar chips, and optional small time overlay. pill is the device status pill rect
// drawn at the top of the screen, or empty when none is up.
func (p *paint) addonFaceDraw(v *addonFaceView, now time.Time, drawn *addonDrawn, timers sceneTimers, pill image.Rectangle) {
	pal := themePalette()
	fillCanvas(p.dst, pal.ground)
	var chips *sceneLayout
	var content image.Rectangle
	if v.sc.Root.Type == addonapi.BlockCanvas {
		content = image.Rect(0, 0, p.w, p.h)
	} else {
		_, content = p.addonFullRooms()
		if p.round {
			// A face has no way out to keep room for, so on the Spot it takes the square inside the
			// circle's bezel: its corners, and so the page's first letters, stay on the glass.
			c, half := p.w/2, 160
			content = image.Rect(c-half, p.h/2-half, c+half, p.h/2+half)
			if !pill.Empty() {
				if top := pill.Max.Y + p.s(6); top > content.Min.Y && top < content.Max.Y {
					content.Min.Y = top
				}
			}
		}
		// A plain page starts below the small time (and any top pill above it), so neither covers
		// its bar chips or its first line. A canvas places its own slots and leaves room itself.
		if v.showTime {
			if txt := clockText(now); txt != "" {
				_, box, _, _ := p.faceTimeBox(txt, pill)
				if top := box.Max.Y + p.s(6); top > content.Min.Y && top < content.Max.Y {
					content.Min.Y = top
				}
			}
		}
		// If the small time already pushed content below the Show's top status pill band (36 px),
		// bar chips sit clear of the pill and may use the full width.
		chipPillX := pill.Min.X
		if !p.round && content.Min.Y >= p.s(36) {
			chipPillX = 0
		}
		chips, content = p.addonBarChips(&drawn.faceBar, v.id, v.name, v.sc, image.Rectangle{}, image.Rectangle{}, content, chipPillX)
	}
	lay := p.laidCanvas(&drawn.face, v.id, v.sc, v.local, content, canvasSurface{face: true, showTime: v.showTime}, v.images)
	p.drawScene(lay, v.scrolls[:], image.Point{}, pal, timers, v.pics)
	if chips != nil {
		p.drawScene(chips, nil, image.Point{}, pal, nil, nil)
	}
	if v.showTime {
		p.drawFaceTime(now, pill)
	}
	p.zmu.Lock()
	drawn.faceAt.id = v.id
	drawn.faceAt.lay = lay
	drawn.faceAt.bar = chips
	drawn.faceAt.scrolls = v.scrolls
	p.zmu.Unlock()
}

// addonFaceShowing reports whether the last drawn frame showed an add-on home face.
func (d *Display) addonFaceShowing() bool {
	if d.r == nil {
		return false
	}
	d.r.zmu.Lock()
	defer d.r.zmu.Unlock()
	return d.r.addon.faceAt.id != ""
}

// addonFaceGesture handles touch gestures landing on an add-on home face: taps go to the add-on's
// blocks as touch/change, and beside them do what Tap on the clock says; vertical swipes scroll its
// lists; sideways swipes step Clock style when "Swipe between clock styles" is on, or go to the add-on
// as swipe when it is off. Edge swipes that open the Show's drawer, dashboard or settings sheet are handled
// before this is called.
func (d *Display) addonFaceGesture(g touch.Gesture) bool {
	r := d.r
	if r == nil {
		return false
	}
	r.zmu.Lock()
	at := r.addon.faceAt
	r.zmu.Unlock()
	if at.id == "" {
		return false
	}
	h := addonHost()
	pt := image.Pt(g.X, g.Y)
	switch g.Kind {
	case touch.Tap:
		if h == nil {
			return true
		}
		if at.bar != nil {
			if id := at.bar.tapAt(pt, r.s(4), nil, image.Point{}); id != "" {
				h.Touch(at.id, addonapi.OnPage, id, at.bar.rev)
				d.wake()
				return true
			}
		}
		if at.lay != nil {
			id, step, b := at.lay.tapStepAt(pt, r.s(4), at.scrolls[:], image.Point{})
			switch {
			case b != nil && addonapi.Changes(b.Type):
				d.addonChange(h, at.id, addonapi.OnPage, at.lay, b, step)
			case id != "":
				h.Touch(at.id, addonapi.OnPage, id, at.lay.rev)
				d.wake()
			default:
				d.faceTapped(g)
			}
		}
		return true
	case touch.SwipeUp, touch.SwipeDown:
		if at.lay != nil {
			if i := at.lay.listAt(pt, image.Point{}); i >= 0 && i < maxSceneLists {
				by := r.s(notchPx)
				if g.Kind == touch.SwipeDown {
					by = -by
				}
				d.mu.Lock()
				d.addon.faceScrolls[i] = min(max(d.addon.faceScrolls[i]+by, 0), at.lay.maxScroll(i))
				d.mu.Unlock()
				d.wake()
			}
		}
		return true
	case touch.SwipeLeft, touch.SwipeRight:
		if styleSwipeOn() {
			if g.Kind == touch.SwipeLeft {
				d.stepClockStyle(+1)
			} else {
				d.stepClockStyle(-1)
			}
			return true
		}
		if h != nil {
			dir := addonapi.SwipeLeft
			if g.Kind == touch.SwipeRight {
				dir = addonapi.SwipeRight
			}
			h.Swipe(at.id, dir)
			d.wake()
		}
		return true
	}
	return false
}
