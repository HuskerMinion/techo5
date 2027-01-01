package extractproto

import (
	"errors"
	"fmt"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/keywords"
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
	if err := (End{ErrKind: ErrKindOK, Words: []string{"COMPUTER"}, Found: keywords.Found{"COMPUTER": {"en-US"}, "ECHO": {"en-US", "de-DE"}}}).Validate(); err != nil {
		t.Errorf("End with words: %v", err)
	}
	if err := (End{ErrKind: ErrKindOK, Found: keywords.Found{"a/b": {"en-US"}}}).Validate(); !errors.Is(err, ErrProtocol) {
		t.Errorf("End with a bad word: %v", err)
	}
	for _, locales := range [][]string{nil, {"../x"}, make([]string, keywords.MaxLocales+1)} {
		if err := (End{ErrKind: ErrKindOK, Found: keywords.Found{"ECHO": locales}}).Validate(); !errors.Is(err, ErrProtocol) {
			t.Errorf("End with %d bad languages: %v", len(locales), err)
		}
	}
	many := keywords.Found{}
	for i := range MaxFoundWords + 1 {
		many[fmt.Sprintf("W%d", i)] = []string{"en-US"}
	}
	if err := (End{ErrKind: ErrKindOK, Found: many}).Validate(); !errors.Is(err, ErrLimit) {
		t.Errorf("End with too many words: %v", err)
	}
}
