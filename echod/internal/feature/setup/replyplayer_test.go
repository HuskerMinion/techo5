package setup

import (
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// countReconnects stands in for the device's reconnect for the length of a test, and counts them.
func countReconnects(t *testing.T) *atomic.Int32 {
	t.Helper()
	var n atomic.Int32
	was := whenIdle
	whenIdle = &idleReconnect{busy: func() bool { return false }, emit: func() { n.Add(1) }, look: time.Millisecond}
	t.Cleanup(func() { whenIdle = was })
	return &n
}

// The page keeps a media player, clears it when emptied, and refuses anything else.
func TestSavingWhereRepliesPlay(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	countReconnects(t)
	if saveReplyPlayer("media_player.kitchen_dot") != "" || config.Get().Brain.ReplyPlayer != "media_player.kitchen_dot" {
		t.Fatal("a media player was not kept")
	}
	if saveReplyPlayer("light.kitchen") == "" || config.Get().Brain.ReplyPlayer != "media_player.kitchen_dot" {
		t.Fatal("a light replaced the player")
	}
	if saveReplyPlayer("  ") != "" || config.Get().Brain.ReplyPlayer != "" {
		t.Fatal("an empty box did not go back to this device")
	}
}

// Where replies play changes nothing Home Assistant reads as it connects while replies come by url
// (#858), so no save asks for a reconnect. The one case that does, a device asking for the stream after
// a url it could not fetch, is voice's (TestWantedFollowsThePlayerOnlyAfterAFailedUrl).
func TestWhereRepliesPlayReconnectsOnlyWhenItMatters(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	reconnects := countReconnects(t)
	asked := func() bool {
		whenIdle.mu.Lock()
		defer whenIdle.mu.Unlock()
		return whenIdle.pending
	}
	for _, player := range []string{"media_player.kitchen", "media_player.office", "light.kitchen", "", " "} {
		saveReplyPlayer(player)
		if asked() {
			t.Fatalf("after %q: a reconnect was asked for", player)
		}
	}
	time.Sleep(20 * time.Millisecond)
	if n := reconnects.Load(); n != 0 {
		t.Fatalf("%d reconnects, want none", n)
	}
}
