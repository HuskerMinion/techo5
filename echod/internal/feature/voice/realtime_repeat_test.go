package voice

import (
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/lib/realtime"
)

// An answer said before a tool call and once more after it is played and shown once (#1336); anything else
// said after the call is played whole.
func TestAnAnswerIsNotSaidAgainAfterACall(t *testing.T) {
	const sr = "Uključio sam glavno svetlo u Dnevnoj sobi."
	type step struct {
		kind, text string
	}
	say := func(s string) step { return step{realtime.Saying, s} }
	audio, call := step{kind: realtime.Audio}, step{kind: realtime.Call}
	for name, c := range map[string]struct {
		steps  []step
		pieces int // of speech played, of those sent
		text   string
	}{
		"said twice":           {[]step{audio, say(sr), call, audio, say("Uklju"), audio, say("čio sam glavno svetlo u dnevnoj sobi."), audio}, 1, sr},
		"the words come first": {[]step{say(sr), audio, call, say(sr), audio}, 1, sr},
		"in other words":       {[]step{audio, say("I stopped the music."), call, audio, say("Everything is off.")}, 2, "I stopped the music.Everything is off."},
		"inside a word":        {[]step{audio, say("I cannot tell yet."), call, audio, say("I can.")}, 2, "I cannot tell yet.I can."},
		"a part of the first":  {[]step{audio, say("Zaustavio sam sve što je sviralo."), call, audio, say("Zaustavio sam.")}, 1, "Zaustavio sam sve što je sviralo."},
		"its second sentence":  {[]step{audio, say("One moment. The light is on."), call, audio, say("The light is on.")}, 1, "One moment. The light is on."},
		"let me check":         {[]step{audio, say("Let me check."), call, audio, audio, say("It is 21 degrees."), audio}, 4, "Let me check.It is 21 degrees."},
		"it failed":            {[]step{audio, say("I turned on the lamp."), call, audio, say("I turn"), audio, say("ed nothing on: it was not found.")}, 3, "I turned on the lamp.I turned nothing on: it was not found."},
		"more than before":     {[]step{audio, say("It is on."), call, audio, say("It is on. The door is open, too.")}, 2, "It is on.It is on. The door is open, too."},
		"no words with it":     {[]step{audio, say("It is on."), call, audio, audio}, 3, "It is on."},
		"nothing said before":  {[]step{call, audio, say("It is on.")}, 1, "It is on."},
		"two calls":            {[]step{audio, say("Both are on."), call, audio, say("Both are on."), call, audio, say("Both are on.")}, 1, "Both are on."},
	} {
		t.Run(name, func(t *testing.T) {
			g := newRTRig(t)
			_ = g.r.Start("")
			s := g.waitDial(t)
			for _, st := range c.steps {
				e := realtime.Event{Kind: st.kind, Text: st.text}
				switch st.kind {
				case realtime.Audio:
					e.PCM, e.Rate = make([]int16, 2400), 24000
				case realtime.Call:
					e.CallID, e.Name, e.Args = "c", "HassTurnOn", "{}"
				}
				s.events <- e
			}
			s.events <- realtime.Event{Kind: realtime.Done}
			var text string
			var bytes, rate int
			for _, e := range g.waitPosted(t, evRunEnd) {
				switch e.kind {
				case evStreamAudio:
					bytes, rate = bytes+len(e.audio), e.rate
				case evReplyText:
					text = strings.TrimSpace(e.text)
				}
			}
			if text != c.text {
				t.Errorf("shown %q, want %q", text, c.text)
			}
			// 0.1 s each, whatever rate it plays at, give or take the filter's ends.
			if got := (float64(bytes)/2/float64(rate) + 0.02) * 10; int(got) != c.pieces {
				t.Errorf("%.2f pieces of speech played, want %d", got, c.pieces)
			}
		})
	}
}
