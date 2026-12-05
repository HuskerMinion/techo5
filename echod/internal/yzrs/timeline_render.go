package yzrs

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"log/slog"
	"strings"
	"sync"
	"time"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/math/fixed"
)

// Phase 2 layout: on CLOCK the kinari clock zone is x 0-railLeft and the navy
// timeline rail is railLeft-960. The navy ground hides the panel's yellowing on
// the right (owner decision 2026-12-03). MUSE is the same timeline full screen.
const railLeft = 612

// iconSize is the fixed on-screen size of the timeline icons. The two bundled
// icons are the thick-line, reversed versions made for this size.
const iconSize = 36

// Lines of body text per post: right rail and MUSE tab.
const railLines, museLines = 3, 8

// bodyLine is the distance between body baselines; cards are laid out from it.
const bodyLine = 30

var railArea = image.Rect(railLeft+16, 68, 960-16, 404)
var museArea = image.Rect(36, 68, 924, 374)

// Reversed palette B for the navy ground: only kinari lowered towards navy, no
// new hue. Terracotta is not used for small text on navy (too little contrast).
var paperDim = blendColor(paper, navy, 38) // names, times, labels
var railRule = blendColor(paper, navy, 80) // dividers, quiet borders
var navyTile = blendColor(paper, navy, 92) // tab fill on navy

type timelineCache struct {
	mu     sync.Mutex
	lines  map[string][]string
	logged map[string]bool
}

func loadIcon(name string) (*image.RGBA, error) {
	raw, e := assets.ReadFile("assets/" + name)
	if e != nil {
		return nil, e
	}
	src, e := png.Decode(bytes.NewReader(raw))
	if e != nil {
		return nil, e
	}
	// Scale the drawn part (alpha bounds) to fit iconSize, keeping its shape.
	b := opaqueBounds(src)
	w, h := iconSize, iconSize
	if b.Dx() > b.Dy() {
		h = (b.Dy()*iconSize + b.Dx()/2) / b.Dx()
	} else {
		w = (b.Dx()*iconSize + b.Dy()/2) / b.Dy()
	}
	dst := image.NewRGBA(image.Rect(0, 0, iconSize, iconSize))
	at := image.Rect((iconSize-w)/2, (iconSize-h)/2, (iconSize-w)/2+w, (iconSize-h)/2+h)
	xdraw.CatmullRom.Scale(dst, at, src, b, xdraw.Src, nil)
	return dst, nil
}

func opaqueBounds(img image.Image) image.Rectangle {
	b := img.Bounds()
	out := image.Rectangle{}
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if _, _, _, a := img.At(x, y).RGBA(); a > 0 {
				out = out.Union(image.Rect(x, y, x+1, y+1))
			}
		}
	}
	if out.Empty() {
		return b
	}
	return out
}

func postName(from string) string {
	switch from {
	case "muse":
		return "Muse"
	case "user":
		return "や印"
	}
	return "SYSTEM"
}

func kindLabel(kind string) string {
	switch kind {
	case "memo":
		return "メモ"
	case "reminder":
		return "リマインド"
	}
	return ""
}

// postLines is the plain, wrapped and clipped body of a post. Results are
// cached by id because the screen is redrawn every second.
func (r *Renderer) postLines(p Post, width, maxLines int) []string {
	key := fmt.Sprintf("%s|%d|%d", p.ID, width, maxLines)
	c := &r.timeline
	c.mu.Lock()
	defer c.mu.Unlock()
	if lines, ok := c.lines[key]; ok {
		return lines
	}
	if c.lines == nil || len(c.lines) > 256 {
		c.lines, c.logged = map[string][]string{}, map[string]bool{}
	}
	text, replaced := replaceMissing(plainText(p.Text), r.HasGlyph)
	if replaced > 0 && !c.logged[p.ID] {
		slog.Info("yzrs timeline glyphs replaced", "id", safeID(p.ID), "count", replaced)
		c.logged[p.ID] = true
	}
	lines := wrapLines(text, r.body, width, maxLines)
	c.lines[key] = lines
	return lines
}

// Characters that should not start a line (Japanese closing marks, plus the
// two closing angle brackets U+3009 and U+300B).
var lineClosers = "、。，．）」』】〕！？ー…・" + string([]rune{0x3009, 0x300b})

