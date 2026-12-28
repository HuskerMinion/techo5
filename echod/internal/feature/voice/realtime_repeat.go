package voice

import (
	"log/slog"
	"strings"
	"time"
	"unicode"
)

// A model can say what it did, call the tool that does it, and say it once more when the result is in:
// Gemini 2.5 did so in every doubled answer timed on a device (#1336), for Home Assistant's tools and the
// device's own. So what it says after a call, in a turn it has spoken in already, is held back for as long
// as its words only repeat what it said before the call. The first word that differs lets all of it out:
// an answer after "let me check", or that the call failed. What has only repeated by the end is not played.

const (
	// repeatWordless is how long speech is held with no words to tell it by: they come beside it.
	repeatWordless = 1500 * time.Millisecond
	// repeatMost is the most speech held, in samples as they came: about 20 s at 24 kHz.
	repeatMost = 20 * 24000
)

// repeat is what is held of an answer that may be a repeat. Only the pump touches it.
type repeat struct {
	said    []string // what was said before the call, from each of its sentences on (sentencesOn)
	words   strings.Builder
	audio   []repeatAudio
	samples int
	from    time.Time // when the first piece of audio was held
}

type repeatAudio struct {
	pcm  []int16
	rate int
}

// plain is s as it is compared: its words, of letters and digits, in lower case with a space between.
func plain(s string) string {
	return strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r) {
			return unicode.ToLower(r)
		}
		return ' '
	}, s)), " ")
}

// sentencesOn is s from each of its sentences to its end, plain: a repeat need not begin where the first
// answer did ("One moment. The light is on." and then "The light is on.").
func sentencesOn(s string) []string {
	var out []string
	for s != "" {
		if p := plain(s); p != "" {
			out = append(out, p)
		}
		i := strings.IndexFunc(s, func(r rune) bool { return strings.ContainsRune(".!?。！？", r) })
		if i < 0 {
			break
		}
		s = strings.TrimLeftFunc(s[i:], func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	}
	return out
}

// repeats is whether the words held so far only say again what was said before the call: up to the middle of
// a word while more may come, up to the end of one when they are all there.
func (p *repeat) repeats(all bool) bool {
	w := plain(p.words.String())
	if all {
		w += " "
	}
	for _, s := range p.said {
		if strings.HasPrefix(s+" ", w) {
			return true
		}
	}
	return false
}

// calling is a call coming in: what the model has said by then is what it may say again.
func (r *rtBackend) calling(t *rtTurn) {
	r.settle(t)
	r.mu.Lock()
	said, spoke := t.saying.String(), t.spoke
	r.mu.Unlock()
	if s := sentencesOn(said); spoke && len(s) > 0 {
		t.repeat = &repeat{said: s}
	}
}

// holdWords takes a piece of the answer's words, or all of them (whole), while they may be a repeat, and
// reports whether it did.
func (r *rtBackend) holdWords(t *rtTurn, text string, whole bool) bool {
	p := t.repeat
	if p == nil {
		return false
	}
	if whole {
		p.words.Reset()
	}
	p.words.WriteString(text)
	if !p.repeats(false) {
		r.letOut(t)
	}
	return true
}

// holdAudio is the same for a piece of its speech.
func (r *rtBackend) holdAudio(t *rtTurn, pcm []int16, rate int) bool {
	p := t.repeat
	if p == nil {
		return false
	}
	if len(p.audio) == 0 {
		p.from = r.now()
	}
	p.audio = append(p.audio, repeatAudio{pcm, rate})
	p.samples += len(pcm)
	if p.samples > repeatMost || plain(p.words.String()) == "" && r.now().Sub(p.from) > repeatWordless {
		r.letOut(t)
	}
	return true
}

// letOut plays what was held and holds no more: it is not a repeat, or cannot be told to be one.
func (r *rtBackend) letOut(t *rtTurn) {
	p := t.repeat
	t.repeat = nil
	r.mu.Lock()
	t.saying.WriteString(p.words.String())
	r.mu.Unlock()
	for _, a := range p.audio {
		r.speak(t, t.voice(a.pcm, a.rate))
	}
}

// settle is what was held at the end of what the model had to say: dropped as the repeat it is, or played
// when it came with no words to tell it by, or stopped inside a word.
func (r *rtBackend) settle(t *rtTurn) {
	p := t.repeat
	if p == nil {
		return
	}
	if plain(p.words.String()) == "" || !p.repeats(true) {
		r.letOut(t)
		return
	}
	t.repeat = nil
	slog.Info("realtime: the answer said again after a tool call, not played", "samples", p.samples)
}
