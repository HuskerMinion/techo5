package addonapi

import (
	"fmt"
	"slices"
	"strconv"
)

// Turn styles from add-ons (turn1): an add-on with the turn.style capability gives the device a look
// for its turn screen as pictures, once, and the daemon plays them during voice turns. The add-on puts
// its frames (turn.frame), then names which frames each phase of a turn shows (turn.pack). Nothing of
// the add-on's runs during a turn: the daemon decodes the frames when the pack arrives and draws them
// itself, beside the turn's words as the built-in styles do. The pack, like scenes and images, is kept
// in RAM only and goes with the add-on's last connection; the owner's choice of it is kept, and turns
// look Classic until the add-on is back.

// The phases of a turn a pack can show.
const (
	TurnListening = "listening" // a turn opened: somebody is talking to the device
	TurnThinking  = "thinking"  // Home Assistant has the words and is working on an answer
	TurnReplying  = "replying"  // the answer is being said
	TurnDone      = "done"      // the answer said, while its words stay on the screen
	TurnFailed    = "failed"    // the turn ended without an answer
)

// TurnPhases is every phase, in the order a pack lists them.
var TurnPhases = []string{TurnListening, TurnThinking, TurnReplying, TurnDone, TurnFailed}

// Where a pack's pictures go on the screen.
const (
	// TurnAbove is over the turn's words, across the screen, as the Orb and HAL 9000 are drawn.
	TurnAbove = "above"
	// TurnBeside is at the left of the words, as the Face is drawn. On the Spot, whose round screen has
	// no room beside, it is drawn above.
	TurnBeside = "beside"
)

// What a pack's pictures are drawn over (TurnPack.Over).
const (
	// TurnOverPlain is the turn's own page: the pictures and the words on a plain ground, as the
	// built-in pictures (the Orb, the Face) are drawn. What a pack that does not say is drawn over.
	TurnOverPlain = "plain"
	// TurnOverPage is the page that is up and nothing else: no light and no words of the device's, the
	// pictures alone say that it listens, thinks and answers.
	TurnOverPage = "page"
	// The device's own turn screens that leave the page up, by the names its Turn screen setting keeps
	// for them: the light along the edge, the light and the words as captions, and Rainbow's glow with
	// the words on a card of glass. Over is not held to these: it may name any turn screen of the
	// device's that leaves the page up, one a later version adds too, and a device that has no such
	// turn screen draws the pack as TurnOverPlain.
	TurnOverCue      = "cue"
	TurnOverCaptions = "captions"
	TurnOverRainbow  = "rainbow"
)

// MaxTurnOver is how long a pack's Over may be.
const MaxTurnOver = 32

// DefaultTurnShade is how dark the shade behind a pack's pictures is over a page, when the pack does
// not say.
const DefaultTurnShade = 0.6

// MinTurnAtSize is the smallest a pack's pictures may be asked to be (TurnAt.Size).
const MinTurnAtSize = 0.05

// TurnAt is where a pack's pictures go over a page, when the pack says rather than leaving it to its
// place: the middle of them, X across the screen and Y down it (0 to 1), and their side as a part of
// the screen's shorter side (MinTurnAtSize to 1). Kept on the screen whatever it says.
type TurnAt struct {
	X    float64 `json:"x"`
	Y    float64 `json:"y"`
	Size float64 `json:"size"`
}

// Limits on a pack and its frames.
const (
	// MaxTurnFrames is how many frames an add-on may have put at once.
	MaxTurnFrames = 120
	// MaxTurnFrameSide is the most pixels a frame may have on either side.
	MaxTurnFrameSide = 600
	// MaxTurnBudget is the most an add-on's frames may take in RAM, all together, each counted as
	// ImageCost counts an image: four bytes a pixel.
	MaxTurnBudget = 12 << 20
	// MaxTurnFPS is the fastest a phase's frames may play.
	MaxTurnFPS = 30
	// MaxTurnLoudSteps is how many loudness frames a phase may have.
	MaxTurnLoudSteps = 8
)