// wrapLines breaks text into at most maxLines lines no wider than width. Line
// breaks in the text are kept. When text remains, the last line ends with an
// ellipsis.
func wrapLines(text string, face font.Face, width, maxLines int) []string {
	advance := func(chars []rune) int {
		var w fixed.Int26_6
		for _, ch := range chars {
			a, _ := face.GlyphAdvance(ch)
			w += a
		}
		return w.Ceil()
	}
	var lines []string
	for _, para := range strings.Split(text, "\n") {
		chars := []rune(para)
		if len(chars) == 0 {
			lines = append(lines, "")
		}
		for len(chars) > 0 && len(lines) <= maxLines {
			cut := 0
			var w fixed.Int26_6
			for cut < len(chars) {
				a, _ := face.GlyphAdvance(chars[cut])
				if (w + a).Ceil() > width {
					break
				}
				w += a
				cut++
			}
			cut = max(cut, 1)
			for cut < len(chars) && cut > 1 && strings.ContainsRune(lineClosers, chars[cut]) {
				cut--
			}
			lines = append(lines, string(chars[:cut]))
			chars = chars[cut:]
		}
		if len(lines) > maxLines {
			break
		}
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) > maxLines {
		lines = lines[:maxLines]
		last := []rune(strings.TrimRight(lines[maxLines-1], " "))
		for len(last) > 0 && advance(append(append([]rune(nil), last...), '…')) > width {
			last = last[:len(last)-1]
		}
		lines[maxLines-1] = string(last) + "…"
	}
	return lines
}

// drawPosts lays cards from the scroll position down to the bottom of area and
// returns how many were drawn. Newest posts come first.
func (r *Renderer) drawPosts(dst draw.Image, f Frame, area image.Rectangle, maxLines int) int {
	posts := f.Timeline
	if len(posts) == 0 {
		r.text(dst, area.Min.X, area.Min.Y+28, area.Dx(), "まだ投稿はありません。", r.normal, paperDim)
		return 0
	}
	start := min(max(f.Scroll, 0), len(posts)-1)
	textLeft := area.Min.X + iconSize + 12
	y := area.Min.Y
	drawn := 0
	for _, p := range posts[start:] {
		lines := r.postLines(p, area.Max.X-textLeft, maxLines)
		height := bodyLine*len(lines) + 30
		if drawn > 0 && y+height > area.Max.Y {
			break
		}
		var icon *image.RGBA
		switch p.From {
		case "muse":
			icon = r.museIcon
		case "user":
			icon = r.userIcon
		}
		if icon != nil {
			draw.Draw(dst, icon.Bounds().Add(image.Pt(area.Min.X, y+2)), icon, image.Point{}, draw.Over)
		}
		name := postName(p.From)
		meta := relativeTime(p.TS, f.Now)
		if k := kindLabel(p.Kind); k != "" {
			meta = k + "  " + meta
		}
		r.text(dst, textLeft, y+16, area.Max.X-textLeft, name, r.small, paperDim)
		nameWidth := font.MeasureString(r.faceFor(name, r.small), name).Ceil()
		r.text(dst, textLeft+nameWidth+12, y+16, area.Max.X-textLeft-nameWidth-12, meta, r.small, paperDim)
		for i, ln := range lines {
			r.text(dst, textLeft, y+44+i*bodyLine, area.Max.X-textLeft, ln, r.body, paper)
		}
		y += height
		drawn++
		if y+8 < area.Max.Y {
			rect(dst, image.Rect(area.Min.X, y-9, area.Max.X, y-8), railRule)
		}
	}
	return drawn
}

func (r *Renderer) drawRail(dst draw.Image, f Frame) {
	r.text(dst, railArea.Min.X, 42, 180, "TIMELINE", r.small, paperDim)
	rect(dst, image.Rect(railArea.Min.X, 60, railArea.Max.X, 61), railRule)
	shown := r.drawPosts(dst, f, railArea, railLines)
	r.drawScroll(dst, f, shown)
}

