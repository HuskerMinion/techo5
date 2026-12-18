package extractproto

import (
	"errors"
	"testing"
)

// The protocol carries the words asked for and found, and lets a word's folder through like Alexa's;
// anything that is not a word stays out.
func TestWordsOnTheWire(t *testing.T) {
	for _, p := range []string{
		"local/models/keyword/en-US/COMPUTER/pryon.manifest",
		"local/models/keyword/de-DE/HEY_DISNEY/sub/m.onnx",
	} {
		if cat, loc, err := ValidateEntryPath(p, false); err != nil || cat != CatModelFile || loc == "" {
			t.Errorf("ValidateEntryPath(%q) = %v, %q, %v", p, cat, loc, err)
		}
	}
	if _, _, err := ValidateEntryPath("local/models/keyword/en-US/COMPUTER", true); err != nil {
		t.Errorf("word folder refused: %v", err)
	}
	for _, p := range []string{
		"local/models/keyword/en-US/computer/pryon.manifest",
		"local/models/keyword/en-US/STOP/pryon.manifest",
		"local/models/keyword/en-US/_X_/pryon.manifest",
		"local/models/aligner/en-US/a.wa",
	} {
		if _, _, err := ValidateEntryPath(p, false); err == nil {
			t.Errorf("ValidateEntryPath(%q) accepted", p)
		}
	}

	if err := (Init{Words: []string{"COMPUTER", "ECHO"}}).Validate(); err != nil {
		t.Errorf("Init with words: %v", err)
	}
	if err := (Init{Words: []string{"../ALEXA"}}).Validate(); !errors.Is(err, ErrProtocol) {
		t.Errorf("Init with a bad word: %v", err)
	}
	if err := (End{ErrKind: ErrKindOK, Words: []string{"COMPUTER"}, FoundWords: []string{"COMPUTER", "ECHO"}}).Validate(); err != nil {
		t.Errorf("End with words: %v", err)
	}
	if err := (End{ErrKind: ErrKindOK, FoundWords: []string{"a/b"}}).Validate(); !errors.Is(err, ErrProtocol) {
		t.Errorf("End with a bad word: %v", err)
	}
	many := make([]string, MaxFoundWords+1)
	for i := range many {
		many[i] = "W"
	}
	if err := (End{ErrKind: ErrKindOK, FoundWords: many}).Validate(); !errors.Is(err, ErrLimit) {
		t.Errorf("End with too many words: %v", err)
	}
}
