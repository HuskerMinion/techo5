package yzrs

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Phase 2 (2026-12) timeline: the right rail on CLOCK and the full-screen MUSE
// tab. One post is the same shape as one line of the PC bridge's JSONL
// (timeline-YYYY-MM.jsonl); the schema is shared with other readers and fixed.
type Post struct {
	ID   string    `json:"id"`
	TS   time.Time `json:"ts"`
	From string    `json:"from"`
	Kind string    `json:"kind"`
	Text string    `json:"text"`
}

const (
	MaxPosts         = 50         // posts kept for display on the device
	MaxPostText      = 2000       // characters per post
	MaxTimelineBytes = 128 * 1024 // whole cache, and later one timeline_sync
)

var ulidPattern = regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{26}$`)

// postReject names why a post is not shown. It never contains the post text.
func postReject(p Post, now time.Time) string {
	switch {
	case !ulidPattern.MatchString(p.ID):
		return "id"
	case p.TS.IsZero() || p.TS.After(now.Add(5*time.Minute)):
		return "ts"
	case !validFromKind(p.From, p.Kind):
		return "from/kind"
	case p.Text == "" || !utf8.ValidString(p.Text) || utf8.RuneCountInString(p.Text) > MaxPostText:
		return "text"
	}
	return ""
}

func validFromKind(from, kind string) bool {
	switch from {
	case "user":
		return kind == "chat" || kind == "memo"
	case "muse":
		return kind == "chat" || kind == "event" || kind == "reminder"
	case "system":
		return kind == "event"
	}
	return false
}

// normalizeTimeline drops invalid and duplicate posts, puts the newest first
// and keeps at most MaxPosts posts and MaxTimelineBytes of JSON. Rejected
// posts are logged by id and reason only.
func normalizeTimeline(posts []Post, now time.Time) []Post {
	seen := map[string]bool{}
	valid := make([]Post, 0, len(posts))
	for _, p := range posts {
		if reason := postReject(p, now); reason != "" {
			slog.Warn("yzrs timeline post rejected", "id", safeID(p.ID), "reason", reason)
			continue
		}
		if seen[p.ID] {
			continue
		}
		seen[p.ID] = true
		valid = append(valid, p)
	}
	sort.SliceStable(valid, func(i, j int) bool {
		if !valid[i].TS.Equal(valid[j].TS) {
			return valid[i].TS.After(valid[j].TS)
		}
		return valid[i].ID > valid[j].ID
	})
	size := 2 // the enclosing [ ]
	for i, p := range valid {
		raw, _ := json.Marshal(p)
		size += len(raw) + 1
		if i >= MaxPosts || size > MaxTimelineBytes {
			return valid[:i]
		}
	}
	return valid
}

func safeID(id string) string {
	if ulidPattern.MatchString(id) {
		return id
	}
	return "invalid"
}

// Timeline is the device's display cache of the newest posts. It is saved the
// same way as the dashboard LKG (temp file, sync, rename); on a failed save the
// previous posts stay and nothing is invented.
type Timeline struct {
	Cache string
	mu    sync.RWMutex
	posts []Post
}

func NewTimeline(cache string) *Timeline { return &Timeline{Cache: cache} }

func (t *Timeline) Restore(now time.Time) {
	f, e := os.Open(t.Cache)
	if e != nil {
		return
	}
	defer f.Close()
	raw, e := io.ReadAll(io.LimitReader(f, MaxTimelineBytes+1))
	if e != nil || len(raw) > MaxTimelineBytes {
		return
	}
	var posts []Post
	if json.Unmarshal(raw, &posts) != nil {
		return
	}
	posts = normalizeTimeline(posts, now)
	t.mu.Lock()
	t.posts = posts
	t.mu.Unlock()
}

// Add merges posts by id. A post already held is not replaced.
func (t *Timeline) Add(now time.Time, posts ...Post) error {
	t.mu.RLock()
	merged := append(append([]Post(nil), t.posts...), posts...)
	t.mu.RUnlock()
	merged = normalizeTimeline(merged, now)
	if err := saveJSON(t.Cache, merged); err != nil {
		return err
	}
	t.mu.Lock()
	t.posts = merged
	t.mu.Unlock()
	return nil
}

func (t *Timeline) Posts() []Post {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return append([]Post(nil), t.posts...)
}

// relativeTime is how long ago a post was written, as shown on the card.
func relativeTime(ts, now time.Time) string {
	d := now.Sub(ts)
	switch {
	case d < time.Minute:
		return "たった今"
	case d < time.Hour:
		return fmt.Sprintf("%d分前", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d時間前", int(d.Hours()))
	}
	local, today := ts.In(JST), now.In(JST)
	y1, m1, d1 := local.Date()
	yesterday := time.Date(today.Year(), today.Month(), today.Day()-1, 0, 0, 0, 0, JST)
	if y, m, dd := yesterday.Date(); y == y1 && m == m1 && dd == d1 {
		return "昨日"
	}
	return fmt.Sprintf("%d/%d", int(m1), d1)
}

var (
	mdImage    = regexp.MustCompile(`!\[([^\]]*)\]\([^)]*\)`)
	mdLink     = regexp.MustCompile(`\[([^\]]+)\]\([^)]*\)`)
	mdStrong   = regexp.MustCompile(`(\*\*|__|~~)(.+?)(\*\*|__|~~)`)
	mdEmph     = regexp.MustCompile(`\*([^*\n]+)\*`)
	mdCode     = regexp.MustCompile("`([^`\n]*)`")
	mdHeading  = regexp.MustCompile(`^#{1,6}\s+`)
	mdQuote    = regexp.MustCompile(`^>\s?`)
	mdBullet   = regexp.MustCompile(`^[-*+]\s+`)
	mdTableSep = regexp.MustCompile(`^\|?\s*:?-{3,}:?\s*(\|\s*:?-{3,}:?\s*)*\|?$`)
	mdRule     = regexp.MustCompile(`^(\*\s*){3,}$|^(-\s*){3,}$|^(_\s*){3,}$`)
)

// plainText removes Markdown marks so a post reads as plain words: headings,
// quotes, bullets, emphasis, code marks, links and images (their text is kept).
func plainText(s string) string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
	var out []string
	for _, ln := range strings.Split(s, "\n") {
		ln = strings.TrimSpace(ln)
		if strings.HasPrefix(ln, "```") || mdTableSep.MatchString(ln) && strings.Contains(ln, "-") || mdRule.MatchString(ln) {
			continue
		}
		ln = mdHeading.ReplaceAllString(ln, "")
		ln = mdQuote.ReplaceAllString(ln, "")
		ln = mdBullet.ReplaceAllString(ln, "・")
		if strings.HasPrefix(ln, "|") && strings.HasSuffix(ln, "|") && len(ln) > 1 {
			ln = strings.TrimSpace(strings.ReplaceAll(strings.Trim(ln, "|"), "|", " / "))
		}
		ln = mdImage.ReplaceAllString(ln, "$1")
		ln = mdLink.ReplaceAllString(ln, "$1")
		ln = mdStrong.ReplaceAllString(ln, "$2")
		ln = mdEmph.ReplaceAllString(ln, "$1")
		ln = mdCode.ReplaceAllString(ln, "$1")
		if ln == "" && (len(out) == 0 || out[len(out)-1] == "") {
			continue
		}
		out = append(out, ln)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

// replaceMissing swaps characters the Japanese face lacks (emoji and the
// like) for 〓 and reports how many it replaced. An emoji built from several
// code points (joiners, variation selectors, skin tones) counts as one.
func replaceMissing(s string, has func(rune) bool) (string, int) {
	var b strings.Builder
	count := 0
	joined := false
	for _, ch := range s {
		switch {
		case ch == '‍':
			joined = true
			continue
		case ch >= '︀' && ch <= '️', ch >= 0x1f3fb && ch <= 0x1f3ff:
			continue
		case joined:
			joined = false
			continue
		case ch == '\n' || ch == '\t' || has(ch):
			b.WriteRune(ch)
		default:
			b.WriteRune('〓')
			count++
		}
	}
	return b.String(), count
}

// SampleTimeline is the dummy data for phase 2A. The device shows it only while
// it has no received posts; it is never saved. Reception arrives in phase 2B.
func SampleTimeline(now time.Time) []Post {
	at := func(ago time.Duration, n uint64) (string, time.Time) {
		ts := now.Add(-ago).Truncate(time.Second)
		return ULID(ts, n), ts
	}
	var posts []Post
	add := func(ago time.Duration, from, kind, text string) {
		id, ts := at(ago, uint64(len(posts)+1))
		posts = append(posts, Post{ID: id, TS: ts, From: from, Kind: kind, Text: text})
	}
	add(20*time.Second, "system", "event", "表示確認用のサンプル投稿です（フェーズ2A）。本物の投稿は2Bで届きます。")
	add(4*time.Minute, "muse", "chat", "おかえりなさい。今日の **予定** は2件です。\n・14:00 打ち合わせ\n・18:30 買い物")
	add(9*time.Minute, "user", "chat", "ミューズ、明日の朝に工具箱の整理をリマインドして")
	add(52*time.Minute, "muse", "reminder", "リマインド：A1 mini のノズル掃除をする時間です。")
	add(3*time.Hour, "system", "event", "A1 mini：印刷が完了しました（製図テンプレート v4、2時間14分）")
	add(5*time.Hour, "user", "memo", "メモ：棚の奥行きは 300mm で足りる 👍")
	add(26*time.Hour, "muse", "chat", "昨日の続きです。長い返事は右のレールでは3行まで、MUSE タブでは8行まで表示して、残りは省略記号で切ります。"+
		"たとえば、この文章はわざと長くしてあります。改行のない長い段落でも、画面の幅に合わせて折り返されることを確かめるためのものです。"+
		"ここから先は右レールでは見えません。MUSE タブで全体を読めるかどうかを確かめてください。最後の一文です。")
	add(50*time.Hour, "system", "event", "cc：棚の寸法の監査が終わりました")
	return posts
}

const crockford = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// ULID encodes a millisecond time and an 80-bit tail in Crockford base32. The
// device only checks the form; the PC bridge assigns real ids.
func ULID(ts time.Time, tail uint64) string {
	ms := uint64(ts.UnixMilli())
	var out [26]byte
	for i := 9; i >= 0; i-- {
		out[i] = crockford[ms&31]
		ms >>= 5
	}
	for i := 25; i >= 10; i-- {
		out[i] = crockford[tail&31]
		tail >>= 5
	}
	return string(out[:])
}
