package yzrs

import (
	"encoding/json"
	"time"
)

// GarbageCalendar is the Chofu City household waste calendar for one district,
// as a table of dates (2026-12-21). It is deliberately NOT reduced to weekday
// rules: collection alternates every other week and has exceptions around the
// New Year, so the date table is the only source. A date outside the table is
// unknown, never guessed.
type GarbageCalendar struct {
	Source    string              `json:"source"`
	Area      string              `json:"area"`
	ValidFrom string              `json:"valid_from"`
	ValidTo   string              `json:"valid_to"`
	Deadline  string              `json:"deadline"` // "08:00": put the waste out before this
	Days      map[string][]string `json:"days"`
}

// garbageDeadlineHour is when "today" stops being the day to watch: before it the
// screen stresses today's collection, from it on tomorrow's. The table carries
// the same time as text; this is the checked hour of that value.
const garbageDeadlineHour = 8

func parseGarbage(raw []byte) (*GarbageCalendar, error) {
	var g GarbageCalendar
	if err := json.Unmarshal(raw, &g); err != nil {
		return nil, err
	}
	return &g, nil
}

// Lookup returns the kinds collected on a date. known is false when the date is
// outside the table's range or missing from it; known with no kinds means a day
// without collection.
func (g *GarbageCalendar) Lookup(day time.Time) (kinds []string, known bool) {
	if g == nil {
		return nil, false
	}
	key := day.In(JST).Format("2006-01-02")
	if key < g.ValidFrom || key > g.ValidTo {
		return nil, false
	}
	kinds, known = g.Days[key]
	return kinds, known
}

// Covers reports whether a date is inside the table's stated range.
func (g *GarbageCalendar) Covers(day time.Time) bool {
	if g == nil {
		return false
	}
	key := day.In(JST).Format("2006-01-02")
	return key >= g.ValidFrom && key <= g.ValidTo
}

// garbageShort is the one- or two-character name used in the week list. A kind
// that is not listed is shown by its full name, never dropped.
var garbageShort = map[string]string{
	"燃やせるごみ":     "燃",
	"燃やせないごみ":    "不燃",
	"容器包装プラスチック": "プラ",
	"ペットボトル":     "ペット",
	"古紙・古布":      "古紙",
	"シュレッダー紙":    "紙",
}

func shortKind(kind string) string {
	if s, ok := garbageShort[kind]; ok {
		return s
	}
	return kind
}

// emphasisDay is the day to stress on the CLOCK screen: today before 08:00,
// tomorrow from 08:00 on.
func emphasisDay(now time.Time) int {
	if now.In(JST).Hour() >= garbageDeadlineHour {
		return 1
	}
	return 0
}
