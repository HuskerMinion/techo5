package voice

import (
	"log/slog"
	"slices"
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
	said []sentences // what was said before the call, from each of its sentences on
	// acted is that every call since did something and worked. What comes then is the confirmation once more,
	// and one cut short is a repeat too ("I stopped all that was playing." and then "I stopped."). After a
	// tool that looks something up, or a call that failed, the same few words can be the answer itself
	// ("Not yet, let me check." and then "Not yet."), so only whole sentences are a repeat there.
	acted   bool
	words   strings.Builder
	items   string // of words, the items said whole (rtTurn.itemSaid)
	audio   []repeatAudio
	samples int
	from    time.Time // when the first piece of audio was held
}

// sentences is some of what was said, from one of its sentences to the end: its words (plain), and how long
// they are at the end of each sentence.
type sentences struct {
	words string
	ends  []int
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

// split is s's sentences, each plain. A point between two digits (21.5) ends none.
func split(s string) []string {
	var out []string
	rs, from := []rune(s), 0
	add := func(to int) {
		if p := plain(string(rs[from:to])); p != "" {
			out = append(out, p)
		}
		from = to
	}
	for i, r := range rs {
		if !strings.ContainsRune(".!?。！？\n", r) {
			continue
		}
		if r == '.' && i > 0 && i+1 < len(rs) && unicode.IsDigit(rs[i-1]) && unicode.IsDigit(rs[i+1]) {
			continue
		}
		add(i + 1)
	}
	add(len(rs))
	return out
}

// sentencesOn is s from each of its sentences on: a repeat need not begin where the first answer did ("One
// moment. The light is on." and then "The light is on.").
func sentencesOn(s string) []sentences {
	all := split(s)
	out := make([]sentences, 0, len(all))
	for i := range all {
		var on sentences
		for _, p := range all[i:] {
			if on.words != "" {
				on.words += " "
			}
			on.words += p
			on.ends = append(on.ends, len(on.words))
		}
		out = append(out, on)
	}
	return out
}

// mayRepeat is whether the words so far, which can stop inside one, say again what was said before the call.
func (p *repeat) mayRepeat() bool {
	w := plain(p.words.String())
	return slices.ContainsFunc(p.said, func(s sentences) bool { return strings.HasPrefix(s.words, w) })
}

// repeats is the same for all the words there are.
func (p *repeat) repeats() bool {
	w := plain(p.words.String())
	cut := p.acted && strings.Contains(w, " ") // one word is too little to tell by
	return slices.ContainsFunc(p.said, func(s sentences) bool {
		return strings.HasPrefix(s.words, w) && slices.Contains(s.ends, len(w)) || cut && strings.HasPrefix(s.words, w+" ")
	})
}

// acts is whether a call is one that does something rather than looks something up, and worked. One of the
// device's own tools looks up when the gate says so; of Home Assistant's only its own intents are known to
// act, and the tools the owner listed as acting in the house (config.Realtime.HouseTools). A listed tool
// that only looks something up in the house is taken to act too, the list not saying which it is: the cost
// is an answer that begins as what was said before the call, cut as said again.
func (t *rtTurn) acts(name, out string) bool {
	for _, no := range []string{"error", "refused", "still running"} {
		if strings.HasPrefix(out, no) {
			return false
		}
	}
	ht, fromHA := t.tools[name]
	if !fromHA {
		return !t.gate.LooksUp(name)
	}
	return !ht.ReadOnly() && !readOnlyTools[name] && !t.bringsOutside(name) &&
		!strings.Contains(name, "HassGet") && !strings.Contains(name, "Status") && !strings.Contains(name, "GetTemperature")
}

// calling is a call coming in: what the model has said by then is what it may say again.
func (r *rtBackend) calling(t *rtTurn) {
	r.settle(t)
	r.mu.Lock()
	said, spoke := t.answer(), t.spoke
	r.mu.Unlock()
	if s := sentencesOn(said); spoke && len(s) > 0 {
		t.repeat = &repeat{said: s, acted: !t.looked}
	}
}

// called is the call answered: whether it acted decides what counts as a repeat from here on.
func (t *rtTurn) called(name, out string) {
	if !t.acts(name, out) {
		t.looked = true
	}
	if t.repeat != nil {
		t.repeat.acted = !t.looked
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
		p.words.WriteString(p.items)
	}
	p.words.WriteString(text)
	if whole {
		p.words.WriteString(" ")
		p.items = p.words.String()
	}
	if whole && !p.repeats() || !p.mayRepeat() {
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
	t.saying.WriteString(p.items)
	if p.items != "" {
		t.itemSaid()
	}
	t.saying.WriteString(p.words.String()[len(p.items):])
	r.mu.Unlock()
	if p.words.Len() > 0 {
		r.progress(t)
	}
	// In one piece: each piece takes a place in the reply's queue (chunkQueue), and what finds none is lost.
	var out []int16
	for _, a := range p.audio {
		if t.rater != nil && a.rate != t.from {
			r.speak(t, append(out, t.voiceEnd()...)) // what comes next may play at another rate
			out = nil
		}
		out = append(out, t.voice(a.pcm, a.rate)...)
	}
	r.speak(t, out)
}

// settle is what was held at the end of what the model had to say: dropped as the repeat it is, or played
// when it came with no words to tell it by, or is an answer of its own after all.
func (r *rtBackend) settle(t *rtTurn) {
	p := t.repeat
	if p == nil {
		return
	}
	if plain(p.words.String()) == "" || !p.repeats() {
		r.letOut(t)
		return
	}
	t.repeat = nil
	slog.Info("realtime: the answer said again after a tool call, not played", "samples", p.samples)
}
