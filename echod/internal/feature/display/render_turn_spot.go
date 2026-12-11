//go:build spot

package display

import (
	"image"
	"image/color"
	"strings"

	"golang.org/x/image/font"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// The Spot's turn screen in the Wave, Bars, VU, Orb, HAL 9000, Face or Jarvis style (turn_draw.go, turn_visual.go): the picture across the upper
// middle of the face, clear of the rim, which still says listening, thinking or muted around it, and
// the words beneath, narrowing with the circle.

var (
	// turnWaveBand and turnBarsBand are where the picture goes. Their corners, and the wave's glow
	// turnWavePad beyond it, stay inside the rim's inner edge.
	turnWaveBand = image.Rect(72, 132, 408, 268)
	turnBarsBand = image.Rect(80, 120, 400, 250)
)

const (
	turnWavePad  = 30
	turnWordsTop = 318 // the first line of words' baseline
)

// turnJarvisBand is where the Jarvis ring goes on its own: in the middle of the face, clear of the rim.
var turnJarvisBand = image.Rect(64, center-140, side-64, center+140)

// jarvisBar is the Jarvis ring's header on the round face: the name small at the top, inside the rim,
// and what the ring is doing under it between brackets (jarvisWord), with a thin rule between the two
// that stops short of the rim. Straight rather than along the rim, which says listening or thinking in
// its own way around it.
func (r *roundRenderer) jarvisBar(s roundScene) {
	name, word, rule, glows := jarvisInks(s.eq.night, colBackground)
	small, big, sp := jarvisFace(14), jarvisFace(17), 2
	r.textSpaced(small, jarvisName, center-r.widthSpaced(small, jarvisName, sp)/2, 60, name, sp)
	said := jarvisWord(s.eq.phase, s.failed != "", s.now)
	w := r.widthSpaced(big, said, sp)
	r.textSpaced(big, said, center-w/2, 92, word, sp)
	half := 80
	for x := center - half; x <= center+half; x++ {
		a := 0.3
		if x < center-half+12 || x > center+half-12 {
			a = 0.75
		}
		jarvisPutLine(r.dst, x, 69, a, rule, glows)
	}
	// Brackets either side of the word.
	bx := w/2 + 10
	for _, x := range []int{center - bx, center + bx} {
		for y := 78; y <= 96; y++ {
			jarvisPutLine(r.dst, x, y, 0.75, rule, glows)
		}
		in := 1 // the bracket's ends point in, toward the word
		if x > center {
			in = -1
		}
		for _, y := range []int{78, 96} {
			for d := 1; d < 5; d++ {
				jarvisPutLine(r.dst, x+in*d, y, 0.75, rule, glows)
			}
		}
	}
}

// turnFace draws a turn with its picture.
func (r *roundRenderer) turnFace(s roundScene) {
	v := s.eq
	if v.style == "jarvis" {
		// The ring with no words of the turn's (turn_jarvis.go), under the header that says what it is
		// doing; over the reason a request failed, when it did.
		if s.failed == "" {
			drawJarvis(r.dst, turnJarvisBand, v, false, s.now, colBackground)
			r.jarvisBar(s)
			return
		}
		drawJarvis(r.dst, turnWaveBand, v, true, s.now, colBackground)
		r.jarvisBar(s)
		r.failedWords(s, turnWordsTop)
		return
	}
	var pack *turnPackView
	switch {
	case v.wave:
		if r.wb == nil {
			r.wb = &waveBuf{}
		}
		drawWave(r.dst, r.wb, turnWaveBand, turnWavePad, v, colBackground, s.now, 2, 0.22)
	case v.style == "vu":
		drawVU(r.dst, turnBarsBand, v, colBackground)
	case v.style == "orb":
		drawOrb(r.dst, turnWaveBand, v, v.phase, s.now)
	case v.style == "hal":
		drawHAL(r.dst, turnWaveBand, v, v.phase, s.now)
	case v.style == "face":
		drawFace(r.dst, turnWaveBand, v, s.now, colBackground)
	default:
		if pack = addonTurnPack(v.style); pack != nil {
			// The round screen has no room beside the words: either place is drawn above them.
			drawTurnPack(r.dst, turnWaveBand, pack, s.phase, s.failed != "", v, s.now)
		} else {
			drawBars(r.dst, turnBarsBand, v, colBackground, 1, 3)
		}
	}
	if pack != nil && hasTurn2Style(pack.pack) {
		r.packTurnWords(s, pack)
		return
	}

	y := turnWordsTop
	switch s.phase {
	case "listening":
		r.centered(r.body, tr("ui_listening_turn"), y, colListening)
		return
	case "thinking":
		r.centered(r.body, tr("ui_thinking_turn"), y, colThinking)
		y += 36
	}
	answer := s.reply != "" && (s.phase == "replying" || s.phase == "lingering")
	if s.heard != "" {
		lines := 2
		if answer || s.failed != "" {
			lines = 1
		}
		y = r.paragraph(r.small, "“"+s.heard+"”", y, colDim, lines)
		y += 6
	}
	if s.failed != "" {
		r.failedWords(s, y)
		return
	}
	if answer {
		r.replyParagraph(r.body, s.reply, y, colText, 3, s.said)
	}
}

// spotHeadingColor returns the Spot's heading color for phase, dimmed to nightRed at night.
func spotHeadingColor(phase string, night bool) color.RGBA {
	if night {
		return nightRed
	}
	switch phase {
	case addonapi.TurnListening:
		return colListening
	case addonapi.TurnThinking:
		return colThinking
	default:
		return colReplying
	}
}

// spotLetterSpacing scales a turn2 pack's Show 5 letter spacing to the Spot's smaller round face.
func spotLetterSpacing(p *addonapi.TurnPack) int {
	if p == nil || p.Words == nil || p.Words.None || p.Words.LetterSpacing <= 0 {
		return 0
	}
	return max(1, p.Words.LetterSpacing*2/3)
}

// packTurnWords draws the heading and words on the Spot's round screen for a turn2 pack, with the
// heading centered above (or below) the words and following night dimming.
func (r *roundRenderer) packTurnWords(s roundScene, pack *turnPackView) {
	p := &pack.pack
	night := s.eq != nil && s.eq.night
	faces := turnPackFaces(r.faceKey(), p, 24, 26)
	smallFace := r.small
	if faces.small != nil {
		smallFace = faces.small
	}
	bodyFace := r.body
	if faces.body != nil {
		bodyFace = faces.body
	}
	headFace := r.label
	if faces.head != nil {
		headFace = faces.head
	}
	spacing := spotLetterSpacing(p)
	wordsNone := p.WordsNone()

	heardCol, replyCol := colDim, colText
	if night {
		heardCol, replyCol = dimForNight(colDim), nightRed
	}
	if p.Words != nil && !wordsNone {
		heardCol = turnPackColor(p.Words.HeardColor, heardCol, night)
		replyCol = turnPackColor(p.Words.ReplyColor, replyCol, night)
	}
	headCol := spotHeadingColor(s.phase, night)
	heading := turnPackHeading(p, s.phase)
	headBelow := p.Heading != nil && p.Heading.PositionOr() == addonapi.TurnHeadingBelow

	if wordsNone {
		if s.failed != "" && headBelow {
			y := r.failedWords(s, turnWordsTop)
			if heading != "" {
				if avail := chord(y-10) - 56; avail > 40 {
					r.centered(headFace, r.clipToSpaced(headFace, heading, avail, 0), y, headCol)
				}
			}
			return
		}
		if heading != "" {
			avail := chord(turnWordsTop-10) - 56
			r.centered(headFace, r.clipToSpaced(headFace, heading, avail, 0), turnWordsTop, headCol)
		}
		if s.failed != "" {
			y := turnWordsTop
			if heading != "" {
				y += 32
			}
			r.failedWords(s, y)
		}
		return
	}

	y := turnWordsTop
	if heading != "" && !headBelow {
		y = 296
		avail := chord(y-10) - 56
		r.centered(headFace, r.clipToSpaced(headFace, heading, avail, 0), y, headCol)
		y += 30
	} else if heading == "" {
		switch s.phase {
		case "listening":
			r.centeredSpaced(bodyFace, tr("ui_listening_turn"), y, spotHeadingColor(addonapi.TurnListening, night), spacing)
			return
		case "thinking":
			r.centeredSpaced(bodyFace, tr("ui_thinking_turn"), y, spotHeadingColor(addonapi.TurnThinking, night), spacing)
			y += 36
		}
	}

	answer := s.reply != "" && (s.phase == "replying" || s.phase == "lingering")
	if s.heard != "" && s.phase != "listening" {
		lines := 2
		if answer || s.failed != "" || heading != "" {
			lines = 1
		}
		y = r.paragraphSpaced(smallFace, "“"+s.heard+"”", y, heardCol, lines, spacing)
		y += 6
	}
	if s.failed != "" {
		y = r.failedWords(s, y)
	} else if answer {
		maxReply := 3
		if heading != "" {
			maxReply = 2
		}
		y = r.replyParagraphSpaced(bodyFace, s.reply, y, replyCol, maxReply, s.said, spacing)
	}
	if heading != "" && headBelow {
		avail := chord(y-10) - 56
		if avail > 40 {
			r.centered(headFace, r.clipToSpaced(headFace, heading, avail, 0), y, headCol)
		}
	}
}

// centeredSpaced draws s centered horizontally on the Spot face with extra letter spacing.
func (r *roundRenderer) centeredSpaced(face font.Face, s string, baseline int, c color.Color, spacing int) {
	if s == "" {
		return
	}
	r.textSpaced(face, s, center-r.widthSpaced(face, s, spacing)/2, baseline, c, spacing)
}

// paragraphSpaced wraps s to the circle at each line's height with extra letter spacing and draws up
// to maxLines centered.
func (r *roundRenderer) paragraphSpaced(face font.Face, s string, baseline int, c color.Color, maxLines, spacing int) int {
	if spacing <= 0 {
		return r.paragraph(face, s, baseline, c, maxLines)
	}
	lineH := face.Metrics().Height.Round() + 4
	lines, more := r.paragraphLinesSpaced(face, strings.Fields(s), baseline, maxLines, spacing)
	for n, line := range lines {
		avail := chord(baseline-10) - 56
		if n == len(lines)-1 && more {
			line += "…"
		}
		if r.widthSpaced(face, line, spacing) > avail {
			line = r.clipToSpaced(face, line, avail, spacing)
		}
		r.centeredSpaced(face, line, baseline, c, spacing)
		baseline += lineH
	}
	return baseline
}

// paragraphLinesSpaced wraps words to the Spot circle from baseline down with extra letter spacing.
func (r *roundRenderer) paragraphLinesSpaced(face font.Face, words []string, baseline, maxLines, spacing int) (lines []string, more bool) {
	lineH := face.Metrics().Height.Round() + 4
	for n := 0; n < maxLines && len(words) > 0; n++ {
		avail := chord(baseline-10) - 56
		line := words[0]
		k := 1
		for ; k < len(words); k++ {
			try := line + " " + words[k]
			if r.widthSpaced(face, try, spacing) > avail {
				break
			}
			line = try
		}
		words = words[k:]
		lines = append(lines, line)
		baseline += lineH
	}
	return lines, len(words) > 0
}

// replyParagraphSpaced paginates a reply across the Spot circle with extra letter spacing.
func (r *roundRenderer) replyParagraphSpaced(face font.Face, s string, baseline int, c color.Color, maxLines int, said float64, spacing int) int {
	if spacing <= 0 {
		return r.replyParagraph(face, s, baseline, c, maxLines, said)
	}
	words := strings.Fields(s)
	at := int(said * float64(len([]rune(strings.Join(words, " ")))))
	chars := 0
	for {
		lines, more := r.paragraphLinesSpaced(face, words, baseline, maxLines, spacing)
		page := len([]rune(strings.Join(lines, " "))) + 1
		if !more || chars+page > at {
			break
		}
		chars += page
		words = words[len(strings.Fields(strings.Join(lines, " "))):]
	}
	return r.paragraphSpaced(face, strings.Join(words, " "), baseline, c, maxLines, spacing)
}
