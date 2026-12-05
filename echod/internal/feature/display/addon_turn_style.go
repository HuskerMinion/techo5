//go:build !dot

package display

import (
	"image/color"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"golang.org/x/image/font"
	"golang.org/x/image/math/fixed"

	"github.com/HuskerMinion/techo5/echod/internal/lib/fonts"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// Styling helpers for add-on turn2 packs (pkg/addonapi/turn.go): per-phase headings, word colors
// dimmed at night, owner-installed fonts cached in RAM with silent fallback, and extra letter
// spacing drawn cluster by cluster so combining marks stay with their base rune.

// hasTurn2Style is whether p sets any turn2 screen styling: heading, words or font.
func hasTurn2Style(p addonapi.TurnPack) bool {
	return p.Heading != nil || p.Words != nil || p.Font != ""
}

// turnPackHeading is the heading text to draw for phase under p, or empty when p sets none for that
// phase. Lingering and done reuse the replying heading so the heading stays while the answer stays
// on screen. Translated phase names go through the locale catalog using literal keys.
func turnPackHeading(p *addonapi.TurnPack, phase string) string {
	if p == nil || p.Heading == nil {
		return ""
	}
	if phase == "lingering" || phase == addonapi.TurnDone {
		phase = addonapi.TurnReplying
	}
	hp, ok := p.Heading.Phases[phase]
	if !ok {
		return ""
	}
	if hp.PhaseName {
		switch phase {
		case addonapi.TurnListening:
			return tr("turn_phase_listening")
		case addonapi.TurnThinking:
			return tr("turn_phase_thinking")
		case addonapi.TurnReplying:
			return tr("turn_phase_replying")
		}
		return ""
	}
	return cleanTurnHeading(hp.Text)
}

// cleanTurnHeading strips control characters, trims whitespace, and caps s at MaxTurnHeading runes.
func cleanTurnHeading(s string) string {
	var b strings.Builder
	n := 0
	for _, r := range strings.TrimSpace(s) {
		if unicode.IsControl(r) {
			continue
		}
		if n >= addonapi.MaxTurnHeading {
			break
		}
		b.WriteRune(r)
		n++
	}
	return strings.TrimSpace(b.String())
}

// turnPackColor parses hex as #rrggbb, falling back to fallback when empty or invalid. At night any
// chosen color is dimmed into the dark room's warm red palette so a pack cannot light up a bedroom.
func turnPackColor(hex string, fallback color.RGBA, night bool) color.RGBA {
	r, g, b, ok := addonapi.ParseHexColor(hex)
	if !ok {
		return fallback
	}
	c := color.RGBA{r, g, b, 255}
	if night {
		return dimForNight(c)
	}
	return c
}

// dimForNight maps a daytime color onto the dark room's red palette while preserving relative
// brightness so dimmed colors remain distinguishable.
func dimForNight(c color.RGBA) color.RGBA {
	y := 0.299*float64(c.R) + 0.587*float64(c.G) + 0.114*float64(c.B)
	k := max(0.35, min(1.0, y/255))
	return color.RGBA{uint8(255 * k), uint8(110 * k), uint8(95 * k), 255}
}

// turnFaceKey identifies one cached set of turn2 faces in RAM.
type turnFaceKey struct {
	fk       fontKey
	packFont string
	bold     bool
	smallPx  int
	bodyPx   int
}

// turnFaceSet holds the small, body and heading faces for a turn2 pack.
type turnFaceSet struct {
	small font.Face
	body  font.Face
	head  font.Face
}

// maxTurnFaceCache bounds how many turn2 font sets and resolved names are kept in RAM at once.
const maxTurnFaceCache = 16

var turnFaceCache struct {
	mu          sync.Mutex
	gen         uint64
	faces       map[turnFaceKey]turnFaceSet
	resolvedGen uint64
	resolved    map[string]string
}

// resolveTurnFont looks up an owner-installed font name once per (name, fonts generation) and caches
// both hits and misses so steady-state frames do no font scan or allocation.
func resolveTurnFont(name string, gen uint64) (string, uint64) {
	if name == "" {
		return "", gen
	}
	turnFaceCache.mu.Lock()
	if turnFaceCache.resolvedGen == gen {
		if v, ok := turnFaceCache.resolved[name]; ok {
			turnFaceCache.mu.Unlock()
			return v, gen
		}
	}
	turnFaceCache.mu.Unlock()

	ownVal, _ := fonts.OwnByName(name)
	gen = fonts.Generation()

	turnFaceCache.mu.Lock()
	if turnFaceCache.resolvedGen != gen || turnFaceCache.resolved == nil || len(turnFaceCache.resolved) >= maxTurnFaceCache {
		turnFaceCache.resolved = map[string]string{}
		turnFaceCache.resolvedGen = gen
	}
	turnFaceCache.resolved[name] = ownVal
	turnFaceCache.mu.Unlock()
	return ownVal, gen
}

// turnFace builds one face in fk, falling back to fallback (the screen's own font) rather than
// fonts.Go if an owner-installed font disappears or fails to open.
func turnFace(fk, fallback fontKey, bold bool, px float64) font.Face {
	if fk.name != fallback.name {
		if !fonts.Known(fk.name) {
			return fallback.face(bold, px)
		}
		scaled := px
		if fk.size > 0 {
			scaled *= float64(fk.size) / 100
		}
		if f, err := fonts.Face(fk.name, bold, scaled); err == nil {
			return f
		}
		return fallback.face(bold, px)
	}
	return fk.face(bold, px)
}

// turnPackFaces returns the small, body and heading faces for p at smallPx and bodyPx, using the
// owner's installed font when p names one that exists and falling back silently to baseKey's font
// otherwise. Returns zero faces when p needs no custom font, bold weight or heading face.
func turnPackFaces(baseKey fontKey, p *addonapi.TurnPack, smallPx, bodyPx int) turnFaceSet {
	if p == nil {
		return turnFaceSet{}
	}
	bold := p.Words != nil && !p.Words.None && p.Words.Weight == addonapi.TurnWeightBold
	if p.Font == "" && !bold && p.Heading == nil {
		return turnFaceSet{}
	}
	gen := fonts.Generation()
	base := fontKey{name: baseKey.name, gen: gen, size: baseKey.size}
	k := turnFaceKey{fk: base, packFont: p.Font, bold: bold, smallPx: smallPx, bodyPx: bodyPx}

	turnFaceCache.mu.Lock()
	if turnFaceCache.gen == gen {
		if set, ok := turnFaceCache.faces[k]; ok {
			turnFaceCache.mu.Unlock()
			return set
		}
	}
	turnFaceCache.mu.Unlock()

	fk := base
	customFont := false
	if p.Font != "" {
		var ownVal string
		ownVal, gen = resolveTurnFont(p.Font, gen)
		base.gen = gen
		fk.gen = gen
		k.fk = base
		if ownVal != "" {
			fk.name = ownVal
			customFont = true
		}
	}
	var set turnFaceSet
	if customFont || bold || p.Heading != nil {
		set = turnFaceSet{
			small: turnFace(fk, base, bold, float64(smallPx)),
			body:  turnFace(fk, base, bold, float64(bodyPx)),
			head:  turnFace(fk, base, true, float64(smallPx)),
		}
	}

	turnFaceCache.mu.Lock()
	if turnFaceCache.gen != gen || turnFaceCache.faces == nil || len(turnFaceCache.faces) >= maxTurnFaceCache {
		turnFaceCache.faces = map[turnFaceKey]turnFaceSet{}
		turnFaceCache.gen = gen
	}
	turnFaceCache.faces[k] = set
	turnFaceCache.mu.Unlock()
	return set
}

// lineSpacing returns spacing when extra letter spacing can be drawn safely on s, or 0 for lines
// containing shaped scripts, right-to-left runes or multi-rune emoji sequences.
func lineSpacing(s string, spacing int) int {
	if spacing <= 0 || !fonts.CanSpace(s) {
		return 0
	}
	return spacing
}

// spacedPieceCount counts the base rune clusters in s without allocating: combining marks stay
// attached to their preceding base rune.
func spacedPieceCount(s string) int {
	n := 0
	for _, r := range s {
		if n > 0 && unicode.Is(unicode.M, r) {
			continue
		}
		n++
	}
	return n
}

// nextSpacedPiece splits the leading rune cluster (a base rune and any following combining marks)
// off s without allocating.
func nextSpacedPiece(s string) (piece, rest string) {
	_, end := utf8.DecodeRuneInString(s)
	for end < len(s) {
		r, sz := utf8.DecodeRuneInString(s[end:])
		if !unicode.Is(unicode.M, r) {
			break
		}
		end += sz
	}
	return s[:end], s[end:]
}

// widthSpaced measures s in face with spacing extra pixels between rune clusters, treating spacing
// as 0 for lines that lib/fonts reorders or shapes.
func (r *paint) widthSpaced(face font.Face, s string, spacing int) int {
	if face == nil || s == "" {
		return 0
	}
	spacing = lineSpacing(s, spacing)
	if spacing <= 0 {
		return r.width(face, s)
	}
	total := fonts.MeasureString(face, s)
	if n := spacedPieceCount(s); n > 1 {
		total += fixed.I(spacing * (n - 1))
	}
	return total.Ceil()
}

// textSpaced draws s in face at x, baseline with spacing extra pixels between rune clusters,
// drawing the line whole when lib/fonts would reorder or shape it.
func (r *paint) textSpaced(face font.Face, s string, x, baseline int, c color.Color, spacing int) {
	if face == nil || s == "" {
		return
	}
	spacing = lineSpacing(s, spacing)
	if spacing <= 0 {
		r.text(face, s, x, baseline, c)
		return
	}
	dot := fixed.I(x)
	gap := fixed.I(spacing)
	for rest := s; rest != ""; {
		var piece string
		piece, rest = nextSpacedPiece(rest)
		r.text(face, piece, dot.Round(), baseline, c)
		dot += fonts.MeasureString(face, piece)
		if rest != "" {
			dot += gap
		}
	}
}

// wrapSpacedKey identifies one cached wrapped reply in RAM.
type wrapSpacedKey struct {
	text    string
	face    font.Face
	maxW    int
	spacing int
}

// maxWrapSpacedCache bounds how many wrapped line lists are kept in RAM at once.
const maxWrapSpacedCache = 32

var wrapSpacedCache struct {
	mu    sync.Mutex
	gen   uint64
	lines map[wrapSpacedKey][]string
}

// wrapSpaced breaks s into lines no wider than maxW with spacing extra pixels between clusters,
// caching the result per (text, face, maxW, spacing) so an unchanged reply is not rewrapped each
// frame. Callers must treat the returned slice as read-only.
func (r *paint) wrapSpaced(face font.Face, s string, maxW, spacing int) []string {
	if face == nil || s == "" {
		return nil
	}
	if spacing < 0 {
		spacing = 0
	}
	gen := fonts.Generation()
	k := wrapSpacedKey{text: s, face: face, maxW: maxW, spacing: spacing}
	wrapSpacedCache.mu.Lock()
	if wrapSpacedCache.gen == gen {
		if cached, ok := wrapSpacedCache.lines[k]; ok {
			wrapSpacedCache.mu.Unlock()
			return cached
		}
	}
	wrapSpacedCache.mu.Unlock()

	var lines []string
	if spacing == 0 {
		lines = r.wrap(face, s, maxW)
	} else {
		var line string
		for _, word := range strings.Fields(s) {
			try := word
			if line != "" {
				try = line + " " + word
			}
			if line != "" && r.widthSpaced(face, try, spacing) > maxW {
				lines = append(lines, line)
				line = word
				continue
			}
			line = try
		}
		if line != "" {
			lines = append(lines, line)
		}
	}

	wrapSpacedCache.mu.Lock()
	if wrapSpacedCache.gen != gen || wrapSpacedCache.lines == nil || len(wrapSpacedCache.lines) >= maxWrapSpacedCache {
		wrapSpacedCache.lines = map[wrapSpacedKey][]string{}
		wrapSpacedCache.gen = gen
	}
	wrapSpacedCache.lines[k] = lines
	wrapSpacedCache.mu.Unlock()
	return lines
}

// clipToSpaced trims s with a trailing ellipsis when it is wider than maxW at spacing.
func (r *paint) clipToSpaced(face font.Face, s string, maxW, spacing int) string {
	if r.widthSpaced(face, s, spacing) <= maxW {
		return s
	}
	runes := []rune(s)
	for len(runes) > 1 {
		runes = runes[:len(runes)-1]
		try := strings.TrimRight(string(runes), " ") + "…"
		if r.widthSpaced(face, try, spacing) <= maxW {
			return try
		}
	}
	return "…"
}
