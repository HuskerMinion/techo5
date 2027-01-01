package serve

import (
	"sync"
	"unicode/utf8"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// voice: the phases of the device's voice turns, sent to every add-on granted voice.events as they
// change, and with voice.transcripts the words heard and the reply too. The device says each state as
// the screen's cue gets it (Voice); what each add-on is told is worked out here, so the fake daemon's
// add-on is told exactly what a device's would be.
//
// The device's voice must never wait for an add-on: Voice only queues the state and returns, and one
// goroutine of the server's, started when there is something to send and gone when there is not, sends
// them in the order they came. Nothing is logged or written for any of it, and nothing of it is kept per
// add-on, so there is nothing to clean up when one goes: it is simply no longer among those told.

// voiceQueue is how many states may wait to be sent. Turns are seconds apart and the queue is emptied
// in moments, so it is reached only if the server's goroutine is starved; then the oldest go, as each
// state says the whole of the turn so far and the latest is what matters.
const voiceQueue = 32

// voiceFeed is the server's voice states, under its own mu.
type voiceFeed struct {
	mu       sync.Mutex
	queue    []addonapi.VoiceEvent
	running  bool
	now      string              // the state as last said by the device, for voice.status
	nowAudio bool                // whether reply audio has started in the current replying phase
	last     addonapi.VoiceEvent // the last state sent on, to tell what is news
}

// Voice is the device saying what its voice is doing: st.State one of the four, st.Audio whether the
// reply's audio has reached the speaker (meaningful only in VoiceReplying), and st.Heard and st.Reply
// the turn's words so far, or nothing where the device gives add-ons none. It returns at once; a state
// that is not one of the four is ignored.
//
// Two waiting states in a row with the same phase and Audio state are one: the latest words take the
// place of the ones still waiting, so a turn whose words come in pieces costs an add-on no more events
// than the device can send, while replying (before audio) and replying with audio stay distinct.
func (s *Server) Voice(st addonapi.VoiceEvent) {
	switch st.State {
	case addonapi.VoiceListening, addonapi.VoiceThinking:
		st.Heard, st.Reply = cutText(st.Heard), cutText(st.Reply)
		st.Audio = false
	case addonapi.VoiceReplying:
		st.Heard, st.Reply = cutText(st.Heard), cutText(st.Reply)
	case addonapi.VoiceIdle:
		// The turn is over: idle says only that. Its words were said while it ran.
		st.Heard, st.Reply = "", ""
		st.Audio = false
	default:
		return
	}
	f := &s.voice
	f.mu.Lock()
	f.now = st.State
	f.nowAudio = st.Audio
	if n := len(f.queue); n > 0 && f.queue[n-1].State == st.State && f.queue[n-1].Audio == st.Audio {
		f.queue[n-1] = st
	} else {
		f.queue = append(f.queue, st)
		if len(f.queue) > voiceQueue {
			f.queue = f.queue[len(f.queue)-voiceQueue:]
		}
	}
	start := !f.running
	f.running = true
	f.mu.Unlock()
	if st.State == addonapi.VoiceIdle {
		s.finishVoiceAsks()
	}
	if start {
		go s.voiceRun()
	}
}

func (s *Server) voiceActive() bool {
	f := &s.voice
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now != "" && f.now != addonapi.VoiceIdle
}

// voiceRun sends the queued states one after another, and ends when there are none.
func (s *Server) voiceRun() {
	f := &s.voice
	for {
		f.mu.Lock()
		if len(f.queue) == 0 {
			f.running = false
			f.mu.Unlock()
			return
		}
		st := f.queue[0]
		f.queue = f.queue[1:]
		last := f.last
		f.last = st
		f.mu.Unlock()
		s.voiceSend(last, st)
	}
}

// voiceSend tells each add-on granted voice.events what is news to it in st after last: a new phase or
// the start of reply audio to every one of them, and new words to those granted voice.transcripts as
// well.
func (s *Server) voiceSend(last, st addonapi.VoiceEvent) {
	phase := st.State != last.State
	// Any change of Audio within replying is news, the fall too: a second question Home Assistant asks
	// while the first is still sounding drops it to false before its own sound starts, and an add-on
	// without voice.transcripts must see that fall to read the next rise as the new question's sound.
	audio := st.State == addonapi.VoiceReplying && last.State == addonapi.VoiceReplying && st.Audio != last.Audio ||
		st.State == addonapi.VoiceReplying && st.Audio && !last.Audio
	words := st.Heard != last.Heard || st.Reply != last.Reply
	if !phase && !audio && !words {
		return
	}
	type told struct {
		id string
		ev addonapi.VoiceEvent
	}
	var out []told
	s.mu.Lock()
	for id, a := range s.addons {
		if !a.grant.Has(addonapi.CapVoiceEvents) {
			continue
		}
		heard := a.grant.Has(addonapi.CapVoiceTranscripts)
		if !phase && !audio && !heard {
			continue
		}
		ev := addonapi.VoiceEvent{State: st.State, Audio: st.Audio}
		if heard {
			ev.Heard, ev.Reply = st.Heard, st.Reply
		}
		out = append(out, told{id, ev})
	}
	s.mu.Unlock()
	for _, t := range out {
		s.Emit(t.id, addonapi.EventVoice, t.ev)
	}
}

// voiceStatus is voice.status's answer: the phase the device is in now (and whether reply audio has
// started in VoiceReplying), never its words.
func (s *Server) voiceStatus() addonapi.VoiceEvent {
	f := &s.voice
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.now == "" {
		return addonapi.VoiceEvent{State: addonapi.VoiceIdle}
	}
	return addonapi.VoiceEvent{State: f.now, Audio: f.nowAudio}
}

// Transcribing is whether the add-on gets the words said to the device now: it was granted
// voice.transcripts, and a connection of its has said hello. Its card on the setup page says so while
// it is.
func (s *Server) Transcribing(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.addons[id]
	if !ok || !a.grant.Has(addonapi.CapVoiceTranscripts) {
		return false
	}
	for c := range a.conns {
		if c.greeted() {
			return true
		}
	}
	return false
}

// cutText is words held to addonapi.MaxVoiceText characters.
func cutText(s string) string {
	if utf8.RuneCountInString(s) <= addonapi.MaxVoiceText {
		return s
	}
	n := 0
	for i := range s {
		if n == addonapi.MaxVoiceText {
			return s[:i]
		}
		n++
	}
	return s
}