// TurnFrame is a turn.frame: one picture of the add-on's turn pack, a JPEG, a PNG or a WebP of at most
// MaxImage bytes and MaxTurnFrameSide pixels a side, kept by its name until turn.clear, another put of
// the name, or the add-on's last connection closing. A pack names its frames; a frame no pack names
// is kept but never drawn.
type TurnFrame struct {
	Name string `json:"name"`
	Data []byte `json:"data"`
}

// TurnPhase is what one phase of a turn shows.
type TurnPhase struct {
	// Frames are played in order, FPS a second, over and over, or once and then the last held (Once).
	Frames []string `json:"frames,omitempty"`
	FPS    int      `json:"fps,omitempty"`
	Once   bool     `json:"once,omitempty"`
	// Loud are frames chosen by how loud the voice is, quiet to loud, in place of Frames by time: a
	// mouth that opens, an orb that swells. Only listening (the voice heard) and replying (the voice
	// answering) have a voice to follow.
	Loud []string `json:"loud,omitempty"`
	// Night are frames for when the screen is dimmed for the night, played as Frames are; without
	// them the daemon dims the day frames as it dims the built-in styles.
	Night []string `json:"night,omitempty"`
}

// TurnPack is a turn.pack: the add-on's look for the turn screen. Its name on the Turn screen choice is
// the add-on's own, as its catalog listing gives it. A phase the pack leaves out borrows another's:
// thinking and replying borrow listening's, done borrows replying's, failed borrows done's. Listening
// must be there.
type TurnPack struct {
	Place string `json:"place,omitempty"`
	// Over is what the pictures are drawn over: TurnOverPlain (the turn's own page; the same as leaving
	// it out), TurnOverPage (the page that is up, and nothing else), or the name of a turn screen of the
	// device's that leaves the page up (TurnOverCue, TurnOverCaptions, TurnOverRainbow, or one a later
	// version adds): that turn screen as it is, with the pictures laid over the page.
	Over string `json:"over,omitempty"`
	// Shade is how dark the soft shade behind the pictures is when they are laid over a page, 0 for
	// none to 1: the page can be a photo as bright as paper, and pictures of light need something dark
	// behind them. Left out, it is DefaultTurnShade.
	Shade *float64 `json:"shade,omitempty"`
	// At is where the pictures go over a page, when Place's room is not what the look wants.
	At     *TurnAt              `json:"at,omitempty"`
	Phases map[string]TurnPhase `json:"phases,omitempty"`
	// Ring is the look on the light ring, for devices with one (the Dots): listening, thinking and
	// replying, the phases the ring shows a turn in. A pack may have only Phases (a screen look), only
	// Ring (a ring look), or both, and one add-on then serves every device.
	Ring map[string]TurnRing `json:"ring,omitempty"`
}

// TurnRing is what one phase of a turn shows on the light ring: frames of RingSegments colors each,
// "rrggbb", clockwise from the segment at the top, played FPS a second over and over, or once with the
// last held. Black ("000000") is a segment left dark.
type TurnRing struct {
	Frames [][]string `json:"frames"`
	FPS    int        `json:"fps"`
	Once   bool       `json:"once,omitempty"`
}

// RingSegments is how many segments a ring frame has: the rings' own count, the same on every device.
const RingSegments = 12

// MaxRingFrames is how many ring frames a pack may have, all phases together.
const MaxRingFrames = 120

// RingPhases are the phases a ring look may have.
var RingPhases = []string{TurnListening, TurnThinking, TurnReplying}

// RingPhase is what the pack's ring shows in a phase, borrowed from listening when the pack leaves it
// out, and whether it has a ring look at all.
func (p *TurnPack) RingPhase(name string) (TurnRing, bool) {
	if r, ok := p.Ring[name]; ok {
		return r, true
	}
	r, ok := p.Ring[TurnListening]
	return r, ok
}

// RingColor reads a ring frame's color, "rrggbb".
func RingColor(s string) (r, g, b uint8, ok bool) {
	if len(s) != 6 {
		return 0, 0, 0, false
	}
	var v [3]uint8
	for i := range 3 {
		n, err := strconv.ParseUint(s[2*i:2*i+2], 16, 8)
		if err != nil {
			return 0, 0, 0, false
		}
		v[i] = uint8(n)
	}
	return v[0], v[1], v[2], true
}

