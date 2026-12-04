package yzrs

import (
	"bytes"
	"image"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/image/font"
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

func TestWrapLinesLimits(t *testing.T) {
	r, err := NewRenderer()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	long := strings.Repeat("日本語の長い文章です。", 30)
	for _, limit := range []int{railLines, museLines} {
		lines := wrapLines(long, r.body, 268, limit)
		if len(lines) != limit || !strings.HasSuffix(lines[limit-1], "…") {
			t.Fatalf("%d-line limit: %q", limit, lines)
		}
		for _, ln := range lines {
			if font.MeasureString(r.body, ln).Ceil() > 268 {
				t.Fatalf("line too wide: %q", ln)
			}
			if strings.HasPrefix(ln, "。") {
				t.Fatalf("line starts with a closing mark: %q", ln)
			}
		}
	}
	if lines := wrapLines("一行目\n二行目", r.body, 268, 3); len(lines) != 2 || lines[1] != "二行目" {
		t.Fatalf("line break lost: %q", lines)
	}
	if lines := wrapLines("短い", r.body, 268, 3); len(lines) != 1 || strings.HasSuffix(lines[0], "…") {
		t.Fatalf("short text clipped: %q", lines)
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

func TestTimelineRailAndMuseDrawing(t *testing.T) {
	r, err := NewRenderer()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	for _, icon := range []*image.RGBA{r.museIcon, r.userIcon} {
		b := opaqueBounds(icon)
		if icon.Bounds().Dx() != iconSize || max(b.Dx(), b.Dy()) < iconSize-2 {
			t.Fatalf("icon not about %dpx: %v", iconSize, b)
		}
	}
	posts := SampleTimeline(fixtureTime)
	draw := func(f Frame) *image.RGBA {
		img := image.NewRGBA(image.Rect(0, 0, 960, 480))
		r.Draw(img, f)
		return img
	}
	base := Frame{Now: fixtureTime, Data: View{Status: "LIVE"}}
	empty := draw(base)
	base.Timeline = posts
	full := draw(base)
	// On CLOCK the posts only change the navy rail, and never in terracotta.
	for y := 0; y < 480; y++ {
		for x := 0; x < 960; x++ {
			if empty.RGBAAt(x, y) != full.RGBAAt(x, y) && x < railLeft {
				t.Fatalf("timeline drew in the clock zone at %d,%d", x, y)
			}
			if x >= railLeft && full.RGBAAt(x, y) == rust {
				t.Fatalf("terracotta on the navy rail at %d,%d", x, y)
			}
		}
	}
	scrolled := base
	scrolled.Scroll = 1
	if bytes.Equal(full.Pix, draw(scrolled).Pix) {
		t.Fatal("scrolling did not move the rail")
	}
	// MUSE: navy, the same posts full screen, and a visible PTT state.
	base.Mode = ModeMuse
	base.Voice = PTTView{Connected: true, Phase: "IDLE"}
	idle := draw(base)
	for _, phase := range []string{"LISTENING", "TRANSCRIBING"} {
		base.Voice.Phase = phase
		if bytes.Equal(idle.Pix, draw(base).Pix) {
			t.Fatalf("PTT phase %s not visible on MUSE", phase)
		}
	}
	// The dot alone shows the connection.
	base.Voice = PTTView{Connected: false, Phase: "IDLE"}
	off := draw(base)
	base.Voice.Connected = true
	on := draw(base)
	dotBox := image.Rect(connectionDot.X-8, connectionDot.Y-8, connectionDot.X+9, connectionDot.Y+9)
	header := image.Rect(130, 12, 400, 52)
	for y := 0; y < 480; y++ {
		for x := 0; x < 960; x++ {
			p := image.Pt(x, y)
			if on.RGBAAt(x, y) != off.RGBAAt(x, y) && !p.In(dotBox) && !p.In(header) {
				t.Fatalf("connection changed pixels outside the dot at %d,%d", x, y)
			}
		}
	}
}

func TestPhase2TouchTargets(t *testing.T) {
	for i := range Modes {
		b := NavBounds(i)
		if b.Max.X > railLeft || b.Min.X < hudLeft+hudWidth {
			t.Fatalf("tab %d leaves the clock zone: %v", i, b)
		}
	}
	for _, dir := range []int{-1, 1} {
		b := ScrollBounds(dir)
		if b.Min.X < railLeft || !b.Min.Add(image.Pt(2, 2)).In(image.Rect(railLeft, 0, 960, 480)) {
			t.Fatalf("scroll button outside the rail: %v", b)
		}
		if got, ok := ScrollAt(b.Min.X+5, b.Min.Y+5); !ok || got != dir {
			t.Fatal("scroll button not tappable")
		}
		if _, ok := ModeAt(b.Min.X+5, b.Min.Y+5); ok {
			t.Fatal("scroll button overlaps a tab")
		}
		if b.Overlaps(image.Rect(846, 0, 960, 60)) {
			t.Fatal("scroll button overlaps SETUP")
		}
	}
	if _, ok := ScrollAt(railArea.Min.X+50, railArea.Min.Y+50); ok {
		t.Fatal("a card is a scroll target")
	}
	// Taps that missed on the device (2026-12-03) now reach the nearest target.
	for _, tc := range []struct {
		x, y, mode int
	}{{306, 472, ModeClock}, {603, 425, ModeVoice}, {353, 400, ModeMuse}, {352, 400, ModeClock}} {
		if m, ok := ModeAt(tc.x, tc.y); !ok || m != tc.mode {
			t.Fatalf("tap %d,%d gave %d %v, want %d", tc.x, tc.y, m, ok, tc.mode)
		}
	}
	if d, ok := ScrollAt(785, 470); !ok || d != -1 {
		t.Fatal("tap beside the newer button missed")
	}
	if d, ok := ScrollAt(950, 405); !ok || d != 1 {
		t.Fatal("tap beside the older button missed")
	}
	// Touch areas never overlap each other, the timeline cards or SETUP.
	for y := 0; y < 480; y++ {
		for x := 0; x < 960; x++ {
			_, tab := ModeAt(x, y)
			_, scroll := ScrollAt(x, y)
			if tab && scroll || (tab || scroll) && (image.Pt(x, y).In(railArea) || image.Pt(x, y).In(image.Rect(846, 0, 960, 60))) {
				t.Fatalf("touch areas overlap at %d,%d", x, y)
			}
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
