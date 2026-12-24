package addonhost

import (
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// voiceChanged passes the device's voice on to the add-ons granted voice.events: the state the screen's
// cue is drawn from (voice.Changed), so an add-on hears listening, thinking, replying and idle exactly
// as the screen shows them, plus replying again with Audio set once the reply's sound reaches the
// speaker. It runs on the conversation's goroutine and only queues (serve.Voice).
//
// The words go with it, for the add-ons granted voice.transcripts, only while the device sends Home
// Assistant the words of a turn too: with Send voice text off, they reach no add-on either. Never audio.
func (h *Host) voiceChanged(st voice.State) {
	ev := addonapi.VoiceEvent{State: st.Phase, Audio: st.Audio}
	if wordsSent() {
		ev.Heard, ev.Reply = st.Heard, st.Reply
	}
	h.srv.Voice(ev)
	h.answers.voiceChanged(st)
}

// wordsSent is whether the device gives the words of a turn to Home Assistant (Send voice text), and so
// to an add-on granted transcripts; a variable for tests.
var wordsSent = func() bool { return !config.Get().Security.WordsKept }

// Transcribing is whether the add-on gets the words said to this device now: it was granted
// voice.transcripts and is connected. Its card on the setup page says so while it does.
func (h *Host) Transcribing(id string) bool { return h.srv.Transcribing(id) }

// WordsSent is whether an add-on granted transcripts is given any words now, for its card: with Send
// voice text off it is given none.
func (h *Host) WordsSent() bool { return wordsSent() }
