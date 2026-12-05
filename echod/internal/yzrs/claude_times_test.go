package yzrs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"
)

func claudeFixture(captured time.Time, five float64) *Claude {
	seven := 59.0
	return &Claude{Source: "claude-statusline", Captured: captured,
		FiveHour: &Window{Remaining: &five, Reset: captured.Add(3 * time.Hour)},
		SevenDay: &Window{Remaining: &seven, Reset: captured.Add(72 * time.Hour)}}
}

func timesFixture(issue int) *Times {
	return &Times{Source: "yzrs-times", IssueNo: issue, Edition: "morning", Date: "2026-10-08",
		Fetched: fixtureTime, Title: "JSがこんなに減る！ HTML・CSS最新技術2026", Outlet: "はてなブックマーク テクノロジー"}
}

func TestClaudeTimesValidation(t *testing.T) {
	if !validClaude(claudeFixture(fixtureTime, 77), fixtureTime) || !validTimes(timesFixture(213), fixtureTime) {
		t.Fatal("valid fixtures rejected")
	}
	over := 101.0
	for name, c := range map[string]*Claude{
		"source": {Source: "token-monitor", Captured: fixtureTime, FiveHour: claudeFixture(fixtureTime, 1).FiveHour},
		"empty":  {Source: "claude-statusline", Captured: fixtureTime},
		"future": claudeFixture(fixtureTime.Add(time.Hour), 1),
		"range":  {Source: "claude-statusline", Captured: fixtureTime, FiveHour: &Window{Remaining: &over, Reset: fixtureTime}},
	} {
		if validClaude(c, fixtureTime) {
			t.Fatalf("invalid claude accepted: %s", name)
		}
	}
	for name, mutate := range map[string]func(*Times){
		"edition": func(x *Times) { x.Edition = "evening" },
		"issue":   func(x *Times) { x.IssueNo = 0 },
		"title":   func(x *Times) { x.Title = "" },
		"long":    func(x *Times) { x.Title = string(bytes.Repeat([]byte("あ"), 81)) },
		"date":    func(x *Times) { x.Date = "10/08" },
	} {
		x := timesFixture(1)
		mutate(x)
		if validTimes(x, fixtureTime) {
			t.Fatalf("invalid times accepted: %s", name)
		}
	}
	// The AI tab is LIVE only while the status line capture is recent.
	if !claudeLive(claudeFixture(fixtureTime, 77), fixtureTime.Add(15*time.Minute)) ||
		claudeLive(claudeFixture(fixtureTime, 77), fixtureTime.Add(16*time.Minute)) || claudeLive(nil, fixtureTime) {
		t.Fatal("claude LIVE window wrong")
	}
	// A passed reset means the window value is unknown, not still 77%.
	c := claudeFixture(fixtureTime, 77)
	if windowLeft(c.FiveHour, fixtureTime) == nil || windowLeft(c.FiveHour, fixtureTime.Add(3*time.Hour)) != nil {
		t.Fatal("window reset not honored")
	}
}

func TestClaudeTimesMonotonicAndWorkerCarryOver(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(fixture(t)) }))
	defer srv.Close()
	s, _ := NewStore("https://worker.invalid/dashboard", "test", filepath.Join(t.TempDir(), "cache.json"))
	s.URL, s.Client = srv.URL, srv.Client()
	if err := s.Fetch(context.Background(), fixtureTime); err != nil {
		t.Fatal(err)
	}
	now := fixtureTime.Add(time.Minute)
	if _, _, err := s.applyMetrics(Metrics{Claude: claudeFixture(fixtureTime, 77), Times: timesFixture(213)}, now, now); err != nil {
		t.Fatal(err)
	}
	// Older observations and lower issue numbers never replace newer values.
	s.applyMetrics(Metrics{Claude: claudeFixture(fixtureTime.Add(-time.Hour), 10), Times: timesFixture(212)}, now, now)
	v := s.View(now).Snapshot
	if *v.Claude.FiveHour.Remaining != 77 || v.Times.IssueNo != 213 {
		t.Fatal("regressed PC-only lane")
	}
	// A later Worker GET keeps both lanes, and the cache restores them.
	if err := s.Fetch(context.Background(), now); err != nil {
		t.Fatal(err)
	}
	restored, _ := NewStore("https://worker.invalid/dashboard", "test", s.Cache)
	restored.Restore(now)
	for _, snap := range []*Snapshot{s.View(now).Snapshot, restored.View(now).Snapshot} {
		if snap.Claude == nil || snap.Times == nil || snap.Times.Title != timesFixture(1).Title {
			t.Fatal("PC-only lane lost")
		}
	}
	raw, _ := json.Marshal(Metrics{Claude: claudeFixture(fixtureTime, 77)})
	var c incomingCommand
	if json.Unmarshal(append([]byte(`{"op":"dashboard_result","id":"x",`), raw[1:]...), &c) != nil || c.Claude == nil {
		t.Fatal("dashboard_result does not decode claude lane")
	}
}

