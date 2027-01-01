package media

import "testing"

// An announcement from Home Assistant's speech address plays as speech does, with Louder speech (#1481); a
// chime, and anything behind Home Assistant's converter, plays as it comes.
func TestAnAnnouncementOfSpeechPlaysAsSpeech(t *testing.T) {
	for url, speech := range map[string]bool{
		"http://192.0.2.5:8123/api/tts_proxy/abc123.wav":            true,
		"https://ha.invalid/api/tts_proxy/abc123.mp3?x=1":           true,
		"http://192.0.2.5:8123/api/tts_proxy/abc123.flac":           false,
		"http://192.0.2.5:8123/api/esphome/ffmpeg_proxy/d/abc.wav":  false,
		"http://192.0.2.5:8123/media/local/doorbell.mp3":            false,
		"http://192.0.2.5:8123/local/api/tts_proxy/doorbell.mp3":    false,
		"http://192.0.2.5/doorbell.wav?from=/api/tts_proxy/abc.wav": false,
		"": false,
	} {
		s := asAnnounced(url)
		if s.Gain != speech || s.Louder != speech {
			t.Errorf("%q: gain %v, louder %v, want %v", url, s.Gain, s.Louder, speech)
		}
		if s.Buffer != AnnounceBuffer {
			t.Errorf("%q: the cushion is %v", url, s.Buffer)
		}
	}
}
