package yzrs

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"
)

// Phase 2B: the PC bridge pushes timeline_post, timeline_sync and route_notice
// on the existing /ptt link. None of them may end the connection, an invalid
// one is dropped, and a full timeline_sync (128KiB) passes the read limit.
func TestBridgePushOverPTT(t *testing.T) {
	var mu sync.Mutex
	var got [][]Post
	var syncs int
	var routes []string
	p := &PTT{Token: strings.Repeat("a", 32), AllowedIP: "127.0.0.1",
		OnTimeline: func(posts []Post, sync bool) {
			mu.Lock()
			defer mu.Unlock()
			got = append(got, posts)
			if sync {
				syncs++
			}
		},
		OnRoute: func(dest, text string) { mu.Lock(); routes = append(routes, dest+"|"+text); mu.Unlock() },
	}
	c, srv := dialPTT(t, p)
	defer srv.Close()
	defer c.Close()
	readOp(t, c, "ready")
	send := func(v any) {
		t.Helper()
		raw, _ := json.Marshal(v)
		if err := c.WriteMessage(1, raw); err != nil {
			t.Fatal(err)
		}
	}
	one := post(1, time.Minute, "muse", "chat", "こんにちは")
	send(map[string]any{"op": "timeline_post", "post": one})
	// A full sync: newest first, as close to 128KiB as the bridge packs it.
	var big []Post
	size := 2
	for i := 0; ; i++ {
		p := post(10+i, time.Duration(i)*time.Minute, "muse", "chat", strings.Repeat("長", 1500))
		raw, _ := json.Marshal(p)
		if size+len(raw)+1 > MaxTimelineBytes {
			break
		}
		size += len(raw) + 1
		big = append(big, p)
	}
	send(map[string]any{"op": "timeline_sync", "posts": big})
	send(map[string]any{"op": "route_notice", "dest": "muse", "text": "ミューズへの発話"})
	send(map[string]any{"op": "route_notice", "dest": "paste", "text": "画面に出してはいけない"})
	send(map[string]any{"op": "route_notice", "dest": "elsewhere", "text": "x"})
	send(map[string]any{"op": "timeline_post"}) // no post: dropped, link stays
	// The link is still up: ping still gets pong.
	send(map[string]any{"op": "ping"})
	readOp(t, c, "pong")
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 2 || len(got[0]) != 1 || got[0][0].ID != one.ID || len(got[1]) != len(big) || syncs != 1 {
		t.Fatalf("posts delivered: %d batches, sync=%d", len(got), syncs)
	}
	if len(routes) != 2 || routes[0] != "muse|ミューズへの発話" || routes[1] != "paste|" {
		t.Fatalf("routes: %q", routes)
	}
}

func TestBridgePushOversizedPostIsDroppedNotFatal(t *testing.T) {
	calls := 0
	p := &PTT{Token: strings.Repeat("a", 32), AllowedIP: "127.0.0.1",
		OnTimeline: func([]Post, bool) { calls++ }}
	c, srv := dialPTT(t, p)
	defer srv.Close()
	defer c.Close()
	readOp(t, c, "ready")
	raw, _ := json.Marshal(map[string]any{"op": "timeline_post", "post": post(1, 0, "muse", "chat", strings.Repeat("あ", 7000))})
	if len(raw) <= maxCommand {
		t.Fatal("fixture is not oversized")
	}
	c.WriteMessage(1, raw)
	c.WriteMessage(1, []byte(`{"op":"ping"}`))
	readOp(t, c, "pong")
	if calls != 0 {
		t.Fatal("an oversized timeline_post was delivered")
	}
}

func TestRouteNoticeShownBriefly(t *testing.T) {
	now := fixtureTime
	for _, tc := range []struct {
		n    RouteNotice
		at   time.Time
		want string
		ok   bool
	}{
		{RouteNotice{Dest: "muse", At: now}, now.Add(10 * time.Second), "Muse へ送りました", true},
		{RouteNotice{Dest: "memo", At: now}, now.Add(14 * time.Second), "メモに記録しました", true},
		{RouteNotice{Dest: "cc", At: now}, now.Add(16 * time.Second), "", false},
		{RouteNotice{Dest: "paste", At: now}, now, "paste しました", true},
		{RouteNotice{}, now, "", false},
	} {
		if got, ok := routeLabel(tc.n, tc.at); got != tc.want || ok != tc.ok {
			t.Fatalf("%+v: %q %v", tc.n, got, ok)
		}
	}
}
