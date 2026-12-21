package yzrs

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

)

func post(n int, ago time.Duration, from, kind, text string) Post {
	ts := fixtureTime.Add(-ago).Truncate(time.Second)
	return Post{ID: ULID(ts, uint64(n)), TS: ts, From: from, Kind: kind, Text: text}
}

func TestTimelineValidationOrderAndLimits(t *testing.T) {
	good := []Post{
		post(1, time.Hour, "user", "chat", "a"), post(2, time.Minute, "muse", "reminder", "b"),
		post(3, 2*time.Hour, "user", "memo", "c"), post(4, 3*time.Hour, "system", "event", "d"),
		post(5, 4*time.Hour, "muse", "event", "e"), post(6, 5*time.Hour, "muse", "chat", "f"),
	}
	bad := []Post{
		post(7, 0, "user", "event", "x"), post(8, 0, "system", "chat", "x"), post(9, 0, "muse", "memo", "x"),
		post(10, 0, "bot", "chat", "x"), post(11, 0, "user", "chat", ""),
		post(12, 0, "user", "chat", strings.Repeat("あ", MaxPostText+1)),
		post(13, -10*time.Minute, "user", "chat", "future"),
		{ID: "not-a-ulid", TS: fixtureTime, From: "user", Kind: "chat", Text: "x"},
	}
	dup := good[0]
	dup.Text = "replacement"
	got := normalizeTimeline(append(append(append([]Post{}, good...), bad...), dup), fixtureTime)
	if len(got) != len(good) {
		t.Fatalf("kept %d posts, want %d", len(got), len(good))
	}
	for i := 1; i < len(got); i++ {
		if got[i].TS.After(got[i-1].TS) {
			t.Fatal("timeline is not newest first")
		}
	}
	for _, p := range got {
		if p.Text == "replacement" {
			t.Fatal("a duplicate id replaced the post already held")
		}
	}
	if ok := postReject(post(14, 0, "user", "chat", strings.Repeat("あ", MaxPostText)), fixtureTime); ok != "" {
		t.Fatalf("2,000 characters rejected: %s", ok)
	}
	var many []Post
	for i := 0; i < 80; i++ {
		many = append(many, post(100+i, time.Duration(i)*time.Minute, "muse", "chat", "短い投稿"))
	}
	if kept := normalizeTimeline(many, fixtureTime); len(kept) != MaxPosts || kept[0].ID != many[0].ID {
		t.Fatalf("50-post cap kept %d", len(kept))
	}
	var big []Post
	for i := 0; i < 40; i++ {
		big = append(big, post(200+i, time.Duration(i)*time.Minute, "muse", "chat", strings.Repeat("長", MaxPostText)))
	}
	kept := normalizeTimeline(big, fixtureTime)
	raw := mustJSON(t, kept)
	if len(raw) > MaxTimelineBytes || len(kept) >= 40 || len(kept) == 0 || kept[0].ID != big[0].ID {
		t.Fatalf("128KiB cap: %d posts, %d bytes", len(kept), len(raw))
	}
}

func TestTimelineCacheRestoreAndFailedSave(t *testing.T) {
	cache := filepath.Join(t.TempDir(), "timeline.json")
	tl := NewTimeline(cache)
	first := []Post{post(1, time.Hour, "user", "chat", "一件目"), post(2, time.Minute, "muse", "chat", "二件目")}
	if err := tl.Add(fixtureTime, first...); err != nil {
		t.Fatal(err)
	}
	if err := tl.Add(fixtureTime, first[0]); err != nil || len(tl.Posts()) != 2 {
		t.Fatal("duplicate id added twice")
	}
	restored := NewTimeline(cache)
	restored.Restore(fixtureTime)
	if got := restored.Posts(); len(got) != 2 || got[0].Text != "二件目" {
		t.Fatalf("restore after restart: %+v", got)
	}
	// A save that cannot complete keeps the previous posts and invents nothing.
	blocked := NewTimeline(filepath.Join(t.TempDir(), "missing", "dir-as-file"))
	os.MkdirAll(blocked.Cache, 0700)
	if err := blocked.Add(fixtureTime, first[0]); err == nil || len(blocked.Posts()) != 0 {
		t.Fatal("failed save changed the shown timeline")
	}
	os.WriteFile(cache, []byte("{broken"), 0600)
	broken := NewTimeline(cache)
	broken.Restore(fixtureTime)
	if len(broken.Posts()) != 0 {
		t.Fatal("broken cache produced posts")
	}
}

func TestPlainTextAndMissingGlyphs(t *testing.T) {
	in := "# 見出し\n> 引用\n- **太字** と *斜体* と `code`\n[リンク](https://example.invalid) ![画像](x.png)\n```\nfenced\n```\n|a|b|\n|---|---|"
	want := "見出し\n引用\n・太字 と 斜体 と code\nリンク 画像\nfenced\na / b"
	if got := plainText(in); got != want {
		t.Fatalf("plainText:\n%q\nwant\n%q", got, want)
	}
	r, err := NewRenderer()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	got, n := replaceMissing("棚 👍 家族 👨‍👩‍👧 ❤️ 完了", r.HasGlyph)
	if n != 3 || strings.Count(got, "〓") != 3 || !strings.HasPrefix(got, "棚 〓") || !r.HasGlyph('〓') {
		t.Fatalf("replaced %d: %q", n, got)
	}
}

func TestRelativeTime(t *testing.T) {
	now := time.Date(2026, 12, 3, 22, 30, 0, 0, JST)
	for _, tc := range []struct {
		ts   time.Time
		want string
	}{
		{now.Add(-20 * time.Second), "たった今"},
		{now.Add(time.Minute), "たった今"},
		{now.Add(-9 * time.Minute), "9分前"},
		{now.Add(-3 * time.Hour), "3時間前"},
		{time.Date(2026, 12, 2, 8, 0, 0, 0, JST), "昨日"},
		{time.Date(2026, 11, 30, 8, 0, 0, 0, JST), "11/30"},
	} {
		if got := relativeTime(tc.ts, now); got != tc.want {
			t.Fatalf("relativeTime(%v) = %q, want %q", tc.ts, got, tc.want)
		}
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	cache := filepath.Join(t.TempDir(), "x.json")
	if err := saveJSON(cache, v); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(cache)
	return raw
}
