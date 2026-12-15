//go:build !dot

package display

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"log/slog"
	"strings"
	"sync"
	"time"

	picscale "golang.org/x/image/draw"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addonhost"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addons"
	"github.com/HuskerMinion/techo5/echod/internal/feature/setup"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// Turn styles from add-ons (turn1, pkg/addonapi/turn.go): an installed add-on granted turn.style is a
// choice on the Turn screen, by its name. Its pack and frames come from the add-on host; the display
// decodes them once, off its draw path, as they come (TurnChanged), and plays them during a turn in the
// room the built-in pictures have: above the words (as the Orb), beside them (as the Face), or on the
// Spot's round screen above them. Nothing of the add-on's runs while a turn is drawn. Without its pack
// (the add-on stopped, restarting, not yet decoded) the choice draws as Classic and stays chosen.

// addonStylePrefix starts a turn style value that is an add-on's: "addon:<id>".
const addonStylePrefix = "addon:"

// addonStyleID is the add-on's id in a turn style value, and whether it is an add-on's.
func addonStyleID(v string) (string, bool) {
	return strings.CutPrefix(v, addonStylePrefix)
}

// turnHost is the part of addonhost.Host turn styles read.
type turnHost interface {
	TurnStyles() []addonhost.TurnStyle
	TurnPack(id string) (addonhost.TurnFrames, bool)
}

// addonTurnHost is the device's add-on host, or nil where add-ons do not run; a variable for tests.
var addonTurnHost = func() turnHost {
	if !addons.Here {
		return nil
	}
	return addonhost.Get()
}

// turnStylesFor is how long the list of add-ons with a look is kept before it is asked for again: it
// changes when one is installed or removed; a variable for tests.
var turnStylesFor = 2 * time.Second

// turnPackView is an add-on's pack, its frames decoded.
type turnPackView struct {
	gen    uint64
	pack   addonapi.TurnPack
	frames map[string]*image.RGBA
	keys   map[*image.RGBA]string // each frame's key, which names its bytes, for its scaled copies
}

// turnScaledKey names a frame scaled to a side.
type turnScaledKey struct {
	key  string
	side int
}

// maxTurnScaled is the most the scaled frames may take, all together, before they are let go and made
// again as they are drawn.
const maxTurnScaled = 24 << 20

var addonTurn struct {
	mu       sync.Mutex
	wake     func()
	opts     *component.Options // the Turn screen select's options, kept as add-ons come and go
	stylesAt time.Time
	styles   []addonhost.TurnStyle
	packs    map[string]*turnPackView
	decoding map[string]bool
	scaled   map[turnScaledKey]*image.RGBA
	bytes    int
	// The phase drawn last and when it began, for a phase's frames played once.
	phase string
	since time.Time
}

// addonTurnStyles is the add-ons with a look, kept turnStylesFor. When the list changed, the Turn
// screen select offers the new one (to Home Assistant from its next connection: an install reconnects).
func addonTurnStyles() []addonhost.TurnStyle {
	h := addonTurnHost()
	if h == nil {
		return nil
	}
	addonTurn.mu.Lock()
	if time.Since(addonTurn.stylesAt) < turnStylesFor {
		out := addonTurn.styles
		addonTurn.mu.Unlock()
		return out
	}
	addonTurn.mu.Unlock()
	styles := h.TurnStyles()
	addonTurn.mu.Lock()
	changed := !sameTurnStyles(styles, addonTurn.styles)
	addonTurn.styles, addonTurn.stylesAt = styles, time.Now()
	opts := addonTurn.opts
	addonTurn.mu.Unlock()
	if changed && opts != nil {
		syncTurnSelect(opts)
	}
	return styles
}

// turnSelectMu orders updates of the Turn screen select: each applies the newest list, so two
// refreshes racing cannot leave the older one on the select.
var turnSelectMu sync.Mutex

// syncTurnSelect sets the select's options and value from the add-on looks known now.
func syncTurnSelect(opts *component.Options) {
	turnSelectMu.Lock()
	defer turnSelectMu.Unlock()
	addonTurn.mu.Lock()
	styles := addonTurn.styles
	addonTurn.mu.Unlock()
	all := allTurnStylesWith(styles)
	relist := opts.Set(turnStyleLabels(all))
	if sel := opts.Select(); sel != nil {
		sel.Set(currentTurnStyleIn(all).label)
	}
	if relist {
		// Home Assistant reads a select's options only as it connects, and the installed add-ons are
		// known only once their supervisor has loaded, after the select is made: have it read them again
		// at the next quiet moment, as a wake word added on the setup page does.
		turnReconnect()
	}
}

