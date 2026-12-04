package setup

import (
	"fmt"
	"html"
	"log/slog"
	"net/http"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// replyPlayerSection is where the assistant's spoken replies play: this device, or another Home
// Assistant media player.
func replyPlayerSection(w http.ResponseWriter, token string) {
	sectionOpen(w, "replyplayer", tr("web_replyplayer_title"), replyPlayerSummary(config.Get().Brain.ReplyPlayer)...)
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "replyplayer")
	fmt.Fprintf(w, `<label for="player">%s</label>
	 <input id="player" name="player" value="%s" maxlength="100" placeholder="media_player.kitchen_dot" autocomplete="off">
	 <p class="note">%s</p>
	 <p class="note">%s</p>
	 <p class="note">%s</p>
	 <p><button type="submit">%s</button></p></form>`, tr("web_replyplayer_media_player"), html.EscapeString(config.Get().Brain.ReplyPlayer),
		tr("web_replyplayer_note"), tr("web_replyplayer_only_ha"), tr("web_replyplayer_listens_again"), tr("web_save"))
	sectionClose(w)
}

// replyPlayerSummary is the line on the shut card: this device, or the player the replies go to.
func replyPlayerSummary(player string) []string {
	if player == "" {
		return []string{tr("web_replyplayer_sum_this_device")}
	}
	return []string{player}
}

// saveReplyPlayer keeps the player, or says why it is not one.
//
// Choosing a player where there was none, or clearing it, changes what the device tells Home Assistant
// it is (voice.FeaturesFor; media.FormatsFor is the same either way since #858), so that replies sent
// elsewhere are made at full quality (#715). Home Assistant reads both only as it connects, so a reconnect follows once the device is
// idle (reconnect.go). One player for another changes neither, and needs none.
func saveReplyPlayer(v string) string {
	was := config.Get().Brain.RepliesElsewhere()
	if err := config.Set().Brain().SetReplyPlayer(v); err != nil {
		return err.Error()
	}
	elsewhere := config.Get().Brain.RepliesElsewhere()
	slog.Info("setup page: where replies play was set", "elsewhere", elsewhere)
	if elsewhere != was {
		whenIdle.ask()
	}
	return ""
}
