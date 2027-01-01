package setup

import (
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/dlna"
	"github.com/HuskerMinion/techo5/echod/internal/feature/streaming"
)

// streamingSection is the device as a speaker other apps play to, under its own name: AirPlay and
// Spotify Connect where the device has them (feature/streaming), and DLNA on every device
// (feature/dlna).
func streamingSection(w http.ResponseWriter, token string) {
	c := config.Get().Streaming
	checked := func(on bool) string {
		if on {
			return " checked"
		}
		return ""
	}
	sectionOpen(w, "streaming", tr("web_streaming_title"), streamingSummary(c, streaming.Here)...)
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "streaming")
	fmt.Fprintf(w, `<p class="note" style="margin-top:0">%s</p>`, tr("web_streaming_intro"))
	if streaming.Here {
		fmt.Fprintf(w, `
	 <p><label><input type="checkbox" name="airplay" value="yes" style="width:auto"%s> %s</label></p>
	 <p><label><input type="checkbox" name="spotify" value="yes" style="width:auto"%s> %s</label></p>`,
			checked(c.AirPlay), tr("web_streaming_airplay"), checked(c.Spotify), tr("web_streaming_spotify"))
		if at := streaming.SpotifyRefusedAt(); c.Spotify && !at.IsZero() && time.Since(at) < 24*time.Hour {
			fmt.Fprintf(w, `
	 <p class="note bad">%s</p>`, tr("web_streaming_spotify_refused"))
		}
		// Quality and Normalize do nothing without Spotify Connect: the page leaves them out while its
		// box is not ticked (.spotifyonly, tabs.go).
		fmt.Fprintf(w, `
	 <div class="spotifyonly"><p><label for="spotifybitrate">%s</label><select id="spotifybitrate" name="spotifybitrate">`, tr("web_streaming_spotify_quality"))
		for _, b := range []int{96, 160, 320} {
			sel := ""
			if b == c.SpotifyKbps() {
				sel = " selected"
			}
			fmt.Fprintf(w, `<option value="%d"%s>%s</option>`, b, sel, spotifyQuality(b))
		}
		fmt.Fprintf(w, `</select></p>
	 <p><label><input type="checkbox" name="spotifynormalize" value="yes" style="width:auto"%s> %s</label></p>
	 <p class="note">%s</p></div>`,
			checked(c.SpotifyNormalize), tr("web_streaming_spotify_normalize"), tr("web_streaming_spotify_normalize_note"))
		if streaming.Has2() {
			fmt.Fprintf(w, `
	 <p><label><input type="checkbox" name="airplay2" value="yes" style="width:auto"%s> %s</label></p>`, checked(!c.AirPlayClassic), tr("web_streaming_airplay2"))
		}
		fmt.Fprintf(w, `
	 <p><label><input type="checkbox" name="airplayvolume" value="yes" style="width:auto"%s> %s</label></p>
	 <p class="note">%s</p>`, checked(c.AirPlaySetsVolume), tr("web_streaming_airplay_volume"), tr("web_streaming_airplay_volume_note"))
	}
	fmt.Fprintf(w, `
	 <p><label><input type="checkbox" name="dlna" value="yes" style="width:auto"%s> %s</label></p>
	 <p class="note">%s`, checked(c.DLNA), tr("web_streaming_dlna"), tr("web_streaming_anyone_can_play"))
	if streaming.Here {
		fmt.Fprintf(w, ` %s`, tr("web_streaming_spotify_keeps_login"))
	}
	fmt.Fprintf(w, `</p>
	 <p class="note">%s</p>
	 <p><button type="submit">%s</button></p></form>`, tr("web_streaming_new"), tr("web_save"))
	sectionClose(w)
}

// streamingSummary is the line on the shut card: what other apps can play to this device with, or Off.
// AirPlay and Spotify Connect only where the device has them (here).
func streamingSummary(c config.Streaming, here bool) []string {
	var on []string
	if here && c.AirPlay {
		on = append(on, "AirPlay")
	}
	if here && c.Spotify {
		on = append(on, "Spotify Connect")
	}
	if c.DLNA {
		on = append(on, "DLNA")
	}
	if len(on) == 0 {
		return []string{tr("web_off")}
	}
	return []string{strings.Join(on, ", ")}
}

// spotifyQuality names a Spotify Connect quality as the Spotify app does.
func spotifyQuality(kbps int) string {
	switch kbps {
	case 96:
		return tr("web_streaming_quality_normal")
	case 320:
		return tr("web_streaming_quality_very_high")
	}
	return tr("web_streaming_quality_high")
}

func saveStreaming(r *http.Request) string {
	on := func(name string) bool { return r.PostFormValue(name) == "yes" }
	if streaming.Here {
		if on("airplay") != config.Get().Streaming.AirPlay {
			streaming.Get().SetAirPlay(on("airplay"))
		}
		if on("spotify") != config.Get().Streaming.Spotify {
			streaming.Get().SetSpotify(on("spotify"))
		}
		kbps, _ := strconv.Atoi(r.PostFormValue("spotifybitrate"))
		if !slices.Contains(config.SpotifyBitrates, kbps) {
			kbps = config.Get().Streaming.SpotifyKbps()
		}
		if s := config.Get().Streaming; kbps != s.SpotifyKbps() || on("spotifynormalize") != s.SpotifyNormalize {
			if err := streaming.Get().SetSpotifyChoices(kbps, on("spotifynormalize")); err != nil {
				slog.Error("setup page: saving Spotify Connect's choices failed", "err", err)
				return tr("web_streaming_could_not_save")
			}
		}
		if streaming.Has2() && on("airplay2") == config.Get().Streaming.AirPlayClassic {
			streaming.Get().SetAirPlay2(on("airplay2"))
		}
		if on("airplayvolume") != config.Get().Streaming.AirPlaySetsVolume {
			streaming.Get().SetAirPlaySetsVolume(on("airplayvolume"))
		}
		if config.Get().Streaming.AirPlaySetsVolume != on("airplayvolume") ||
			config.Get().Streaming.AirPlay != on("airplay") || config.Get().Streaming.Spotify != on("spotify") ||
			streaming.Has2() && config.Get().Streaming.AirPlayClassic == on("airplay2") {
			return tr("web_streaming_could_not_save")
		}
	}
	if on("dlna") != config.Get().Streaming.DLNA {
		dlna.Get().Set(on("dlna"))
	}
	if config.Get().Streaming.DLNA != on("dlna") {
		return tr("web_streaming_could_not_save")
	}
	slog.Info("setup page: streaming set", "airplay", on("airplay"), "spotify", on("spotify"), "dlna", on("dlna"))
	return ""
}
