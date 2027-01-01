//go:build !dot && !spot

package display

import (
	"errors"
	"fmt"
	"image"
	"image/color"
	"time"

	"golang.org/x/image/font"

	"github.com/HuskerMinion/techo5/echod/internal/feature/addonhost"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// packTurn draws the whole turn page in an add-on's look (addon_turn.go): its pictures above the words,
// as the Orb is laid out, or beside them, as the Face is.
func (r *renderer) packTurn(s scene) {
	v := addonTurnPack(s.eq.style)
	if v == nil {
		r.equalizer(s)
		return
	}
	r.packTurnWith(s, v)
}

// packTurnWith draws the turn page in the look v.
func (r *renderer) packTurnWith(s scene, v *turnPackView) {
	ground := turnGround(s)
	fillCanvas(r.dst, ground)
	failed := s.failed != ""
	if hasTurn2Style(v.pack) {
		r.packTurn2(s, v, failed)
		return
	}
	if v.pack.Place == addonapi.TurnBeside {
		top, bottom := r.s(headerH)+r.s(8), r.h-r.s(14)
		split := r.w * 42 / 100
		drawTurnPack(r.dst, image.Rect(r.s(16), top, split, bottom), v, s.eq.phase, failed, s.eq, s.now)
		left := split + r.s(24)
		lines := r.eqWords(s, bottom-top, r.w-r.margin-left)
		words := 0
		for _, l := range lines {
			words += l.lineH
		}
		r.eqTextAt(lines, top+max(0, (bottom-top-words)/2), bottom, left)
		return
	}
	top, bot, under, bottom, lines := r.eqLayout(s, 58)
	drawTurnPack(r.dst, image.Rect(r.s(40), top, r.w-r.s(40), bot), v, s.eq.phase, failed, s.eq, s.now)
	r.eqText(lines, bot+under, bottom)
}

// packLine is one styled line of words or heading drawn for a turn2 pack.
type packLine struct {
	face     font.Face
	text     string
	c        color.RGBA
	lineH    int
	gapAfter int
	spacing  int
	rtl      bool
}

// packTurn2 draws a turn page whose pack sets turn2 heading, words or font options.
func (r *renderer) packTurn2(s scene, v *turnPackView, failed bool) {
	top, bottom := r.s(headerH)+r.s(8), r.h-r.s(14)
	if v.pack.WordsNone() && turnPackHeading(&v.pack, s.phase) == "" && !failed {
		drawTurnPack(r.dst, image.Rect(r.s(40), top, r.w-r.s(40), bottom), v, s.eq.phase, failed, s.eq, s.now)
		return
	}
	if v.pack.Place == addonapi.TurnBeside {
		split := r.w * 42 / 100
		drawTurnPack(r.dst, image.Rect(r.s(16), top, split, bottom), v, s.eq.phase, failed, s.eq, s.now)
		left := split + r.s(24)
		lines := r.packTurnWords(s, &v.pack, bottom-top, r.w-r.margin-left)
		wordsH := packLinesHeight(lines)
		y := top + max(0, (bottom-top-wordsH)/2)
		if v.pack.Words != nil && !v.pack.Words.None {
			switch v.pack.Words.Align {
			case addonapi.TurnAlignTop:
				y = top
			case addonapi.TurnAlignBottom:
				y = max(top, bottom-wordsH)
			}
		}
		r.packTextAt(lines, y, bottom, left)
		return
	}
	under := r.s(54)
	lines := r.packTurnWords(s, &v.pack, bottom-(r.h*28/100)-under, r.w-2*r.margin)
	wordsH := packLinesHeight(lines)
	bot := min(r.h*58/100, bottom-under-wordsH)
	bot = max(bot, r.h*28/100)
	drawTurnPack(r.dst, image.Rect(r.s(40), top, r.w-r.s(40), bot), v, s.eq.phase, failed, s.eq, s.now)
	r.packTextAt(lines, bot+under, bottom, -1)
}

// packLinesHeight is the vertical room lines occupy, including gaps between sections.
func packLinesHeight(lines []packLine) int {
	h := 0
	for _, l := range lines {
		h += l.lineH + l.gapAfter
	}
	return h
}

// packTurnWords lays out a turn2 pack's heading, heard text and answer within room and maxW.
func (r *renderer) packTurnWords(s scene, p *addonapi.TurnPack, room, maxW int) []packLine {
	accent, heardCol, replyCol := color.RGBA{120, 220, 140, 255}, color.RGBA{170, 178, 190, 255}, color.RGBA{240, 244, 250, 255}
	if skin() != skinNone {
		accent, heardCol, replyCol = amber, dim, cream
	}
	if s.eq.night {
		accent, heardCol, replyCol = color.RGBA{255, 90, 70, 255}, color.RGBA{150, 110, 105, 255}, color.RGBA{255, 140, 120, 255}
	}
	faces := turnPackFaces(r.faceKey(), p, r.s(34), r.s(42))
	smallFace := r.small
	if faces.small != nil {
		smallFace = faces.small
	}
	bodyFace := r.body
	if faces.body != nil {
		bodyFace = faces.body
	}
	headFace := r.small
	if faces.head != nil {
		headFace = faces.head
	}
	wordsNone := p.WordsNone()
	spacing := 0
	if p.Words != nil && !wordsNone {
		heardCol = turnPackColor(p.Words.HeardColor, heardCol, s.eq.night)
		replyCol = turnPackColor(p.Words.ReplyColor, replyCol, s.eq.night)
		if p.Words.LetterSpacing > 0 {
			spacing = r.s(p.Words.LetterSpacing)
		}
	}

	heading := turnPackHeading(p, s.phase)
	headBelow := p.Heading != nil && p.Heading.PositionOr() == addonapi.TurnHeadingBelow
	var headLine *packLine
	if heading != "" {
		hl := packLine{
			face:  headFace,
			text:  r.clipToSpaced(headFace, heading, maxW, 0),
			c:     accent,
			lineH: r.s(42),
			rtl:   isRTLText(heading),
		}
		headLine = &hl
	}

	var out []packLine
	headReserve := 0
	if headLine != nil && headBelow {
		headReserve = headLine.lineH + r.s(8)
	}
	if headLine != nil && !headBelow {
		out = append(out, *headLine)
	} else if headLine == nil && !wordsNone {
		switch s.phase {
		case "listening":
			lbl := tr("ui_listening_turn")
			out = append(out, packLine{face: smallFace, text: lbl, c: accent, lineH: r.s(42), spacing: spacing, rtl: isRTLText(lbl)})
		case "thinking":
			lbl := tr("ui_thinking_turn")
			out = append(out, packLine{face: smallFace, text: lbl, c: accent, lineH: r.s(42), spacing: spacing, rtl: isRTLText(lbl)})
		}
	}
	if !wordsNone && s.heard != "" && s.phase != "listening" {
		if len(out) > 0 && headLine != nil && !headBelow {
			out[len(out)-1].gapAfter = r.s(6)
		}
		heardRTL := isRTLText(s.heard)
		for _, l := range r.wrapSpaced(smallFace, "“"+s.heard+"”", maxW, spacing) {
			out = append(out, packLine{face: smallFace, text: l, c: heardCol, lineH: r.s(40), spacing: spacing, rtl: heardRTL})
		}
		out[len(out)-1].gapAfter = r.s(10)
	}
	reply, said := "", s.said
	if !wordsNone {
		reply = s.reply
	}
	if line := failedLine(s.failed); line != "" {
		reply, said, replyCol = line, 1, amber
		if s.eq.night {
			replyCol = accent
		}
	}
	if reply != "" && (s.phase == "replying" || s.phase == "lingering") {
		if len(out) == 1 && headLine != nil && !headBelow {
			out[0].gapAfter = r.s(6)
		}
		replyRTL := isRTLText(reply)
		used := headReserve + packLinesHeight(out)
		face, lineH := bodyFace, r.s(52)
		lines := r.wrapSpaced(face, reply, maxW, spacing)
		if used+len(lines)*lineH > room {
			face, lineH = smallFace, r.s(42)
			lines = r.wrapSpaced(face, reply, maxW, spacing)
		}
		fit := max(1, (room-used)/lineH)
		if len(lines) > fit {
			lines = r.wrapSpaced(face, reply, maxW-r.widthSpaced(face, " …", spacing), spacing)
		}
		for _, l := range replyPage(lines, fit, said) {
			out = append(out, packLine{face: face, text: l, c: replyCol, lineH: lineH, spacing: spacing, rtl: replyRTL})
		}
	}
	if headLine != nil && headBelow {
		if len(out) > 0 {
			out[len(out)-1].gapAfter = r.s(8)
		}
		out = append(out, *headLine)
	}
	return out
}

// packTextAt draws lines against left (right-aligning RTL lines against the right margin), or
// centered for left below 0, with each line's letter spacing.
func (r *renderer) packTextAt(lines []packLine, y, bottom, left int) {
	for i, l := range lines {
		base := y + l.lineH - r.s(14)
		last := i+1 < len(lines) && base+l.gapAfter+lines[i+1].lineH > bottom+r.s(10)
		text := l.text
		if last {
			text += " …"
		}
		x := left
		switch {
		case x < 0:
			x = (r.w - r.widthSpaced(l.face, text, l.spacing)) / 2
		case l.rtl:
			if sp := lineSpacing(text, l.spacing); sp > 0 {
				x = r.w - r.margin - r.widthSpaced(l.face, text, sp)
			} else {
				x = r.lineStartXDir(l.face, text, true)
			}
			if x < left {
				x = left
			}
		}
		r.textSpaced(l.face, text, x, base, l.c, l.spacing)
		if last {
			return
		}
		y += l.lineH + l.gapAfter
	}
}

// RenderTurnPack draws a turn in an add-on's look on a Show (show5 or show8) with the device's own
// layout code, in each phase (addonapi.TurnPhases) with words a turn would have: what the fake daemon
// writes as PNGs, so an author sees a look without a device. Loud frames are drawn at a middling voice;
// a phase played once is drawn at its end, one played over and over a little way in.
func RenderTurnPack(screen string, tf TurnPackFrames) (map[string]*image.RGBA, error) {
	size, ok := AddonScreens[screen]
	if !ok || screen == "spot" {
		return nil, fmt.Errorf("display: a turn look is drawn for show5 or show8, not %q", screen)
	}
	v := decodeTurnFrames("preview", tf)
	if v == nil {
		return nil, errors.New("display: a frame of the look does not decode")
	}
	heard, reply := "What's the weather tomorrow?", "Tomorrow will be sunny, with a high of 74 and a low of 51."
	start := time.Date(2026, 12, 3, 20, 0, 0, 0, time.Local)
	out := map[string]*image.RGBA{}
	for _, phase := range addonapi.TurnPhases {
		if base := turnOverBase(v.pack.Over); v.pack.OverPage() && base != "" {
			resetAddonTurnPhase()
			out[phase] = renderTurnPackOver(size, v, base, phase, heard, reply, start)
			continue
		}
		level := make([]float64, eqBands)
		for i := range level {
			level[i] = 0.55
		}
		s := scene{now: start, phase: phase, eq: &eqView{level: level, peak: level}}
		switch phase {
		case addonapi.TurnThinking:
			s.heard = heard
		case addonapi.TurnReplying:
			s.heard, s.reply = heard, reply
		case addonapi.TurnDone:
			s.phase, s.heard, s.reply = "lingering", heard, reply
		case addonapi.TurnFailed:
			s.phase, s.heard, s.failed = "lingering", heard, "no answer"
		}
		s.eq.phase = s.phase
		ph := v.pack.Phase(phase)
		addonTurn.mu.Lock()
		addonTurn.phase, addonTurn.since = phase, start
		addonTurn.mu.Unlock()
		s.now = start.Add(400 * time.Millisecond)
		if fps := v.pack.PhaseFPS(phase); ph.Once && fps > 0 {
			s.now = start.Add(time.Duration(len(ph.Frames)) * time.Second / time.Duration(fps))
		}
		img := image.NewRGBA(image.Rect(0, 0, size.X, size.Y))
		newRenderer(img).packTurnWith(s, v)
		out[phase] = img
	}
	return out, nil
}

// TurnPackFrames is an add-on's look and its frames' bytes, as the host keeps them.
type TurnPackFrames = addonhost.TurnFrames