func (r *Renderer) drawMuse(dst draw.Image, f Frame) {
	r.text(dst, hudLeft, 42, 100, "MUSE", r.normal, paper)
	box := image.Rect(130, 12, 400, 52)
	if label, ok := routeLabel(f.Route, f.Now); ok && f.Voice.Phase != "LISTENING" && f.Voice.Phase != "TRANSCRIBING" {
		r.text(dst, box.Min.X+4, box.Min.Y+29, 560, label, r.normal, paper)
	} else {
		r.drawPTTState(dst, f.Voice, box)
	}
	rect(dst, image.Rect(museArea.Min.X, 60, museArea.Max.X, 61), railRule)
	shown := r.drawPosts(dst, f, museArea, museLines)
	r.drawScroll(dst, f, shown)
}

// drawPTTState shows that the F8 PTT is listening or being transcribed. This is
// not the wake-word listening display (phase 3).
func (r *Renderer) drawPTTState(dst draw.Image, v PTTView, box image.Rectangle) {
	switch {
	case v.Phase == "LISTENING":
		roundedRect(dst, box, box.Dy()/2, rust)
		dot(dst, box.Min.X+24, box.Min.Y+box.Dy()/2, 7, paper)
		r.text(dst, box.Min.X+42, box.Min.Y+29, box.Dx()-50, "聞き取り中", r.normal, paper)
	case v.Phase == "TRANSCRIBING":
		roundedRect(dst, box, box.Dy()/2, paper)
		roundedRect(dst, box.Inset(2), box.Dy()/2-2, navy)
		r.text(dst, box.Min.X+22, box.Min.Y+29, box.Dx()-30, "文字起こし中…", r.normal, paper)
	case v.Connected:
		r.text(dst, box.Min.X+4, box.Min.Y+27, box.Dx(), "F8 で話す", r.small, paperDim)
	default:
		r.text(dst, box.Min.X+4, box.Min.Y+27, box.Dx(), "PC 未接続", r.small, paperDim)
	}
}

// RouteNotice is where the PC bridge sent the last utterance: "muse", "cc",
// "memo" or "paste". Text is empty for paste.
type RouteNotice struct {
	Dest, Text string
	At         time.Time
}

// routeShown is how long a route notice stays on the MUSE and VOICE screens.
const routeShown = 15 * time.Second

func routeLabel(n RouteNotice, now time.Time) (string, bool) {
	if n.At.IsZero() || now.Sub(n.At) > routeShown || now.Before(n.At.Add(-time.Minute)) {
		return "", false
	}
	switch n.Dest {
	case "muse":
		return "Muse へ送りました", true
	case "cc":
		return "Claude へ送りました", true
	case "memo":
		return "メモに記録しました", true
	case "paste":
		return "paste しました", true
	}
	return "", false
}

// ScrollBounds are the two buttons under the timeline: dir -1 shows newer
// posts, +1 older. They sit at the same place on CLOCK and MUSE.
func ScrollBounds(dir int) image.Rectangle {
	if dir < 0 {
		return image.Rect(railLeft+16, 410, railLeft+164, 466)
	}
	return image.Rect(960-164, 410, 960-16, 466)
}

// scrollHit is where a scroll button answers a touch: the button plus the space
// around it, split halfway between the two buttons, down to the bottom edge.
func scrollHit(dir int) image.Rectangle {
	mid := (ScrollBounds(-1).Max.X + ScrollBounds(1).Min.X) / 2
	top := max(ScrollBounds(dir).Min.Y-8, railArea.Max.Y)
	if dir < 0 {
		return image.Rect(railLeft, top, mid, 480)
	}
	return image.Rect(mid, top, 960, 480)
}

// TimelineAt reports whether a point is on the timeline of a mode: the right
// rail on CLOCK, the body on MUSE. VOICE has none. Phase 3A: a vertical swipe
// that starts here scrolls the timeline.
func TimelineAt(mode, x, y int) bool {
	switch mode {
	case ModeClock:
		return image.Pt(x, y).In(railArea)
	case ModeMuse:
		return image.Pt(x, y).In(museArea)
	}
	return false
}

// ScrollIndex is where a scrolled-back timeline stands now. It follows the post
// it was left on (anchor), so posts arriving on top do not move it; if that post
// has gone, the old index stays, within the list.
func ScrollIndex(posts []Post, anchor string, index int) int {
	if anchor != "" {
		for i, p := range posts {
			if p.ID == anchor {
				return i
			}
		}
	}
	return min(max(index, 0), max(len(posts)-1, 0))
}

