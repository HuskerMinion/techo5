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
	said := func(s string) step { return step{realtime.Said, s} }
	audio := step{kind: realtime.Audio}
	call, look := step{realtime.Call, "HassTurnOn"}, step{realtime.Call, "GetLiveContext"}
	timer, web := step{realtime.Call, "set_timer"}, step{realtime.Call, "web_search"}
	for name, c := range map[string]struct {
		steps  []step
		pieces int // of speech played, of those sent
		text   string
	}{
		"said twice":                      {[]step{audio, say(sr), call, audio, say("Uklju"), audio, say("čio sam glavno svetlo u dnevnoj sobi."), audio}, 1, sr},
		"the words come first":            {[]step{say(sr), audio, call, say(sr), audio}, 1, sr},
		"in other words":                  {[]step{audio, say("I stopped the music."), call, audio, say("Everything is off.")}, 2, "I stopped the music.Everything is off."},
		"inside a word":                   {[]step{audio, say("I cannot tell yet."), call, audio, say("I can.")}, 2, "I cannot tell yet.I can."},
		"a part of the first":             {[]step{audio, say("Zaustavio sam sve što je sviralo."), call, audio, say("Zaustavio sam.")}, 1, "Zaustavio sam sve što je sviralo."},
		"its second sentence":             {[]step{audio, say("One moment. The light is on."), call, audio, say("The light is on.")}, 1, "One moment. The light is on."},
		"let me check":                    {[]step{audio, say("Let me check."), call, audio, audio, say("It is 21 degrees."), audio}, 4, "Let me check.It is 21 degrees."},
		"it failed":                       {[]step{audio, say("I turned on the lamp."), call, audio, say("I turn"), audio, say("ed nothing on: it was not found.")}, 3, "I turned on the lamp.I turned nothing on: it was not found."},
		"more than before":                {[]step{audio, say("It is on."), call, audio, say("It is on. The door is open, too.")}, 2, "It is on.It is on. The door is open, too."},
		"no words with it":                {[]step{audio, say("It is on."), call, audio, audio}, 3, "It is on."},
		"nothing said before":             {[]step{call, audio, say("It is on.")}, 1, "It is on."},
		"cut, after a tool of the device": {[]step{audio, say("The timer is set for five minutes."), timer, audio, say("The timer is set.")}, 1, "The timer is set for five minutes."},
		// A short answer that begins as what came before it: the answer, after a tool that looks things up.
		"not yet":             {[]step{audio, say("Not yet, let me check."), look, audio, say("Not yet.")}, 2, "Not yet, let me check.Not yet."},
		"no":                  {[]step{audio, say("No problem, let me check."), look, audio, say("No.")}, 2, "No problem, let me check.No."},
		"I don't know":        {[]step{audio, say("I don't know off the top of my head, let me check."), web, audio, say("I don't know.")}, 2, "I don't know off the top of my head, let me check.I don't know."},
		"one word":            {[]step{audio, say("One moment, turning it on."), call, audio, say("One.")}, 2, "One moment, turning it on.One."},
		"looked up, too":      {[]step{audio, say("Not yet, let me see."), look, call, audio, say("Not yet.")}, 2, "Not yet, let me see.Not yet."},
		"whole, looked up":    {[]step{audio, say("The door is open."), look, audio, say("The door is open.")}, 1, "The door is open."},
		"a decimal":           {[]step{audio, say("It is 21.5 degrees."), look, audio, say("5 degrees.")}, 2, "It is 21.5 degrees.5 degrees."},
		"whole text":          {[]step{audio, said("It is on."), call, audio, said("It is on.")}, 1, "It is on."},
		"whole text, another": {[]step{audio, said("I cannot tell yet."), call, audio, said("I can."), audio}, 3, "I cannot tell yet. I can."},
		"two calls":           {[]step{audio, say("Both are on."), call, audio, say("Both are on."), call, audio, say("Both are on.")}, 1, "Both are on."},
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
					e.CallID, e.Name, e.Args, e.Text = "c", st.text, "{}", ""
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

// What was held and is an answer after all goes out in one piece: the reply's queue has room for chunkQueue.
func TestALongHeldAnswerIsPlayedWhole(t *testing.T) {
	g := newRTRig(t)
	_ = g.r.Start("")
	s := g.waitDial(t)
	send := func(kind, text string) { s.events <- realtime.Event{Kind: kind, Text: text} }
	audio := func(n int) {
		for range n {
			s.events <- realtime.Event{Kind: realtime.Audio, PCM: make([]int16, 480), Rate: 24000}
		}
	}
	audio(1)
	send(realtime.Saying, "Let me check the lights.")
	s.events <- realtime.Event{Kind: realtime.Call, CallID: "c", Name: "GetLiveContext", Args: "{}"}
	send(realtime.Saying, "Let me")
	audio(3 * chunkQueue)
	send(realtime.Saying, " see: two are on.")
	send(realtime.Done, "")
	pieces, bytes, rate := 0, 0, 1
	for _, e := range g.waitPosted(t, evRunEnd) {
		if e.kind == evStreamAudio {
			pieces, bytes, rate = pieces+1, bytes+len(e.audio), e.rate
		}
	}
	if pieces > 4 {
		t.Errorf("posted in %d pieces", pieces)
	}
	if got, want := float64(bytes)/2/float64(rate), 0.02*(3*chunkQueue+1); got < want-0.02 || got > want+0.02 {
		t.Errorf("%.2f s played, want %.2f", got, want)
	}
}

// An answer the provider took back while it was held is not played.
func TestAHeldAnswerTakenBackIsNotPlayed(t *testing.T) {
	g := newRTRig(t)
	_ = g.r.Start("")
	s := g.waitDial(t)
	a := realtime.Event{Kind: realtime.Audio, PCM: make([]int16, 2400), Rate: 24000}
	for _, e := range []realtime.Event{a, {Kind: realtime.Saying, Text: "It is on."},
		{Kind: realtime.Call, CallID: "c", Name: "HassTurnOn", Args: "{}"}, a, {Kind: realtime.Interrupt}} {
		s.events <- e
	}
	bytes, rate := 0, 1
	for _, e := range g.waitPosted(t, evRunEnd) {
		if e.kind == evStreamAudio {
			bytes, rate = bytes+len(e.audio), e.rate
		}
	}
	if got := float64(bytes) / 2 / float64(rate); got > 0.12 {
		t.Errorf("%.2f s played, want 0.1", got)
	}
}
