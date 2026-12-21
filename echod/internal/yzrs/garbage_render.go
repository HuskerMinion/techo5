package yzrs

import (
	"image"
	"image/draw"
	"time"

	"golang.org/x/image/font"
)

// The garbage panel on CLOCK (2026-12-21), x panelLeft..panelRight:
//
//	ごみ出し                    8:00まで
//	[今日  21 | 燃やせないごみ・有害 ]   today
//	[明日  22 | ペットボトル        ]   tomorrow
//	 21 月  不燃・有害                   seven days from today
//	 ...
//
// Before 08:00 today is stressed (terracotta), from 08:00 tomorrow is: that is
// the day whose waste is put out next.
const (
	garbageHeadBaseline = 98
	garbageBoxH         = 64
	garbageRowH         = 28
	garbageNeedsUpdate  = "ごみデータ更新が必要"
)

var (
	garbageTodayBox    = image.Rect(panelLeft, 120, panelRight, 120+garbageBoxH)
	garbageTomorrowBox = image.Rect(panelLeft, 192, panelRight, 192+garbageBoxH)
	garbageWeekTop     = 270
)

// wrapKinds lays kinds out in at most maxLines lines no wider than width. A line
// breaks only between kinds; the last line takes whatever is left (and is
// clipped with an ellipsis by text).
func wrapKinds(face font.Face, kinds []string, width, maxLines int) []string {
	var lines []string
	cur := ""
	for _, k := range kinds {
		next := k
		if cur != "" {
			next = cur + "・" + k
		}
		if cur != "" && font.MeasureString(face, next).Ceil() > width && len(lines) < maxLines-1 {
			lines = append(lines, cur)
			next = k
		}
		cur = next
	}
	if cur != "" {
		lines = append(lines, cur)
	}
	return lines
}

// drawKindsBox draws one of the two big rows: label, date and the formal names.
func (r *Renderer) drawKindsBox(dst draw.Image, box image.Rectangle, label string, day time.Time, kinds []string, known, stressed bool) {
	fill, edge, fg, dim := ground, rule, paper, paperDim
	// A day the calendar does not know is never stressed: nothing is claimed for it.
	if stressed && known {
		fill, edge, dim = rustDeep, rust, paper
	}
	roundedRect(dst, box, 12, edge)
	roundedRect(dst, box.Inset(1), 11, fill)
	r.text(dst, box.Min.X+14, box.Min.Y+27, 50, label, r.small, dim)
	r.text(dst, box.Min.X+14, box.Min.Y+50, 54, day.Format("1/2"), r.small, dim)
	rect(dst, image.Rect(box.Min.X+66, box.Min.Y+12, box.Min.X+67, box.Max.Y-12), edge)
	textX, width := box.Min.X+78, box.Dx()-78-8
	var lines []string
	switch {
	case !known:
		lines, fg = []string{"データなし"}, dim
	case len(kinds) == 0:
		lines, fg = []string{"なし"}, dim
	default:
		lines = wrapKinds(r.kind, kinds, width, 2)
	}
	// Centre one or two lines of 24px in the box.
	y := box.Min.Y + (box.Dy()-24*len(lines))/2 + 18
	for i, ln := range lines {
		r.text(dst, textX, y+i*24, width, ln, r.kind, fg)
	}
}

func (r *Renderer) drawGarbage(dst draw.Image, now time.Time) {
	today := now
	days := make([]time.Time, 7)
	for i := range days {
		days[i] = today.AddDate(0, 0, i)
	}
	stress := emphasisDay(now)
	allKnown := true
	for _, d := range days {
		if !r.garbage.Covers(d) {
			allKnown = false
		}
	}
	r.text(dst, panelLeft, garbageHeadBaseline, 120, "ごみ出し", r.normal, paper)
	if allKnown {
		r.text(dst, panelRight-110, garbageHeadBaseline, 110, "8:00まで", r.small, paperDim)
	} else {
		note := garbageNeedsUpdate
		w := font.MeasureString(r.small, note).Ceil()
		r.text(dst, panelRight-w, garbageHeadBaseline, w+2, note, r.small, rust)
	}
	rect(dst, image.Rect(panelLeft, 108, panelRight, 109), rule)
	for i, box := range []image.Rectangle{garbageTodayBox, garbageTomorrowBox} {
		kinds, known := r.garbage.Lookup(days[i])
		r.drawKindsBox(dst, box, []string{"今日", "明日"}[i], days[i], kinds, known, i == stress)
	}
	for i, d := range days {
		row := image.Rect(panelLeft, garbageWeekTop+i*garbageRowH, panelRight, garbageWeekTop+(i+1)*garbageRowH)
		fg, dim := paper, paperDim
		kinds, known := r.garbage.Lookup(d)
		if i == stress && known {
			roundedRect(dst, row.Inset(1), 8, rustDeep)
			dim = paper
		}
		base := row.Min.Y + 20
		r.text(dst, row.Min.X+12, base, 30, d.Format("2"), r.row, dim)
		r.text(dst, row.Min.X+46, base, 24, weekdayJP[d.Weekday()], r.row, dim)
		text := ""
		switch {
		case !known:
			text, fg = "—", dim
		case len(kinds) == 0:
			text, fg = "なし", dim
		default:
			for j, k := range kinds {
				if j > 0 {
					text += "・"
				}
				text += shortKind(k)
			}
		}
		r.text(dst, row.Min.X+84, base, row.Max.X-row.Min.X-84-8, text, r.row, fg)
	}
}