func ScrollAt(x, y int) (int, bool) {
	for _, dir := range []int{-1, 1} {
		if image.Pt(x, y).In(scrollHit(dir)) {
			return dir, true
		}
	}
	return 0, false
}

func (r *Renderer) drawScroll(dst draw.Image, f Frame, shown int) {
	start := min(max(f.Scroll, 0), max(len(f.Timeline)-1, 0))
	for _, b := range []struct {
		dir     int
		label   string
		enabled bool
	}{
		{-1, "新しい", start > 0},
		{1, "古い", start+shown < len(f.Timeline)},
	} {
		box := ScrollBounds(b.dir)
		border, fg := railRule, railRule
		if b.enabled {
			border, fg = paperDim, paper
		}
		roundedRect(dst, box, 10, border)
		roundedRect(dst, box.Inset(1), 9, navy)
		triangle(dst, box.Min.X+30, box.Min.Y+box.Dy()/2, 10, b.dir, fg)
		r.text(dst, box.Min.X+50, box.Min.Y+36, box.Dx()-56, b.label, r.normal, fg)
	}
}

// triangle points up (dir -1) or down (dir +1).
func triangle(dst draw.Image, cx, cy, size, dir int, c color.Color) {
	for i := 0; i <= size; i++ {
		y := cy - size/2 + i
		if dir > 0 {
			y = cy + size/2 - i
		}
		rect(dst, image.Rect(cx-i, y, cx+i+1, y+1), c)
	}
}

func dot(dst draw.Image, cx, cy, radius int, c color.Color) {
	for y := -radius; y <= radius; y++ {
		for x := -radius; x <= radius; x++ {
			if x*x+y*y <= radius*radius {
				dst.Set(cx+x, cy+y, c)
			}
		}
	}
}

// connectionDot replaces the 更新 button. Filled: the PC bridge is connected on
// the persistent /ptt link. Hollow ring: not connected.
var connectionDot = image.Pt(828, 35)

func (r *Renderer) drawConnection(dst draw.Image, connected, onNavy bool) {
	on, off, ground := navy, muted, paper
	if onNavy {
		on, off, ground = paper, paperDim, navy
	}
	if connected {
		dot(dst, connectionDot.X, connectionDot.Y, 7, on)
		return
	}
	dot(dst, connectionDot.X, connectionDot.Y, 7, off)
	dot(dst, connectionDot.X, connectionDot.Y, 5, ground)
}

// Phase 3B: the wake word switch on the VOICE tab, and the big listening sign a
// turn opened by the wake word shows on every tab.
var wakeToggle = image.Rect(640, 140, 912, 196)

// WakeToggleAt reports whether a tap on the given tab is on the wake switch.
func WakeToggleAt(mode, x, y int) bool {
	return mode == ModeVoice && image.Pt(x, y).In(wakeToggle.Inset(-8))
}

func (r *Renderer) drawWakeToggle(dst draw.Image, f Frame) {
	label, fill, fg := "呼びかけ OFF", tile, muted
	if f.WakeOn {
		label, fill, fg = "呼びかけ ON", navy, paper
	}
	roundedRect(dst, wakeToggle, 12, rule)
	roundedRect(dst, wakeToggle.Inset(1), 11, fill)
	r.center(dst, wakeToggle.Min.X, wakeToggle.Min.Y+37, wakeToggle.Dx(), label, r.normal, fg)
	if f.WakeWord != "" {
		r.center(dst, wakeToggle.Min.X, wakeToggle.Max.Y+28, wakeToggle.Dx(), "語: "+f.WakeWord+"（試行）", r.small, muted)
	}
}

func (r *Renderer) drawListening(dst draw.Image) {
	box := image.Rect(170, 110, 790, 350)
	roundedRect(dst, box.Inset(-4), 26, rust)
	roundedRect(dst, box, 22, navy)
	r.center(dst, box.Min.X, box.Min.Y+118, box.Dx(), "聞いています", r.title, paper)
	r.center(dst, box.Min.X, box.Min.Y+182, box.Dx(), "呼びかけで開きました。話し終えると止まります", r.normal, paperDim)
}