// OverPage is whether the pack asks for its pictures to be laid over the page that is up, rather than
// drawn on the turn's own.
func (p *TurnPack) OverPage() bool {
	return p != nil && p.Over != "" && p.Over != TurnOverPlain && len(p.Phases) > 0
}

// ShadeOr is how dark the shade behind the pictures is over a page: the pack's, or DefaultTurnShade.
func (p *TurnPack) ShadeOr() float64 {
	if p == nil || p.Shade == nil {
		return DefaultTurnShade
	}
	return *p.Shade
}

// Phase is what the pack shows in a phase, borrowed from another when the pack leaves it out.
func (p *TurnPack) Phase(name string) TurnPhase {
	for {
		if ph, ok := p.Phases[name]; ok {
			return ph
		}
		switch name {
		case TurnThinking, TurnReplying:
			name = TurnListening
		case TurnDone:
			name = TurnReplying
		case TurnFailed:
			name = TurnDone
		default:
			return TurnPhase{}
		}
	}
}

// Names is every frame the pack names, once each.
func (p *TurnPack) Names() []string {
	var out []string
	for _, ph := range p.Phases {
		for _, list := range [][]string{ph.Frames, ph.Loud, ph.Night} {
			for _, n := range list {
				if !slices.Contains(out, n) {
					out = append(out, n)
				}
			}
		}
	}
	slices.Sort(out)
	return out
}

// TurnFrameSize checks a frame's pixels: at most MaxTurnFrameSide on each side, and some of each.
func TurnFrameSize(w, h int) error {
	if w <= 0 || h <= 0 || w > MaxTurnFrameSide || h > MaxTurnFrameSide {
		return tooLarge("a turn frame is at most %d by %d pixels; this one is %d by %d",
			MaxTurnFrameSide, MaxTurnFrameSide, w, h)
	}
	return nil
}

// TurnFrameDimensions checks a frame's bytes and header, and says its size: an image as an image.put's
// is, within MaxTurnFrameSide a side.
func TurnFrameDimensions(b []byte) (int, int, error) {
	w, h, err := ImageDimensions(b)
	if err != nil {
		return 0, 0, err
	}
	if err := TurnFrameSize(w, h); err != nil {
		return 0, 0, err
	}
	return w, h, nil
}

