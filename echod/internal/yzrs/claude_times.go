package yzrs

import (
	"regexp"
	"time"
	"unicode/utf8"
)

// Claude is the Claude Code status line rate-limit snapshot written on the PC.
// It is captured whenever Claude Code runs, so it can be older than the refresh.
type Claude struct {
	Source   string    `json:"source"`
	Captured time.Time `json:"capturedAt"`
	FiveHour *Window   `json:"fiveHour,omitempty"`
	SevenDay *Window   `json:"sevenDay,omitempty"`
}

// Times is the lead article of the latest public YZRS Times issue.
type Times struct {
	Source  string    `json:"source"`
	IssueNo int       `json:"issueNo"`
	Edition string    `json:"edition"`
	Date    string    `json:"date"`
	Fetched time.Time `json:"fetchedAt"`
	Title   string    `json:"title"`
	Outlet  string    `json:"outlet"`
}

var timesDate = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

func validWindow(w *Window) bool {
	return w == nil || (w.Remaining != nil && *w.Remaining >= 0 && *w.Remaining <= 100 && !w.Reset.IsZero())
}

func validClaude(c *Claude, now time.Time) bool {
	return c != nil && c.Source == "claude-statusline" && !c.Captured.IsZero() && !c.Captured.After(now.Add(5*time.Minute)) &&
		(c.FiveHour != nil || c.SevenDay != nil) && validWindow(c.FiveHour) && validWindow(c.SevenDay)
}

func validTimes(t *Times, now time.Time) bool {
	return t != nil && t.Source == "yzrs-times" && t.IssueNo > 0 && (t.Edition == "morning" || t.Edition == "midday") &&
		timesDate.MatchString(t.Date) && !t.Fetched.IsZero() && !t.Fetched.After(now.Add(5*time.Minute)) &&
		t.Title != "" && utf8.RuneCountInString(t.Title) <= 80 && utf8.RuneCountInString(t.Outlet) <= 40
}

// windowLeft is the remaining percentage while the window is current. Claude Code
// drops a window after resets_at, so a passed reset means the value is unknown.
func windowLeft(w *Window, now time.Time) *float64 {
	if w == nil || w.Remaining == nil || !now.Before(w.Reset) {
		return nil
	}
	return w.Remaining
}

// claudeLive is the 15-minute LIVE rule the AI tab used. The status line only
// writes while Claude Code runs, so an older capture is shown as STALE.
func claudeLive(c *Claude, now time.Time) bool {
	return validClaude(c, now) && now.Sub(c.Captured) <= 15*time.Minute
}

// Phase 2 (2026-12) retired the AI tab, so Claude usage is no longer drawn. The
// claude lane is still received, validated and stored (LKG) as before.
