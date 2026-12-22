//go:build !dot

package dashboard

import (
	"encoding/json"
	"slices"
	"testing"
	"time"
)

// A time condition holds as the frontend's checkTimeInRange has it: after and before inclusive, a
// range running past midnight when before is the earlier, and only on its weekdays when it has any. One
// the frontend refuses is never met.
func TestATimeConditionHoldsInItsHours(t *testing.T) {
	at := func(day time.Weekday, hh, mm int) time.Time {
		// 2026-12-20 is a Sunday.
		return time.Date(2026, 12, 20+int(day), hh, mm, 0, 0, time.Local)
	}
	cases := []struct {
		cond string
		now  time.Time
		want bool
	}{
		{`{"condition": "time", "after": "18:00", "before": "21:30"}`, at(time.Monday, 19, 0), true},
		{`{"condition": "time", "after": "18:00", "before": "21:30"}`, at(time.Monday, 21, 30), true},
		{`{"condition": "time", "after": "18:00", "before": "21:30"}`, at(time.Monday, 21, 31), false},
		{`{"condition": "time", "after": "22:00", "before": "06:00"}`, at(time.Monday, 23, 0), true},
		{`{"condition": "time", "after": "22:00", "before": "06:00"}`, at(time.Monday, 5, 59), true},
		{`{"condition": "time", "after": "22:00", "before": "06:00"}`, at(time.Monday, 12, 0), false},
		{`{"condition": "time", "after": "20:00"}`, at(time.Monday, 19, 59), false},
		{`{"condition": "time", "before": "08:00:30"}`, at(time.Monday, 8, 0), true},
		{`{"condition": "time", "weekdays": ["sat", "sun"]}`, at(time.Sunday, 9, 0), true},
		{`{"condition": "time", "weekdays": ["sat", "sun"], "after": "08:00"}`, at(time.Monday, 9, 0), false},
		{`{"condition": "time", "after": "8:00 PM"}`, at(time.Monday, 21, 0), false},
		{`{"condition": "time", "after": "25:00"}`, at(time.Monday, 21, 0), false},
		{`{"condition": "time", "after": "10:00", "before": "10:00"}`, at(time.Monday, 10, 0), false},
		{`{"condition": "time", "weekdays": ["someday"]}`, at(time.Monday, 10, 0), false},
	}
	for _, tc := range cases {
		var m any
		if err := json.Unmarshal([]byte(tc.cond), &m); err != nil {
			t.Fatal(err)
		}
		c := &compiler{seen: map[string]bool{}, need: needs{graphs: map[string]int{}}}
		conds := c.conditions([]any{m}, "")
		if got := all(conds, look{now: tc.now}); got != tc.want {
			t.Errorf("%s at %s: %v, want %v", tc.cond, tc.now.Format("Mon 15:04"), got, tc.want)
		}
		if !c.need.clock {
			t.Errorf("%s: the page is not looked at again as time passes", tc.cond)
		}
	}
}

// A time given to the second is looked at then, not at the next minute: a card shown from 10:00:10 to
// 10:00:20 is drawn at both ends.
func TestATimeWithSecondsIsLookedAtThen(t *testing.T) {
	var m any
	if err := json.Unmarshal([]byte(`{"condition": "or", "conditions": [
		{"condition": "time", "after": "10:00:10", "before": "10:00:20"},
		{"condition": "time", "after": "18:00"}, {"condition": "time", "after": "bad:10"}]}`), &m); err != nil {
		t.Fatal(err)
	}
	c := &compiler{seen: map[string]bool{}, need: needs{graphs: map[string]int{}}}
	conds := c.conditions([]any{m}, "")
	now := time.Date(2026, 12, 21, 9, 59, 30, 0, time.Local)
	var shown []string
	for range 5 {
		now = now.Add(untilTurn(now, c.need.turns))
		s := now.Format("15:04:05")
		if all(conds, look{now: now}) {
			s += " shown"
		}
		shown = append(shown, s)
	}
	want := []string{"10:00:00", "10:00:10 shown", "10:00:21", "10:01:00", "10:02:00"}
	if !slices.Equal(shown, want) {
		t.Errorf("looked at %q, want %q", shown, want)
	}
}

// In the hour a clock set back repeats, the time comes twice, and is looked at both times.
func TestATimeWithSecondsInARepeatedHour(t *testing.T) {
	loc, err := time.LoadLocation("America/Denver")
	if err != nil {
		t.Skip(err)
	}
	first := time.Date(2026, 11, 1, 1, 30, 0, 0, loc)
	for _, now := range []time.Time{first, first.Add(time.Hour)} {
		if got := untilTurn(now, []int{1*3600 + 30*60 + 10}); got != 10*time.Second {
			t.Errorf("from %v: %v, want 10s", now, got)
		}
	}
}