// refreshAddonTurnStyles reads the installed add-ons' looks at once, bypassing the short cache so the
// Turn screen select updates as soon as add-ons load, are installed or removed.
func refreshAddonTurnStyles() {
	addonTurn.mu.Lock()
	addonTurn.stylesAt = time.Time{}
	addonTurn.mu.Unlock()
	addonTurnStyles()
}

func sameTurnStyles(a, b []addonhost.TurnStyle) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// turnReconnect has Home Assistant connect again when the device is idle; a variable for tests.
var turnReconnect = setup.ReconnectWhenIdle

// addonTurnSink is the display as the add-on host's turn side (addonhost.TurnSink).
type addonTurnSink struct{ d *Display }

// TurnChanged decodes the add-on's pack again, off the draw path, and draws when it is done.
func (k addonTurnSink) TurnChanged(id string) { decodeTurnPack(id) }

// addonTurnStart gives the add-on host the turn side, as the display opens.
func (d *Display) addonTurnStart(sel *component.Options) {
	addonTurn.mu.Lock()
	addonTurn.wake, addonTurn.opts = d.wake, sel
	addonTurn.mu.Unlock()
	if addons.Here {
		addonhost.Get().SetTurn(addonTurnSink{d})
		turnStylesListen.Do(func() {
			addonhost.TurnStylesChanged.Listen(func(struct{}) { refreshAddonTurnStyles() })
		})
	}
	// Add-ons may have loaded before the select was handed over here: bring it up to date now.
	if sel != nil {
		refreshAddonTurnStyles()
		syncTurnSelect(sel)
	}
}

// turnStylesListen listens for add-on list changes once, however often a display opens.
var turnStylesListen sync.Once

// decodeTurnPack reads the add-on's pack and decodes its frames, then wakes the display. A pack that
// changes while it is decoded is decoded again after.
func decodeTurnPack(id string) {
	h := addonTurnHost()
	if h == nil {
		return
	}
	addonTurn.mu.Lock()
	if addonTurn.decoding == nil {
		addonTurn.decoding = map[string]bool{}
	}
	if addonTurn.decoding[id] {
		addonTurn.mu.Unlock()
		return
	}
	addonTurn.decoding[id] = true
	addonTurn.mu.Unlock()
	go func() {
		for {
			tf, ok := h.TurnPack(id)
			var v *turnPackView
			if ok {
				v = decodeTurnFrames(id, tf)
			}
			addonTurn.mu.Lock()
			if addonTurn.packs == nil {
				addonTurn.packs = map[string]*turnPackView{}
			}
			if old := addonTurn.packs[id]; old != nil {
				// Its scaled copies go with it.
				mine := map[string]bool{}
				for _, k := range old.keys {
					mine[k] = true
				}
				for k, img := range addonTurn.scaled {
					if mine[k.key] {
						addonTurn.bytes -= len(img.Pix)
						delete(addonTurn.scaled, k)
					}
				}
			}
			if v == nil {
				delete(addonTurn.packs, id)
			} else {
				addonTurn.packs[id] = v
			}
			// Changed again while it was decoded: decode once more.
			tf2, ok2 := h.TurnPack(id)
			again := ok2 != ok || (ok2 && tf2.Gen != tf.Gen)
			if !again {
				delete(addonTurn.decoding, id)
			}
			wake := addonTurn.wake
			addonTurn.mu.Unlock()
			if wake != nil {
				wake()
			}
			if !again {
				return
			}
		}
	}()
}

// decodeTurnFrames decodes every frame a pack names. A frame that does not decode, or is past the
// limits, leaves the pack out: a look with holes in it would only mislead.
func decodeTurnFrames(id string, tf addonhost.TurnFrames) *turnPackView {
	if len(tf.Pack.Phases) == 0 {
		return nil // a look for the ring only: turns on the screen stay as they are
	}
	v := &turnPackView{gen: tf.Gen, pack: tf.Pack, frames: map[string]*image.RGBA{}, keys: map[*image.RGBA]string{}}
	for _, n := range tf.Pack.Names() {
		fb, ok := tf.Frames[n]
		if !ok {
			return nil
		}
		img, err := decodeTurnFrame(fb.Data)
		if err != nil {
			slog.Warn("display: an add-on's turn frame does not decode; its look is not used", "addon", id, "err", err)
			return nil
		}
		v.frames[n] = img
		v.keys[img] = fb.Key
	}
	return v
}

