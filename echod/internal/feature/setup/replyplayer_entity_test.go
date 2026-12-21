package setup

import (
	"path/filepath"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// "Replies play on" in Home Assistant is the page's setting (D1118): a player id is kept, empty is this
// device again, a value the page would refuse changes nothing and the entity shows what is kept, and a
// save from the page shows in the entity.
func TestReplyPlayerEntity(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "config.json"))
	f := &Feature{}
	f.buildReplyPlayer()
	t.Cleanup(func() { replyPlayerEntity = nil })

	f.replyPlayer.OnCommand(" Media_Player.Living_Room_Amp ")
	if got := config.Get().Brain.ReplyPlayer; got != "media_player.living_room_amp" {
		t.Fatalf("kept %q", got)
	}
	if got := f.replyPlayer.Get(); got != "media_player.living_room_amp" {
		t.Fatalf("entity shows %q", got)
	}

	for _, bad := range []string{"light.kitchen", "media_player.", "media_player.living room"} {
		f.replyPlayer.OnCommand(bad)
		if got := config.Get().Brain.ReplyPlayer; got != "media_player.living_room_amp" {
			t.Fatalf("%q changed the setting to %q", bad, got)
		}
		if got := f.replyPlayer.Get(); got != "media_player.living_room_amp" {
			t.Fatalf("%q: entity shows %q, not what is kept", bad, got)
		}
	}

	f.replyPlayer.OnCommand("")
	if got := config.Get().Brain.ReplyPlayer; got != "" || f.replyPlayer.Get() != "" {
		t.Fatalf("empty should be this device again, kept %q", got)
	}

	if problem := saveReplyPlayer("media_player.kitchen"); problem != "" {
		t.Fatal(problem)
	}
	if got := f.replyPlayer.Get(); got != "media_player.kitchen" {
		t.Fatalf("a save from the page did not reach the entity: %q", got)
	}
}
