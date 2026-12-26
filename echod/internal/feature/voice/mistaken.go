package voice

import (
	"strings"
	"time"
	"unicode"

	"github.com/HuskerMinion/techo5/echod/internal/lib/endpoint"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hook"
)

// errNoText is what Home Assistant reports when speech-to-text heard nothing it could write down.
const errNoText = "stt-no-text-recognized"

// Mistake is a turn the wake word opened that nobody meant: nothing was said after it, or only what
// speech-to-text writes when all it got was noise.
type Mistake struct {
	Slot int

	// Heard is what speech-to-text wrote, empty when it wrote nothing.
	Heard string

	// Opened is when the turn opened, which tells its wake from an earlier one of the same slot.
	Opened time.Time
}

// Mistaken is told of every wake taken as a mistake, after the turn has ended.
var Mistaken hook.Hook[Mistake]

// noise is what speech-to-text writes for a room with nobody speaking to it: Whisper fills silence and
// noise with the endings of the videos it learned from. Said on its own after a wake word, none of it
// asks for anything, so a reply to it is the device talking to an empty room.
var noise = map[string]bool{
	"thank you": true, "thank you very much": true, "thanks": true, "thanks for watching": true,
	"thank you for watching": true, "you": true, "so": true, "yeah": true, "bye": true, "oh": true,
	"okay": true, "ok": true, "hmm": true, "um": true, "uh": true, "huh": true, "what": true, "the": true,
	"i": true, "a": true, "and": true, "mm hmm": true, "mm hm": true,
	// The same in the other languages the screen offers.
	"danke": true, "gracias": true, "merci": true, "grazie": true, "bedankt": true, "спасибо": true,
	"спасибо за просмотр": true, "продолжение следует": true,
}

// onlyNoise is whether text is nothing but what speech-to-text writes for noise: case, spacing and
// punctuation aside, one of the phrases above.
func onlyNoise(text string) bool {
	return noise[strings.Join(noiseWords(text), " ")]
}

// noiseWords is text's words, case, spacing and punctuation aside.
func noiseWords(text string) []string {
	return strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '\''
	})
}

// tooFast is more letters a second than anybody says. Quick speech has under 40, quiet speech counted
// short (endpoint.Loud) up to 75; most sentences Whisper wrote for a table tap had 120 and more.
const tooFast = 90

// answers are the words of noise that can be somebody's answer, and count in a voice.
var answers = map[string]bool{"yeah": true, "okay": true, "ok": true, "what": true, "bye": true}

// madeUp is whether text, heard in pcm with no wake word before it, asks for nothing or is
// speech-to-text's own invention:
//
//   - "Thank you.", "You" and the like, in a voice too: it writes them for a cleared throat, and being
//     wrong about a real one costs nothing, as "stop" ends the listening.
//   - "Yeah." or "Okay." with no voice in the sound.
//   - A sentence nobody could say in a sound that short, with no voice in it: "I'm going to take a look
//     at it", for one tap on a table.
func madeUp(text string, pcm []int16) bool {
	letters := 0
	for _, r := range text {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			letters++
		}
	}
	switch {
	case letters == 0:
		return false
	case onlyNoise(text):
		if !answers[strings.Join(noiseWords(text), " ")] {
			return true
		}
	case float64(letters) <= tooFast*endpoint.Loud(pcm).Seconds():
		return false
	}
	return !endpoint.Voiced(pcm)
}
