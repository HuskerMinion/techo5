package yzrs

import (
	"image/draw"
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

// claudeLive mirrors the AI tab's 15-minute LIVE rule. The status line only
// writes while Claude Code runs, so an older capture is shown as STALE.
func claudeLive(c *Claude, now time.Time) bool {
	return validClaude(c, now) && now.Sub(c.Captured) <= 15*time.Minute
}

// drawClaudeTab is the AI tab: the same layout the Codex tab used, for Claude Code.
func (r *Renderer) drawClaudeTab(dst draw.Image, c *Claude, now time.Time) {
	r.text(dst, contentLeft, 100, contentWidth, "AI / CLAUDE", r.normal, navy)
	if c == nil {
		r.text(dst, contentLeft, 161, contentWidth, "Claude データはまだありません。", r.normal, muted)
		r.text(dst, contentLeft, 205, contentWidth, "Claude Code を使ったあとに「更新」を押してください。", r.small, muted)
		return
	}
	status := "STALE"
	if claudeLive(c, now) {
		status = "LIVE"
	}
	r.text(dst, contentLeft, 153, contentWidth, "CLAUDE CODE  /  "+status, r.normal, ink)
	for i, w := range []struct {
		label  string
		window *Window
	}{{"5H REMAINING  ", c.FiveHour}, {"7D REMAINING  ", c.SevenDay}} {
		y := 205 + i*80
		r.text(dst, contentLeft, y, contentWidth, w.label+percent(windowLeft(w.window, now)), r.normal, ink)
		reset := "NO DATA"
		if w.window != nil {
			reset = "RESET " + w.window.Reset.In(JST).Format("01/02 15:04")
			if !now.Before(w.window.Reset) {
				reset += "  済み / 次の取得待ち"
			}
		}
		r.text(dst, contentLeft, y+30, contentWidth, reset, r.small, muted)
	}
	r.text(dst, contentLeft, 362, contentWidth, "UPDATED "+c.Captured.In(JST).Format("01/02 15:04"), r.small, muted)
}