// decodeTurnFrame decodes one frame, its header held to the limits before anything is decoded and its
// pixels to what the header said.
func decodeTurnFrame(data []byte) (*image.RGBA, error) {
	if _, _, err := addonapi.TurnFrameDimensions(data); err != nil {
		return nil, err
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	b := src.Bounds()
	if err := addonapi.TurnFrameSize(b.Dx(), b.Dy()); err != nil {
		return nil, err
	}
	out := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(out, out.Rect, src, b.Min, draw.Src)
	return out, nil
}

// addonTurnPack is the decoded pack of the add-on whose look is chosen, when it is ready to draw.
func addonTurnPack(style string) *turnPackView {
	id, ok := addonStyleID(style)
	if !ok {
		return nil
	}
	addonTurn.mu.Lock()
	defer addonTurn.mu.Unlock()
	return addonTurn.packs[id]
}

// addonTurnOver is the built-in turn screen the look chosen is laid over (turnOverBase), when it is
// an add-on's, its pack ready, and asks to be laid over the page; none otherwise.
func addonTurnOver(style string) string {
	v := addonTurnPack(style)
	if v == nil || !v.pack.OverPage() {
		return ""
	}
	return turnOverBase(v.pack.Over)
}

// addonTurnReady is whether the chosen look is an add-on's and its pack is ready to draw: until it is,
// the turn is drawn as Classic.
func addonTurnReady(style string) bool { return addonTurnPack(style) != nil }

// turnPackPhase is the pack's phase for the screen's: the answer lingering is done, or failed when it
// failed.
func turnPackPhase(phase string, failed bool) string {
	switch phase {
	case "listening":
		return addonapi.TurnListening
	case "thinking":
		return addonapi.TurnThinking
	case "replying":
		return addonapi.TurnReplying
	}
	if failed {
		return addonapi.TurnFailed
	}
	return addonapi.TurnDone
}

// resetAddonTurnPhase forgets the phase last drawn when a turn ends or a new one starts, so a Once
// animation in the next turn plays from its first frame even if the previous turn ended in that phase.
func resetAddonTurnPhase() {
	addonTurn.mu.Lock()
	addonTurn.phase, addonTurn.since = "", time.Time{}
	addonTurn.mu.Unlock()
}

// turnPackFrames is the frames to draw now, bottom first: the phase's frame by time (night's at night),
// and over it the loud frame for how loud the voice is. dim is whether to dim them for the night, which
// a pack's own night frames are not.
func turnPackFrames(v *turnPackView, phase string, energy float64, night bool, now time.Time) (frames []*image.RGBA, dim bool) {
	ph := v.pack.Phase(phase)
	addonTurn.mu.Lock()
	if addonTurn.phase != phase {
		addonTurn.phase, addonTurn.since = phase, now
	}
	since := addonTurn.since
	addonTurn.mu.Unlock()

	list := ph.Frames
	if night && len(ph.Night) > 0 {
		list = ph.Night
	} else {
		dim = night
	}
	if len(list) > 0 {
		fps := max(v.pack.PhaseFPS(phase), 1)
		i := int(now.Sub(since).Milliseconds() * int64(fps) / 1000)
		if ph.Once {
			i = min(i, len(list)-1)
		} else {
			i %= len(list)
		}
		if f := v.frames[list[max(i, 0)]]; f != nil {
			frames = append(frames, f)
		}
	}
	if len(ph.Loud) > 0 {
		i := int(energy * float64(len(ph.Loud)))
		i = min(max(i, 0), len(ph.Loud)-1)
		if f := v.frames[ph.Loud[i]]; f != nil {
			frames = append(frames, f)
		}
	}
	return frames, dim
}

// turnScaled is a frame scaled to fit a square of side, kept until the scaled frames take
// maxTurnScaled, when they are all let go and made again as drawn.
func turnScaled(v *turnPackView, f *image.RGBA, side int) *image.RGBA {
	k := turnScaledKey{v.keys[f], side}
	addonTurn.mu.Lock()
	if img := addonTurn.scaled[k]; img != nil {
		addonTurn.mu.Unlock()
		return img
	}
	addonTurn.mu.Unlock()
	r := containPart(f.Rect, image.Rect(0, 0, side, side))
	out := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	picscale.ApproxBiLinear.Scale(out, out.Rect, f, f.Rect, draw.Src, nil)
	addonTurn.mu.Lock()
	if addonTurn.scaled == nil || addonTurn.bytes+len(out.Pix) > maxTurnScaled {
		addonTurn.scaled, addonTurn.bytes = map[turnScaledKey]*image.RGBA{}, 0
	}
	addonTurn.scaled[k] = out
	addonTurn.bytes += len(out.Pix)
	addonTurn.mu.Unlock()
	return out
}

// turnSideStep is what a frame's side is rounded down to, so a band that changes by a few pixels with
// the words under it uses the frames already scaled.
const turnSideStep = 24

// drawTurnPack draws the pack's frames for now in the middle of band, scaled to fit it, their shape
// kept: dimmed at night unless the pack has its own night frames.
func drawTurnPack(dst *image.RGBA, band image.Rectangle, v *turnPackView, phase string, failed bool, ev *eqView, now time.Time) {
	drawTurnPackFaded(dst, band, v, phase, failed, ev, now, 1)
}

// drawTurnPackFaded is drawTurnPack with the pictures shown alpha of the way, 0 to 1: a look laid over
// Rainbow comes and goes with its light (render_rainbow_pack.go).
func drawTurnPackFaded(dst *image.RGBA, band image.Rectangle, v *turnPackView, phase string, failed bool, ev *eqView, now time.Time, alpha float64) {
	if v == nil || alpha <= 0 {
		return
	}
	side := min(band.Dx(), band.Dy())
	side -= side % turnSideStep
	if side <= 0 {
		return
	}
	frames, dim := turnPackFrames(v, turnPackPhase(phase, failed), turnEnergy(ev), ev.night, now)
	var mask image.Image
	if a := min(alpha, 1); dim || a < 1 {
		if dim {
			a *= 140.0 / 255
		}
		mask = image.NewUniform(color.Alpha{uint8(255*a + 0.5)})
	}
	for _, f := range frames {
		s := turnScaled(v, f, side)
		at := image.Pt(band.Min.X+(band.Dx()-s.Rect.Dx())/2, band.Min.Y+(band.Dy()-s.Rect.Dy())/2)
		r := image.Rectangle{Min: at, Max: at.Add(s.Rect.Size())}
		draw.DrawMask(dst, r, s, image.Point{}, mask, image.Point{}, draw.Over)
	}
}

// turnPackEvery is how often a turn in an add-on's look is drawn: as often as its fastest phase plays
// (at most MaxTurnFPS a second), and where it follows the voice ten a second or the rate its phase or
// pack asks for, whichever is more. How long a frame waits for the next is turnPace's.
func turnPackEvery(style string) (time.Duration, bool) {
	v := addonTurnPack(style)
	if v == nil {
		return 0, false
	}
	fps := 1
	for name, ph := range v.pack.Phases {
		if len(ph.Frames) > 0 {
			fps = max(fps, v.pack.PhaseFPS(name))
		}
		if len(ph.Loud) > 0 {
			fps = max(fps, 10, v.pack.PhaseFPS(name))
		}
	}
	// Never past MaxTurnFPS: a phase of loud frames only may carry any fps (turn1 packs ignored it).
	return time.Second / time.Duration(min(fps, addonapi.MaxTurnFPS)), true
}

// turnPackSettled is whether an add-on's look has finished animating in v's phase at now: a
// single-frame phase, or a Once phase whose last frame has been drawn, needs no more frames once the
// voice is quiet. Non-add-on styles are settled here.
func turnPackSettled(v *eqView, failed bool, now time.Time) bool {
	if v == nil {
		return true
	}
	p := addonTurnPack(v.style)
	if p == nil {
		return true
	}
	phase := turnPackPhase(v.phase, failed)
	ph := p.pack.Phase(phase)
	list := ph.Frames
	if v.night && len(ph.Night) > 0 {
		list = ph.Night
	}
	if len(list) <= 1 {
		return true
	}
	addonTurn.mu.Lock()
	same, since := addonTurn.phase == phase, addonTurn.since
	addonTurn.mu.Unlock()
	if !same {
		return false
	}
	if !ph.Once {
		// A looping done or failed look plays a while, then holds: an answer left up until tapped
		// must not redraw for hours, as the built-in looks do not.
		return now.Sub(since) >= turnPackLoopFor
	}
	fps := max(p.pack.PhaseFPS(phase), 1)
	return int(now.Sub(since).Milliseconds()*int64(fps)/1000) >= len(list)-1
}

// turnPackLoopFor is how long a looping look plays while the device lingers quietly after a turn.
const turnPackLoopFor = 10 * time.Second
