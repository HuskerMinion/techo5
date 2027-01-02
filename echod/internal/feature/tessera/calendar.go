package tessera

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
)

// A calendar's tile (#1442). Tessera's docs/CALENDAR.md says what its events are - times, a title, a
// place, the color of their calendar, the nearest first, and a count of those left out - and that they
// travel in the tile's state message as x.cal. It does not say how they are written there, and its
// source is AGPL and was not read, so nothing is read from x.cal yet: the tile says Free or Busy from
// the calendar's state. calendarShapes logs the form a real message has, which is what reading it
// waits for.

// calendarShapes logs the form of the calendar tiles' extras, a few different ones a run.
var calendarShapes shapeLog

// logCalendar logs the form of t's extras if it is a calendar's tile that came with some.
func logCalendar(t Tile) {
	if domain(t.Entity) == "calendar" && len(t.X) > 0 {
		calendarShapes.add(t.X)
	}
}

const (
	shapeForms = 6   // forms logged a run
	shapeLong  = 600 // the longest line logged
	shapeDeep  = 6   // how far into the message it looks
)

// shapeLog logs the forms it has not seen, up to shapeForms of them.
type shapeLog struct {
	mu   sync.Mutex
	seen []string
}

// add logs the form of a tile's extras: see shapeOf for what of them that is.
func (l *shapeLog) add(x json.RawMessage) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.seen) >= shapeForms {
		return
	}
	var v any
	if len(x) > 0 && json.Unmarshal(x, &v) != nil {
		return
	}
	s := shapeOf(v, 0)
	if len(s) > shapeLong {
		s = s[:shapeLong] + "..."
	}
	if slices.Contains(l.seen, s) {
		return
	}
	l.seen = append(l.seen, s)
	slog.Info("tessera: a calendar tile's extras", "bytes", len(x), "form", s)
}

// shapeOf is the form of a message's value and none of what it says: an object's field names, a list's
// length and the forms in it, a number's digits counted, and of a text only its length, or for a moment
// in time the order of its digits ("0000-00-00T00:00"). A field name that can be somebody's is counted
// too (plainKey).
func shapeOf(v any, deep int) string {
	if deep > shapeDeep {
		return "..."
	}
	switch v := v.(type) {
	case nil:
		return "null"
	case bool:
		return "bool"
	case float64:
		kind := "int"
		if v != float64(int64(v)) {
			kind = "float"
		}
		sign := ""
		if v < 0 {
			sign, v = "-", -v
		}
		return fmt.Sprintf("%s%s%d", sign, kind, len(fmt.Sprintf("%.0f", v)))
	case string:
		if form, ok := momentForm(v); ok {
			return form
		}
		return fmt.Sprintf("text%d", len(v))
	case []any:
		var forms []string
		for _, x := range v {
			if f := shapeOf(x, deep+1); !slices.Contains(forms, f) {
				if forms = append(forms, f); len(forms) == 8 {
					break
				}
			}
		}
		return fmt.Sprintf("%d[%s]", len(v), strings.Join(forms, " "))
	case map[string]any:
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		var out []string
		for i, k := range keys {
			if i == 16 {
				out = append(out, "...")
				break
			}
			name := k
			if !plainKey(k) {
				name = fmt.Sprintf("key%d", len(k))
			}
			out = append(out, name+":"+shapeOf(v[k], deep+1))
		}
		return "{" + strings.Join(out, " ") + "}"
	}
	return "?"
}

// keyWords are the words a field's name may be made of to be logged: ordinary terms of a calendar and of
// Tessera's messages. A calendar or a person can name a field too ({"anna": [...]}), and no form of a
// name tells it from a field's, so a name with any other word in it is only counted.
var keyWords = func() map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(`
		cal calendar calendars ev evs event events item items list entry entries row rows next now
		st start starts begin from en end ends until till to time times at date dates day days dt ts
		utc tz zone offset min mins minute minutes sec secs hour hours dur duration len length
		all ad allday whole multi recurring status state busy free tentative soon
		title titles ti name names summary sum sub sm text label msg message desc description note notes
		place places loc location where
		color colors colour colours col clr rgb hex bg icon icons pic
		id ids uid idx index src source num no nr count cnt total more rest left over omitted hidden
		week month year view mode show size max limit budget ver version is has of`) {
		m[w] = true
	}
	return m
}()

// plainKey is whether a field's name may be logged: a single letter, or words of keyWords run together
// as names are (all_day, allDay), no more than 24 letters.
func plainKey(k string) bool {
	if k == "" || len(k) > 24 {
		return false
	}
	var words strings.Builder
	for i, r := range k {
		switch {
		case r >= 'a' && r <= 'z':
			words.WriteRune(r)
		case r >= 'A' && r <= 'Z' && i > 0:
			words.WriteRune(' ')
			words.WriteRune(r + 'a' - 'A')
		case r == '_':
			words.WriteRune(' ')
		default:
			return false
		}
	}
	if len(k) == 1 {
		return k != "_"
	}
	parts := strings.Fields(words.String())
	for _, w := range parts {
		if !keyWords[w] {
			return false
		}
	}
	return len(parts) > 0
}

// momentForm is the form of a date or a time in digits, its digits made 0.
func momentForm(s string) (string, bool) {
	if len(s) < 4 || len(s) > 35 {
		return "", false
	}
	digits, marks := 0, 0
	form := strings.Map(func(r rune) rune {
		switch {
		case r >= '0' && r <= '9':
			digits++
			return '0'
		case r == '-' || r == ':':
			marks++
			return r
		case r == 'T' || r == 'Z' || r == '+' || r == '.' || r == ' ':
			return r
		}
		digits = -1000
		return r
	}, s)
	return form, digits >= 3 && marks > 0
}
