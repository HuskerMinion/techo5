package voice

import (
	"bytes"
	"context"
	"slices"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
)

// vowel and hissing are stretches of speech with the steps each has for its loudness on a Dot 5.
func vowel(ms, loud int) []int16 {
	return asMeasured(slices.Repeat([]int{loud}, ms/20), slices.Repeat([]int{loud / 4}, ms/20))
}

func hissing(ms, loud int) []int16 {
	return asMeasured(slices.Repeat([]int{loud}, ms/20), slices.Repeat([]int{loud}, ms/20))
}

func quietRoom(ms int) []int16 {
	return asMeasured(slices.Repeat([]int{38}, ms/20), slices.Repeat([]int{13}, ms/20))
}

// The request is sent from the gap after the word, whose reported end is early by up to 295 ms on a Dot 5,
// and never from inside the request: with no gap near enough, or a hiss before it, it is sent from that end.
func TestWhereTheWordsTailEnds(t *testing.T) {
	word := slices.Concat(quietRoom(1500), vowel(500, 250))
	for _, l := range []struct {
		name  string
		after [][]int16
		want  int // milliseconds after the reported end
	}{
		{"a tail and a pause", [][]int16{vowel(60, 200), quietRoom(600)}, 60},
		{"a long tail and a pause", [][]int16{vowel(120, 200), quietRoom(600)}, 120},
		{"a tail, then a dip in one breath", [][]int16{vowel(60, 200), quietRoom(20), vowel(600, 300)}, 60},
		{"no tail, a pause", [][]int16{quietRoom(600)}, 0},
		{"no tail, straight on", [][]int16{vowel(600, 300)}, 0},
		{"stop, straight on", [][]int16{hissing(80, 150), quietRoom(60), vowel(200, 300), quietRoom(600)}, 0},
		{"so", [][]int16{hissing(100, 150), vowel(200, 300), quietRoom(600)}, 0},
		{"no", [][]int16{vowel(240, 300), quietRoom(600)}, 0},
		{"a brisk no", [][]int16{vowel(140, 300), quietRoom(600)}, 0},
		{"it's", [][]int16{vowel(80, 300), quietRoom(40), hissing(100, 150), vowel(200, 300)}, 0},
		{"stop over a rumble", [][]int16{asMeasured([]int{300, 300, 300, 300}, []int{150, 150, 150, 150}), quietRoom(60), vowel(200, 300), quietRoom(600)}, 0},
		{"open", [][]int16{vowel(140, 300), quietRoom(60), vowel(400, 300)}, 0},
		{"a tail too long to tell from a word", [][]int16{vowel(280, 200), quietRoom(600)}, 0},
		{"a room as loud as the speaker", [][]int16{vowel(600, 200)}, 0},
	} {
		heard := word
		if l.name == "a room as loud as the speaker" {
			heard = vowel(2000, 250)
		}
		after := slices.Concat(l.after...)
		// Opened 140 ms after the reported end, as a Dot 5 does.
		now := samplesIn(140 * time.Millisecond)
		got, at := afterTail(context.Background(), slices.Concat(heard, after[:now]), len(heard), handedOn(after[now:]))
		if ms := (at - len(heard)) * 1000 / mic.Rate; ms != l.want {
			t.Errorf("%s: sent from %d ms after the end, want %d", l.name, ms, l.want)
		}
		if !slices.Equal(got, slices.Concat(heard, after)[:len(got)]) {
			t.Errorf("%s: what was heard is not handed back whole", l.name)
		}
		if most := 280 * time.Millisecond; len(got)-len(heard) > samplesIn(most) {
			t.Errorf("%s: held back for %d ms", l.name, (len(got)-len(heard))*1000/mic.Rate)
		}
	}
}

// Microphones that stopped hold nothing up, and nothing is skipped for them.
func TestTheWordsTailIsNotWaitedForWithoutMicrophones(t *testing.T) {
	word := slices.Concat(quietRoom(1500), vowel(500, 250))
	closed := make(chan []int16)
	close(closed)
	for name, ch := range map[string]chan []int16{"closed": closed, "no frames": make(chan []int16)} {
		if got, at := afterTail(context.Background(), word, len(word), ch); at != len(word) || len(got) != len(word) {
			t.Errorf("%s: from %d of %d", name, at, len(got))
		}
	}
	if _, at := afterTail(context.Background(), nil, 0, closed); at != 0 {
		t.Error("nothing heard: not from the start")
	}
}

// A turn without a wake sound is sent from the gap; with one it is sent as before, and so is one whose
// engine gives no end.
func TestATurnIsSentFromTheGapAfterTheWord(t *testing.T) {
	tail, rest := vowel(60, 200), quietRoom(80)
	live := slices.Concat(quietRoom(300), vowel(200, 300))
	for _, l := range []struct {
		name  string
		tone  config.Tone
		known bool
		want  []int16
	}{
		{"no wake sound", config.ToneNone, true, slices.Concat(rest, live)},
		{"no end known", config.ToneNone, false, slices.Concat(vowel(120, 250)[samplesIn(10*time.Millisecond):], tail, rest, live)},
	} {
		r := newWakeRig(t, "Home Assistant 2026.12.1")
		if err := config.Set().Wake(0).Tone(l.tone); err != nil {
			t.Fatal(err)
		}
		r.ring = slices.Concat(quietRoom(1500), vowel(500, 250), tail, rest)
		r.live = inFrames(live)
		var ended time.Time
		if l.known {
			ended = r.at.Add(-140 * time.Millisecond)
		}
		r.wakeCrossed(0, 0.9, 0.5, r.at, ended)
		r.handle(event{kind: evStart, slot: 0, woke: true, at: r.at})
		r.drain()
		if got := r.data2; !bytes.Equal(got, pcm(l.want)) {
			t.Errorf("%s: sent %d ms, want %d", l.name, len(got)/2*1000/mic.Rate, len(l.want)*1000/mic.Rate)
		}
	}
}
