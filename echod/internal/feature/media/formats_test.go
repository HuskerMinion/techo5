package media

import (
	"path/filepath"
	"testing"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
)

func announcement(t *testing.T, fs []esphome.MediaFormat) esphome.MediaFormat {
	t.Helper()
	for _, f := range fs {
		if f.Announcement {
			return f
		}
	}
	t.Fatal("no announcement format")
	return esphome.MediaFormat{}
}

// Announcements are asked for at the card's full rate, mono, whether replies play here or on another
// player (#715, #858): speech at the speaker's rate plays as it comes, so nothing above 8 kHz is cut
// on the way. Music is the same either way.
func TestFormatsForWhereRepliesPlay(t *testing.T) {
	for _, elsewhere := range []bool{false, true} {
		fs := FormatsFor(elsewhere)
		a := announcement(t, fs)
		if a.Format != "wav" || a.SampleRate != speaker.Rate || a.Channels != 1 || a.SampleBytes != 2 {
			t.Errorf("elsewhere %v: announcements as %+v, want %d Hz mono 16-bit WAV", elsewhere, a, speaker.Rate)
		}
		if fs[0] != Formats[0] || fs[0].Announcement || fs[0].SampleRate != speaker.Rate || fs[0].Channels != speaker.Channels {
			t.Errorf("elsewhere %v: music asked for as %+v", elsewhere, fs[0])
		}
	}
}

// The announcement rate is one the speaker plays speech at as it comes (SpeechRate), on whatever board
// this is built for: the mix runs at speaker.Rate everywhere, so a reply asked for at it is never
// converted on the device.
func TestTheAnnouncementRateIsTheSpeakersSpeechRate(t *testing.T) {
	a := announcement(t, Formats)
	if got := SpeechRate(int(a.SampleRate)); got != int(a.SampleRate) {
		t.Fatalf("announcements at %d Hz would be converted to %d", a.SampleRate, got)
	}
	if SpeechRate(speaker.VoiceRate) != speaker.VoiceRate {
		t.Fatal("a turn's 16 kHz reply is not played at the voice rate")
	}
	for _, r := range []int{22050, 24000, 44100, 32000} {
		if got := SpeechRate(r); got != speaker.Rate {
			t.Errorf("speech at %d Hz plays at %d, want the speaker's %d", r, got, speaker.Rate)
		}
	}
}

// The player describes the same formats with or without a player for replies.
func TestThePlayerDescribesItsFormats(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	p := &Player{mp: &esphome.MediaPlayer{}}
	p.describeFormats(config.Get())
	if got := announcement(t, p.mp.SupportedFormats).SampleRate; got != speaker.Rate {
		t.Fatalf("with no player the announcement rate is %d, want %d", got, speaker.Rate)
	}
	if err := config.Set().Brain().SetReplyPlayer("media_player.kitchen"); err != nil {
		t.Fatal(err)
	}
	p.describeFormats(config.Get())
	if got := announcement(t, p.mp.SupportedFormats).SampleRate; got != speaker.Rate {
		t.Fatalf("with a player the announcement rate is %d, want %d", got, speaker.Rate)
	}
}