// ValidTurnPack checks a pack: its place, its phases and their frames, each a name the add-on has put
// (has), or any valid name when has is nil.
func ValidTurnPack(p *TurnPack, has func(string) bool) error {
	if p == nil {
		return bad("a turn.pack needs a pack")
	}
	if len(p.Phases) == 0 && len(p.Ring) == 0 {
		return bad("a pack needs phases for the screen, a ring look, or both")
	}
	if err := validRing(p.Ring); err != nil {
		return err
	}
	if len(p.Phases) == 0 {
		if p.Place != "" {
			return bad("a pack with no phases for the screen has no place")
		}
		if p.Over != "" || p.Shade != nil || p.At != nil {
			return bad("a pack with no phases for the screen is drawn over nothing, and has no shade or place")
		}
		return nil
	}
	if p.Over != "" && (len(p.Over) > MaxTurnOver || !validTurnOver(p.Over)) {
		return bad("what a pack is drawn over is a turn screen's name, lowercase letters, digits and underscores, at most %d: not %q", MaxTurnOver, p.Over)
	}
	if (p.Shade != nil || p.At != nil) && !p.OverPage() {
		return bad("a shade and a place of the pack's own are for pictures laid over a page (over %q, or a turn screen)", TurnOverPage)
	}
	if p.Shade != nil && !(*p.Shade >= 0 && *p.Shade <= 1) {
		return bad("a pack's shade is 0 to 1, not %v", *p.Shade)
	}
	if a := p.At; a != nil {
		if !(a.X >= 0 && a.X <= 1 && a.Y >= 0 && a.Y <= 1) {
			return bad("a pack's pictures are at 0 to 1 across and down the screen, not %v, %v", a.X, a.Y)
		}
		if !(a.Size >= MinTurnAtSize && a.Size <= 1) {
			return bad("a pack's pictures are %v to 1 of the screen's shorter side, not %v", MinTurnAtSize, a.Size)
		}
	}
	if p.Place != TurnAbove && p.Place != TurnBeside {
		return bad("a pack's place is %q or %q, not %q", TurnAbove, TurnBeside, p.Place)
	}
	if _, ok := p.Phases[TurnListening]; !ok {
		return bad("a pack needs the %s phase; the others borrow from it", TurnListening)
	}
	for name, ph := range p.Phases {
		if !slices.Contains(TurnPhases, name) {
			return bad("a pack's phases are %v, not %q", TurnPhases, name)
		}
		what := fmt.Sprintf("the %s phase", name)
		if len(ph.Frames) == 0 && len(ph.Loud) == 0 {
			return bad("%s has no frames", what)
		}
		if len(ph.Frames) > 0 && (ph.FPS < 1 || ph.FPS > MaxTurnFPS) {
			return bad("%s plays 1 to %d frames a second, not %d", what, MaxTurnFPS, ph.FPS)
		}
		if len(ph.Loud) > 0 {
			if name != TurnListening && name != TurnReplying {
				return bad("only %s and %s have a voice to follow; %s has loud frames", TurnListening, TurnReplying, what)
			}
			if len(ph.Loud) < 2 || len(ph.Loud) > MaxTurnLoudSteps {
				return bad("%s has 2 to %d loud frames, not %d", what, MaxTurnLoudSteps, len(ph.Loud))
			}
		}
		if len(ph.Night) > 0 && len(ph.Frames) == 0 {
			return bad("%s has night frames but no frames to play them in place of", what)
		}
		for _, list := range [][]string{ph.Frames, ph.Loud, ph.Night} {
			if len(list) > MaxTurnFrames {
				return tooLarge("%s names more than %d frames", what, MaxTurnFrames)
			}
			for _, n := range list {
				if !ValidName(n) {
					return bad("%s names %q, which is not a frame's name", what, n)
				}
				if has != nil && !has(n) {
					return bad("%s names the frame %q, which the add-on has not put (turn.frame)", what, n)
				}
			}
		}
	}
	return nil
}

// validRing checks a pack's ring look: its phases, and their frames' count and colors.
func validRing(ring map[string]TurnRing) error {
	if len(ring) == 0 {
		return nil
	}
	if _, ok := ring[TurnListening]; !ok {
		return bad("a ring look needs the %s phase; the others borrow from it", TurnListening)
	}
	total := 0
	for name, r := range ring {
		if !slices.Contains(RingPhases, name) {
			return bad("a ring look's phases are %v, not %q", RingPhases, name)
		}
		if len(r.Frames) == 0 {
			return bad("the ring's %s phase has no frames", name)
		}
		if r.FPS < 1 || r.FPS > MaxTurnFPS {
			return bad("the ring's %s phase plays 1 to %d frames a second, not %d", name, MaxTurnFPS, r.FPS)
		}
		total += len(r.Frames)
		for i, f := range r.Frames {
			if len(f) != RingSegments {
				return bad("the ring's %s frame %d has %d colors, not %d", name, i, len(f), RingSegments)
			}
			for _, c := range f {
				if _, _, _, ok := RingColor(c); !ok {
					return bad("the ring's %s frame %d has %q, which is not a color (rrggbb)", name, i, c)
				}
			}
		}
	}
	if total > MaxRingFrames {
		return tooLarge("a ring look has at most %d frames, not %d", MaxRingFrames, total)
	}
	return nil
}

// bad is a bad_request.
func bad(format string, a ...any) *Error { return Errorf(CodeBadRequest, format, a...) }

// validTurnOver is whether s is spelled as a turn screen's name is: a lowercase letter, then lowercase
// letters, digits and underscores.
func validTurnOver(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || i > 0 && (c >= '0' && c <= '9' || c == '_')) {
			return false
		}
	}
	return s != ""
}
