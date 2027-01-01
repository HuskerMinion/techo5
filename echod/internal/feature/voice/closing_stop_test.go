package voice

import "testing"

// Every word that asks a ring to stop ends the conversation when it is all that is said, whatever its language, to
// the assistant by name or not.
func TestAStopAloneInEveryLanguage(t *testing.T) {
	for _, v := range stopVocabs {
		for w := range v.asks {
			for _, text := range []string{w, w + "!", "Hey Luna, " + w, "Luna " + w + ".", "ne? " + w, w + ", " + w,
				w + " M.", "It has started. Hey Luna, " + w, w + ", hey Luna"} {
				if !stopAlone(text, "Hey Luna") {
					t.Errorf("%q is not taken for a stop", text)
				}
			}
		}
	}
}

// Said of something, the same words are a request like any other.
func TestAStopOfSomethingIsARequest(t *testing.T) {
	for _, text := range []string{
		"", "Luna", "Hey Luna", "ne?",
		"Stop the music", "Turn it off", "Lights off", "Stop the timer", "What does a stop sign look like?",
		"Licht aus", "Mach es aus", "Alles aus", "Stopp die Musik", "Wo ist die nächste Haltestelle?",
		"Para mañana", "Apaga la luz", "No para de llover", "Éteins la lumière", "Arrête la musique",
		"Spegni la luce", "Zet het licht uit", "Desliga a luz", "É para amanhã", "Wyłącz światło",
		"Aus. Hey Luna, wie spät ist es?", "It has started. Hey Luna, lights off", "Stop at 8",
		"Apaga el llum", "Apaga a luz", "Oprește muzica", "Işığı kapat", "Выключи свет", "כבה את האור", "電気を消して",
	} {
		if stopAlone(text, "Hey Luna") {
			t.Errorf("%q is taken for a stop alone", text)
		}
	}
}

// A wake word of a single word may be a word of the request.
func TestAWakeWordInARequest(t *testing.T) {
	for text, stops := range map[string]bool{"Computer, aus": true, "Schalte den Computer aus": false, "Turn the computer off": false} {
		if stopAlone(text, "Computer") != stops {
			t.Errorf("%q: a stop alone %v, want %v", text, !stops, stops)
		}
	}
}

// A short word before a stop is what the stop is for, unless it is the end of the wake word, cut short.
func TestAShortWordBeforeAStop(t *testing.T) {
	for _, phrase := range []string{"Hey Luna", "Hey Jarvis", "Computer", "Alexa", "Okay Nabu", ""} {
		for _, text := range []string{"TV off", "AC off", "TV aus", "PC ausschalten", "TV stop", "No, stop", "PC aus M."} {
			if stopAlone(text, phrase) {
				t.Errorf("%q to %q is taken for a stop alone", text, phrase)
			}
		}
	}
	for _, c := range []struct {
		text, phrase string
		stops        bool
	}{
		{"ne? Stopp", "Hey Luna", true}, {"na, aus", "Hey Luna", true}, {"a stop", "Hey Luna", true},
		{"is? Stop", "Hey Jarvis", true}, {"er, aus", "Computer", true}, {"xa. Stop", "Alexa", true},
		{"ne? Stopp", "Hey Jarvis", false}, {"ne? Stopp", "", false}, {"una, stop", "Hey Luna", false},
		{"ne? TV aus", "Hey Luna", false}, {"Hey Luna, TV off", "Hey Luna", false},
	} {
		if stopAlone(c.text, c.phrase) != c.stops {
			t.Errorf("%q to %q: a stop alone %v, want %v", c.text, c.phrase, !c.stops, c.stops)
		}
	}
}

// A conversation is over after a stop, and goes on after a request.
func TestAStopAloneEndsTheConversation(t *testing.T) {
	for heard, ends := range map[string]bool{
		"Stop.": true, "Aus.": true, "Basta": true, "Стоп": true, "Licht aus.": false, "Stop the music.": false,
		"TV off.": false, "PC ausschalten.": false,
	} {
		if c := followUpHeard(t, heard, false); c.followsReply(0) == ends {
			t.Errorf("%q: listens again %v, want %v", heard, ends, !ends)
		}
	}
}

// A question asked back is still listened for: a stop may be the answer to it.
func TestAStopAloneLeavesAQuestionOpen(t *testing.T) {
	c := followUpHeard(t, "Stop", true)
	c.followsReply(0)
	if c.pending == nil {
		t.Error("the question was given up")
	}
}
