//go:build !dot

package display

import (
	"image/color"
	"strings"
	"sync"
	"unicode"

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
// phase. Translated phase names go through the locale catalog using literal keys.
func turnPackHeading(p *addonapi.TurnPack, phase string) string {
	if p == nil || p.Heading == nil {
		return ""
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
	fk      fontKey
	bold    bool
	smallPx int
	bodyPx  int
}

// turnFaceSet holds the small, body and heading faces for a turn2 pack.
type turnFaceSet struct {
	small font.Face
	body  font.Face
	head  font.Face
}

// maxTurnFaceCache bounds how many turn2 font sets are kept in RAM at once.
const maxTurnFaceCache = 16

var turnFaceCache struct {
	mu    sync.Mutex
	faces map[turnFaceKey]turnFaceSet
}

// turnPackFaces returns the small, body and heading faces for p at smallPx and bodyPx, using the
// owner's installed font when p names one that exists and falling back silently to baseKey's font
// otherwise. Returns zero faces when p needs no custom font, bold weight or heading face.
func turnPackFaces(baseKey fontKey, p *addonapi.TurnPack, smallPx, bodyPx int) turnFaceSet {
	if p == nil {
		return turnFaceSet{}
	}
	fk := baseKey
	customFont := false
	if p.Font != "" {
		if ownVal, ok := fonts.OwnByName(p.Font); ok {
			fk.name = ownVal
			fk.gen = fonts.Generation()
			customFont = true
		}
	}
	bold := p.Words != nil && !p.Words.None && p.Words.Weight == addonapi.TurnWeightBold
	if !customFont && !bold && p.Heading == nil {
		return turnFaceSet{}
	}
	k := turnFaceKey{fk: fk, bold: bold, smallPx: smallPx, bodyPx: bodyPx}
	turnFaceCache.mu.Lock()
	defer turnFaceCache.mu.Unlock()
	if set, ok := turnFaceCache.faces[k]; ok {
		return set
	}
	if turnFaceCache.faces == nil || len(turnFaceCache.faces) >= maxTurnFaceCache {
		turnFaceCache.faces = map[turnFaceKey]turnFaceSet{}
	} else {
		for old := range turnFaceCache.faces {
			if old.fk.gen != k.fk.gen {
				delete(turnFaceCache.faces, old)
			}
		}
	}
	set := turnFaceSet{
		small: fk.face(bold, float64(smallPx)),
		body:  fk.face(bold, float64(bodyPx)),
		head:  fk.face(true, float64(smallPx)),
	}
	turnFaceCache.faces[k] = set
	return set
}

// spacedClusters splits s into rune clusters so combining marks and joiners stay attached to their
// base rune when extra letter spacing is drawn between characters.
func spacedClusters(s string) []string {
	runes := []rune(s)
	if len(runes) == 0 {
		return nil
	}
	out := make([]string, 0, len(runes))
	start := 0
	for i := 1; i < len(runes); i++ {
		r := runes[i]
		if unicode.Is(unicode.M, r) || r == '\u200d' || runes[i-1] == '\u200d' {
			continue
		}
		out = append(out, string(runes[start:i]))
		start = i
	}
	out = append(out, string(runes[start:]))
	return out
}

// widthSpaced measures s in face with spacing extra pixels between rune clusters.
func (r *paint) widthSpaced(face font.Face, s string, spacing int) int {
	if face == nil || s == "" {
		return 0
	}
	if spacing <= 0 {
		return r.width(face, s)
	}
	clusters := spacedClusters(s)
	var total fixed.Int26_6
	gap := fixed.I(spacing)
	for i, cl := range clusters {
		total += fonts.MeasureString(face, cl)
		if i+1 < len(clusters) {
			total += gap
		}
	}
	return total.Ceil()
}

// textSpaced draws s in face at x, baseline with spacing extra pixels between rune clusters.
func (r *paint) textSpaced(face font.Face, s string, x, baseline int, c color.Color, spacing int) {
	if face == nil || s == "" {
		return
	}
	if spacing <= 0 {
		r.text(face, s, x, baseline, c)
		return
	}
	clusters := spacedClusters(s)
	dot := fixed.I(x)
	gap := fixed.I(spacing)
	for i, cl := range clusters {
		r.text(face, cl, dot.Round(), baseline, c)
		dot += fonts.MeasureString(face, cl)
		if i+1 < len(clusters) {
			dot += gap
		}
	}
}

// wrapSpaced breaks s into lines no wider than maxW with spacing extra pixels between clusters.
func (r *paint) wrapSpaced(face font.Face, s string, maxW, spacing int) []string {
	if spacing <= 0 {
		return r.wrap(face, s, maxW)
	}
	var lines []string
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