func TestClaudeTimesHUD(t *testing.T) {
	r, err := NewRenderer()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	// Phase 1 removed the left Claude/Times rail and phase 2 the AI tab. The
	// lanes are still received and stored, but no tab draws Claude or Times.
	s, _ := Parse(fixture(t), fixtureTime)
	frame := Frame{Now: fixtureTime, Data: View{Snapshot: s, Status: "LIVE"}}
	for mode := range Modes {
		frame.Mode = mode
		s.Claude, s.Times = nil, nil
		before := image.NewRGBA(image.Rect(0, 0, 960, 480))
		r.Draw(before, frame)
		s.Claude, s.Times = claudeFixture(fixtureTime, 77), timesFixture(213)
		after := image.NewRGBA(before.Bounds())
		r.Draw(after, frame)
		if !bytes.Equal(before.Pix, after.Pix) {
			t.Fatalf("Claude or Times still drawn on mode %d", mode)
		}
	}
}

// Phase 3A: no lane the PC sends is displayed any more, so the PC result only says
// whether the PC answered. Fake lanes (missing, invalid, valid) are still applied
// and cached, and never change the result. No goroutine, no waiting.
func TestRefreshResultIgnoresUndisplayedLanes(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(fixture(t)) }))
	defer srv.Close()
	bad := claudeFixture(fixtureTime, 77)
	bad.FiveHour = nil
	lanes := []Metrics{
		{},
		{Claude: claudeFixture(fixtureTime, 77)},
		{Times: timesFixture(213)},
		{Claude: bad, Times: &Times{}},
		{Claude: claudeFixture(fixtureTime, 77), Times: timesFixture(213)},
	}
	for i, m := range lanes {
		s, _ := NewStore("https://worker.invalid/dashboard", "test", filepath.Join(t.TempDir(), "cache.json"))
		s.URL, s.Client = srv.URL, srv.Client()
		if err := s.Fetch(context.Background(), fixtureTime); err != nil {
			t.Fatal(err)
		}
		now := fixtureTime.Add(time.Minute)
		_, _, cacheErr := s.applyMetrics(m, now, now)
		if got := refreshResult(nil, nil, cacheErr); got != "更新済" {
			t.Fatalf("lanes %d: %q, want 更新済", i, got)
		}
		if got := refreshResult(nil, errors.New("PC unavailable"), cacheErr); got != "PC未更新 / LKG" {
			t.Fatalf("lanes %d without PC: %q", i, got)
		}
	}
	// Worst first: a save failure, then the Vault, then the PC.
	e := errors.New("x")
	for _, tc := range []struct {
		cloud, pc, cache error
		want             string
	}{
		{e, e, e, "保存失敗 / LKG"},
		{e, e, nil, "VAULT未更新 / LKG"},
		{nil, e, nil, "PC未更新 / LKG"},
		{nil, nil, nil, "更新済"},
	} {
		if got := refreshResult(tc.cloud, tc.pc, tc.cache); got != tc.want {
			t.Fatalf("%v %v %v: %q, want %q", tc.cloud, tc.pc, tc.cache, got, tc.want)
		}
	}
}
