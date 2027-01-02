package realtime

import (
	"strings"
	"testing"
)

// The answer's words can come before its audio, and bring what was heard so far as the audio does: whether that is
// only a stop is known before any of them is shown.
func TestGeminisWordsBringWhatWasHeard(t *testing.T) {
	g := &gemini{heard: new(strings.Builder)}
	var got []Event
	emit := func(e Event) { got = append(got, e) }
	g.read([]byte(`{"serverContent":{"inputTranscription":{"text":"Au"}}}`), emit)
	g.read([]byte(`{"serverContent":{"inputTranscription":{"text":"s"}}}`), emit)
	g.read([]byte(`{"serverContent":{"outputTranscription":{"text":"What should I turn off?"}}}`), emit)
	if len(got) != 1 || got[0].Kind != Saying || got[0].Heard != "Aus" {
		t.Fatalf("got %+v, want the words with what was heard", got)
	}
}
